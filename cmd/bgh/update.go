package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/calli97/Boardgames-host/internal/config"
	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/installer"
	"github.com/calli97/Boardgames-host/internal/service"
	"github.com/calli97/Boardgames-host/internal/version"
)

// Repo de donde salen los releases del host.
const (
	hostOwner = "calli97"
	hostRepo  = "Boardgames-host"
)

const (
	backupsDir  = "backups"
	backupBin   = "bgh"
	keepBackups = 5
	maxBinary   = 200 << 20
)

// updateEnv es lo que cmdUpdate toma de la máquina; los tests lo cambian.
type updateEnv struct {
	serviceEnv
	current     string // versión que está corriendo este comando
	api         string // API de GitHub ("" = la real)
	download    string // base de las descargas
	inContainer bool
	healthWait  time.Duration
	now         func() time.Time
}

func defaultUpdateEnv() updateEnv {
	_, derr := os.Stat("/.dockerenv")
	_, perr := os.Stat("/run/.containerenv")
	return updateEnv{
		serviceEnv:  defaultServiceEnv,
		current:     version.Version,
		api:         os.Getenv("BGH_GITHUB_API"),
		download:    firstNonEmpty(os.Getenv("BGH_DOWNLOAD_BASE"), "https://github.com/"+hostOwner+"/"+hostRepo+"/releases/download"),
		inContainer: (derr == nil || perr == nil) && os.Getenv("BGH_DATA") == "/data", // la imagen oficial
		healthWait:  45 * time.Second,
		now:         time.Now,
	}
}

// updater junta lo que hace falta para cambiar de versión.
type updater struct {
	env     updateEnv
	out     io.Writer
	bin     string           // binario instalado
	svc     *service.Manager // nil si no hay servicio
	dataDir string
	hasDB   bool
	health  string // URL de /api/health
	owner   *syscall.Stat_t
}

func cmdUpdate(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, env updateEnv) error {
	fs := newFlags("update", stderr)
	pf := addPathFlags(fs)
	check := fs.Bool("check", false, "solo decir si hay una versión nueva")
	want := fs.String("version", "", "instalar esta versión (default: la última)")
	yes := fs.Bool("yes", false, "no preguntar")
	rollback := fs.Bool("rollback", false, "volver a la versión y la base del último backup")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("argumento de más: %q", fs.Arg(0))
	}
	if env.inContainer {
		return errors.New("bgh corre en Docker: se actualiza con `docker compose pull && docker compose up -d` (hacé antes una copia del volumen)")
	}

	tag := *want
	if !*rollback {
		if tag == "" {
			in := &installer.Installer{APIBase: env.api, Token: os.Getenv("GITHUB_TOKEN")}
			var err error
			if tag, err = in.LatestTag(ctx, hostOwner, hostRepo); err != nil {
				return fmt.Errorf("buscar la última versión: %w", err)
			}
		}
		if _, ok := version.Compare(tag, tag); !ok {
			return fmt.Errorf("versión inválida %q (ejemplo: v0.2.0)", tag)
		}
		if c, ok := version.Compare(tag, env.current); ok && c == 0 {
			fmt.Fprintf(stdout, "Ya tenés la versión %s.\n", env.current)
			return nil
		} else if ok && c < 0 {
			if *want == "" {
				fmt.Fprintf(stdout, "Tenés %s, más nueva que el último release (%s).\n", env.current, tag)
				return nil
			}
			return fmt.Errorf("%s es más vieja que %s y puede no entender la base: para volver atrás usá `bgh update --rollback`", tag, env.current)
		}
		if *check {
			fmt.Fprintf(stdout, "Hay una versión nueva: %s (tenés %s). Instalala con `bgh update`.\n", tag, env.current)
			return nil
		}
	}

	u, err := newUpdater(env, pf, stdout)
	if err != nil {
		return err
	}
	running := u.svc != nil && u.svc.Active()
	if v := u.runningVersion(ctx); v != "" && !running {
		return fmt.Errorf("hay un host corriendo (%s) que no maneja el servicio: cerralo (Ctrl+C) y volvé a correr `bgh update`", v)
	}
	var from string
	if *rollback {
		if from, err = u.lastBackup(); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Volver atrás al backup %s.\nLo que pasó desde entonces (partidas, usuarios, juegos instalados) no va a estar.\n", filepath.Base(from))
	} else {
		fmt.Fprintf(stdout, "Actualizar bgh de %s a %s.\n", env.current, tag)
	}
	if running {
		active, err := false, error(nil)
		if u.hasDB {
			if active, err = db.HasActiveMatch(ctx, u.dataDir); err != nil {
				return fmt.Errorf("leer la base: %w", err)
			}
		}
		if active && *rollback {
			fmt.Fprintln(stdout, "Ojo: hay una partida en curso; vuelve a como estaba en el backup, o se pierde si empezó después.")
		} else if active {
			fmt.Fprintln(stdout, "Ojo: hay una partida en curso. Se corta unos segundos y queda preparada en la Sala: el admin la sigue con \"Continuar partida\".")
		} else {
			fmt.Fprintln(stdout, "El host se reinicia: se corta unos segundos.")
		}
	}
	if !*yes {
		ok, err := confirm(stdin, stdout)
		if err != nil {
			return err
		}
		if !ok {
			fmt.Fprintln(stdout, "No se cambió nada.")
			return nil
		}
	}

	newBin := ""
	if *rollback {
		newBin, err = u.stage(filepath.Join(from, backupBin))
	} else {
		newBin, err = u.fetch(ctx, tag)
	}
	if err != nil {
		return err
	}
	defer os.Remove(newBin)
	// De acá en más no se corta por la mitad con Ctrl+C.
	return u.swap(context.WithoutCancel(ctx), newBin, from, running)
}

func confirm(stdin io.Reader, stdout io.Writer) (bool, error) {
	fmt.Fprint(stdout, "¿Seguir? [s/N]: ")
	s, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && s == "" {
		return false, errors.New("no hay una terminal para confirmar: usá --yes")
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "s", "si", "sí", "y", "yes":
		return true, nil
	}
	return false, nil
}

func newUpdater(env updateEnv, pf paths, out io.Writer) (*updater, error) {
	bin, err := env.binary()
	if err != nil {
		return nil, fmt.Errorf("no se encontró el ejecutable de bgh: %w", err)
	}
	usr, err := env.user()
	if err != nil {
		return nil, fmt.Errorf("no se pudo saber el usuario: %w", err)
	}
	u := &updater{env: env, out: out, bin: bin}

	// El servicio que usa este binario, con el config y los datos de su unidad.
	var cfgPath, dataDir, other string
	for _, system := range []bool{false, true} {
		m := &service.Manager{System: system, UnitFile: service.UnitPath(system, usr.HomeDir), Run: env.run}
		b, err := os.ReadFile(m.UnitFile)
		if err != nil {
			continue
		}
		argv := service.ParseExec(string(b))
		if len(argv) == 0 {
			continue
		}
		if p, err := filepath.EvalSymlinks(argv[0]); err != nil || p != bin {
			other = argv[0]
			continue
		}
		if u.svc != nil {
			return nil, errors.New("hay un servicio de usuario y otro de sistema con este bgh: desinstalá uno con `bgh service uninstall`")
		}
		if system && env.euid != 0 {
			return nil, fmt.Errorf("el servicio es de sistema: corré `sudo %s update`", bin)
		}
		if !system && env.euid == 0 {
			m.Machine = usr.Username
		}
		u.svc = m
		for i := 1; i+1 < len(argv); i++ {
			switch argv[i] {
			case "--config":
				cfgPath = argv[i+1]
			case "--data":
				dataDir = argv[i+1]
			}
		}
	}
	if u.svc == nil && other != "" {
		return nil, fmt.Errorf("el servicio usa otro bgh: actualizalo con `%s update`", other)
	}
	if u.svc == nil {
		cfgPath, dataDir = os.Getenv("BGH_CONFIG"), os.Getenv("BGH_DATA")
	}
	cfgPath = firstNonEmpty(*pf.configFlag, cfgPath, configPathFor(usr))
	cfg, _, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	u.dataDir = firstNonEmpty(*pf.dataFlag, dataDir, cfg.DataDir)
	if st, err := os.Stat(filepath.Join(u.dataDir, db.FileName)); err == nil {
		u.hasDB = true
		u.owner, _ = st.Sys().(*syscall.Stat_t)
	}
	host, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("config %s: addr: %w", cfgPath, err)
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	u.health = "http://" + net.JoinHostPort(host, port) + "/api/health"

	// ¿Se puede escribir donde está el binario?
	f, err := os.CreateTemp(filepath.Dir(bin), ".bgh-*")
	if err != nil {
		if errors.Is(err, os.ErrPermission) && env.euid != 0 {
			return nil, fmt.Errorf("no se puede escribir en %s: corré `sudo %s update`", filepath.Dir(bin), bin)
		}
		return nil, err
	}
	f.Close()
	os.Remove(f.Name())
	return u, nil
}

// runningVersion es la versión del host que contesta en el puerto ("" = nadie,
// u otro programa).
func (u *updater) runningVersion(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.health, nil)
	if err != nil {
		return ""
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	var h struct{ Status, Version string }
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&h) != nil || h.Status != "ok" {
		return ""
	}
	return h.Version
}

func get(ctx context.Context, url string, w io.Writer, max int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "boardgames-host")
	res, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, res.Status)
	}
	n, err := io.Copy(w, io.LimitReader(res.Body, max+1))
	if err == nil && n > max {
		err = fmt.Errorf("%s: demasiado grande", url)
	}
	return err
}

// fetch baja el binario de tag al lado del instalado, verifica su SHA-256 y
// que corra en esta máquina.
func (u *updater) fetch(ctx context.Context, tag string) (path string, err error) {
	name, base := "bgh-linux-"+runtime.GOARCH, u.env.download+"/"+tag+"/"
	fmt.Fprintf(u.out, "Bajando %s…\n", tag)
	var sums strings.Builder
	if err := get(ctx, base+"SHA256SUMS", &sums, 64<<10); err != nil {
		return "", fmt.Errorf("bajar SHA256SUMS: %w", err)
	}
	want := ""
	for _, l := range strings.Split(sums.String(), "\n") {
		if f := strings.Fields(l); len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			want = f[0]
		}
	}
	if want == "" {
		return "", fmt.Errorf("SHA256SUMS no tiene %s", name)
	}
	f, err := os.CreateTemp(filepath.Dir(u.bin), ".bgh-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.Remove(f.Name())
		}
	}()
	h := sha256.New()
	err = get(ctx, base+name, io.MultiWriter(f, h), maxBinary)
	if err = errors.Join(err, f.Chmod(0o755), f.Sync(), f.Close()); err != nil {
		return "", fmt.Errorf("bajar bgh: %w", err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return "", fmt.Errorf("la suma SHA-256 no coincide (esperaba %s, bajé %s): no se cambió nada", want, got)
	}
	v, err := binVersion(ctx, f.Name())
	if err != nil {
		return "", fmt.Errorf("el binario bajado no corre en esta máquina: %w", err)
	}
	if v != tag {
		return "", fmt.Errorf("el binario bajado dice ser %s, no %s", v, tag)
	}
	return f.Name(), nil
}

// stage copia un binario al lado del instalado, para después renombrarlo.
func (u *updater) stage(src string) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(u.bin), ".bgh-*")
	if err != nil {
		return "", err
	}
	f.Close()
	if err := copyFile(src, f.Name(), 0o755); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// binVersion corre `bin version` ("bgh v0.2.0 (hostApi 1)").
func binVersion(ctx context.Context, bin string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "version").Output()
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(out))
	if len(f) < 2 || f[0] != "bgh" {
		return "", fmt.Errorf("respuesta inesperada: %q", out)
	}
	return f[1], nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Chmod(mode), out.Sync(), out.Close())
}

// own deja los archivos nuevos con el dueño de la base: con sudo, si no, el
// servicio (que corre como el usuario) no los podría escribir.
func (u *updater) own(paths ...string) error {
	if u.env.euid != 0 || u.owner == nil {
		return nil
	}
	for _, p := range paths {
		if err := os.Lchown(p, int(u.owner.Uid), int(u.owner.Gid)); err != nil {
			return err
		}
	}
	return nil
}

// backup guarda el binario instalado y la base en DATA/backups/FECHA_VERSION.
// Se llama con el servicio frenado.
func (u *updater) backup(ctx context.Context) (string, error) {
	root := filepath.Join(u.dataDir, backupsDir)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	ver, err := binVersion(ctx, u.bin)
	if err != nil {
		ver = "desconocida"
	}
	name := u.env.now().UTC().Format("20060102-150405.000") + "_" + ver
	// Se arma con otro nombre: un backup a medias nunca parece uno bueno.
	tmp, dir := filepath.Join(root, ".tmp-"+strconv.Itoa(os.Getpid())), filepath.Join(root, name)
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := db.Backup(ctx, u.dataDir, filepath.Join(tmp, db.FileName)); err != nil {
		return "", err
	}
	if err := copyFile(u.bin, filepath.Join(tmp, backupBin), 0o755); err != nil {
		return "", err
	}
	if err := errors.Join(os.Chmod(filepath.Join(tmp, db.FileName), 0o600),
		u.own(root, tmp, filepath.Join(tmp, db.FileName), filepath.Join(tmp, backupBin)), os.Rename(tmp, dir)); err != nil {
		return "", err
	}
	return dir, nil
}

// backups lista los backups completos, del más viejo al más nuevo.
func (u *updater) backups() []string {
	es, _ := os.ReadDir(filepath.Join(u.dataDir, backupsDir))
	var out []string
	for _, e := range es {
		stamp, _, ok := strings.Cut(e.Name(), "_")
		if _, err := time.Parse("20060102-150405.000", stamp); ok && err == nil && e.IsDir() {
			out = append(out, filepath.Join(u.dataDir, backupsDir, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

func (u *updater) lastBackup() (string, error) {
	bs := u.backups()
	if len(bs) == 0 {
		return "", fmt.Errorf("no hay backups en %s", filepath.Join(u.dataDir, backupsDir))
	}
	return bs[len(bs)-1], nil
}

// restoreDB pone la base de un backup en su lugar. Con el servicio frenado.
func (u *updater) restoreDB(dir string) error {
	dst := filepath.Join(u.dataDir, db.FileName)
	tmp := dst + ".restaurar"
	defer os.Remove(tmp)
	if err := copyFile(filepath.Join(dir, db.FileName), tmp, 0o600); err != nil {
		return err
	}
	if err := u.own(tmp); err != nil {
		return err
	}
	// El WAL viejo no es de esta copia: aplicado encima, la rompería.
	for _, s := range []string{"-wal", "-shm"} {
		if err := os.Remove(dst + s); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return os.Rename(tmp, dst)
}

// replaceBin pone newBin en el lugar del instalado, con el mismo dueño.
func (u *updater) replaceBin(newBin string) error {
	if st, err := os.Stat(u.bin); err == nil && u.env.euid == 0 {
		if s, ok := st.Sys().(*syscall.Stat_t); ok {
			if err := os.Lchown(newBin, int(s.Uid), int(s.Gid)); err != nil {
				return err
			}
		}
	}
	return os.Rename(newBin, u.bin)
}

// startAndWait arranca el servicio y espera a que conteste la versión want.
func (u *updater) startAndWait(ctx context.Context, want string) error {
	if err := u.svc.Start(); err != nil {
		return err
	}
	got := ""
	for end := time.Now().Add(u.env.healthWait); time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
		if got = u.runningVersion(ctx); got == want {
			return nil
		}
	}
	return fmt.Errorf("el host no contestó como %s en %s", want, u.health)
}

// swap hace el cambio: frena, copia, reemplaza, arranca y, si la versión nueva
// no anda, deja todo como estaba. restore es el backup a restaurar ("" al
// actualizar).
func (u *updater) swap(ctx context.Context, newBin, restore string, running bool) error {
	want, err := binVersion(ctx, newBin)
	if err != nil {
		return err
	}
	old, err := binVersion(ctx, u.bin)
	if err != nil {
		return err
	}
	if running {
		fmt.Fprintln(u.out, "Frenando el servicio…")
		if err := u.svc.Stop(); err != nil {
			return errors.Join(err, u.svc.Start())
		}
	}
	saved := ""
	undo := func(cause error) error {
		var errs []error
		if running {
			errs = append(errs, u.svc.Stop())
		}
		if saved != "" {
			b, err := u.stage(filepath.Join(saved, backupBin))
			if err == nil {
				err = u.replaceBin(b)
			}
			errs = append(errs, err, u.restoreDB(saved))
		}
		if running {
			errs = append(errs, u.startAndWait(ctx, old))
		}
		if err := errors.Join(errs...); err != nil {
			return fmt.Errorf("%w\ny no se pudo volver atrás del todo: %v\nEl backup está en %s", cause, err, saved)
		}
		if saved != "" {
			_ = os.RemoveAll(saved) // es igual a lo que quedó: no sirve para --rollback
		}
		return fmt.Errorf("%w\nSe volvió a %s y a la base de antes", cause, old)
	}
	if u.hasDB {
		dir, err := u.backup(ctx)
		if err != nil {
			err = fmt.Errorf("backup: %w (no se cambió nada)", err)
			if running {
				err = errors.Join(err, u.svc.Start())
			}
			return err
		}
		saved = dir
		fmt.Fprintf(u.out, "Backup en %s\n", dir)
	}
	if restore != "" {
		if err := u.restoreDB(restore); err != nil {
			return undo(fmt.Errorf("restaurar la base: %w", err))
		}
	}
	if err := u.replaceBin(newBin); err != nil {
		return undo(fmt.Errorf("reemplazar %s: %w", u.bin, err))
	}
	if running {
		fmt.Fprintf(u.out, "Arrancando %s…\n", want)
		if err := u.startAndWait(ctx, want); err != nil {
			return undo(err)
		}
	}
	if bs := u.backups(); len(bs) > keepBackups {
		for _, b := range bs[:len(bs)-keepBackups] {
			_ = os.RemoveAll(b)
		}
	}
	fmt.Fprintf(u.out, "Listo: bgh %s.\n", want)
	if !running {
		fmt.Fprintln(u.out, "El host no estaba corriendo: arrancalo cuando quieras (`bgh start`, o el servicio).")
	}
	return nil
}
