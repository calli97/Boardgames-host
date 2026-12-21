package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"
	"gorm.io/gorm"

	"github.com/calli97/Boardgames-host/internal/auth"
	"github.com/calli97/Boardgames-host/internal/config"
	"github.com/calli97/Boardgames-host/internal/db"
)

// paths son las rutas de config y datos, con su orden de prioridad:
// flag > variable de entorno > config.toml > valor por defecto.
type paths struct {
	configFlag, dataFlag *string
}

func addPathFlags(fs *flag.FlagSet) paths {
	return paths{
		configFlag: fs.String("config", "", "archivo de configuración (default $BGH_CONFIG o ~/.config/boardgames-host/config.toml)"),
		dataFlag:   fs.String("data", "", "carpeta de datos (default $BGH_DATA, la del config o ~/.local/share/boardgames-host)"),
	}
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// load devuelve la ruta del config, su contenido (ya con la carpeta de
// datos resuelta) y si el archivo existía.
func (p paths) load() (string, config.Config, bool, error) {
	path := firstNonEmpty(*p.configFlag, os.Getenv("BGH_CONFIG"), config.DefaultPath())
	c, found, err := config.Load(path)
	if err != nil {
		return path, c, found, err
	}
	c.DataDir = firstNonEmpty(*p.dataFlag, os.Getenv("BGH_DATA"), c.DataDir)
	return path, c, found, nil
}

// prompter lee respuestas de la terminal. Comparte un único bufio.Reader
// para no perder datos entre preguntas.
type prompter struct {
	in  io.Reader
	br  *bufio.Reader
	out io.Writer
}

func newPrompter(in io.Reader, out io.Writer) *prompter {
	return &prompter{in: in, br: bufio.NewReader(in), out: out}
}

func (p *prompter) isTerminal() bool {
	f, ok := p.in.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func (p *prompter) line(question, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(p.out, "%s [%s]: ", question, def)
	} else {
		fmt.Fprintf(p.out, "%s: ", question)
	}
	s, err := p.br.ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || s == "") {
		return "", errors.New("no se pudo leer la respuesta")
	}
	if s = strings.TrimSpace(s); s == "" {
		return def, nil
	}
	return s, nil
}

// passwordFromStdin lee la primera línea de stdin (para scripts).
func (p *prompter) passwordFromStdin() (string, error) {
	s, err := p.br.ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || s == "") {
		return "", errors.New("no se pudo leer la contraseña de stdin")
	}
	return strings.TrimRight(s, "\r\n"), nil
}

// hiddenPassword pide la contraseña sin mostrarla, con confirmación.
func (p *prompter) hiddenPassword(question string) (string, error) {
	if !p.isTerminal() {
		return "", errors.New("no hay una terminal para pedir la contraseña: usá --password-stdin")
	}
	fd := int(p.in.(*os.File).Fd())
	for {
		fmt.Fprintf(p.out, "%s: ", question)
		a, err := term.ReadPassword(fd)
		fmt.Fprintln(p.out)
		if err != nil {
			return "", err
		}
		if len(a) < auth.MinPasswordLen {
			fmt.Fprintln(p.out, auth.ErrWeakPassword.Error()+". Probá de nuevo.")
			continue
		}
		fmt.Fprint(p.out, "Repetila: ")
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(p.out)
		if err != nil {
			return "", err
		}
		if string(a) != string(b) {
			fmt.Fprintln(p.out, "No coinciden. Probá de nuevo.")
			continue
		}
		return string(a), nil
	}
}

func (p *prompter) password(fromStdin bool, question string) (string, error) {
	if fromStdin {
		return p.passwordFromStdin()
	}
	return p.hiddenPassword(question)
}

func normalizeAddr(s string) (string, error) {
	s = strings.TrimSpace(s)
	if n, err := strconv.Atoi(s); err == nil {
		s = ":" + strconv.Itoa(n)
	}
	i := strings.LastIndex(s, ":")
	if i < 0 {
		return "", fmt.Errorf("dirección inválida %q (ejemplo: 8080 o :8080)", s)
	}
	n, err := strconv.Atoi(s[i+1:])
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("puerto inválido en %q", s)
	}
	return s, nil
}

func cmdInit(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := newFlags("init", stderr)
	pf := addPathFlags(fs)
	admin := fs.String("admin", "", "usuario admin (si falta, se pregunta)")
	pwStdin := fs.Bool("password-stdin", false, "leer la contraseña de la primera línea de stdin")
	addrFlag := fs.String("addr", "", "dirección y puerto del host (si falta, se pregunta; default :8080)")
	httpsAddrFlag := fs.String("https-addr", "", "puerto HTTPS (si falta, se pregunta; default :8443)")
	force := fs.Bool("force", false, "seguir aunque ya exista un admin (crea uno nuevo o le cambia la contraseña)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfgPath, cfg, _, err := pf.load()
	if err != nil {
		return err
	}
	g, err := db.Open(ctx, cfg.DataDir)
	if err != nil {
		return err
	}
	defer db.Close(g)
	st := auth.NewStore(g)
	if a, err := st.FirstAdmin(ctx); err == nil && !*force {
		return fmt.Errorf("ya hay un admin (%s) en %s: usá `bgh admin reset-password %s` o `bgh init --force`", a.Username, cfg.DataDir, a.Username)
	}

	p := newPrompter(stdin, stderr)
	interactive := *admin == "" || !*pwStdin
	if interactive && !*pwStdin && !p.isTerminal() {
		return errors.New("bgh init necesita una terminal, o --admin y --password-stdin")
	}
	if interactive {
		fmt.Fprintln(stderr, "Configuración inicial de BoardGames Host.")
	}
	username := *admin
	if username == "" {
		if username, err = p.line("Usuario admin", "admin"); err != nil {
			return err
		}
	}
	if !auth.ValidUsername(username) {
		return errors.New("usuario inválido: de 2 a 32 letras, números, '.', '-' o '_'")
	}
	pw, err := p.password(*pwStdin, "Contraseña (no se muestra)")
	if err != nil {
		return err
	}
	if len(pw) < auth.MinPasswordLen {
		return auth.ErrWeakPassword
	}
	addr := *addrFlag
	if addr == "" && interactive {
		port := "8080"
		if i := strings.LastIndex(cfg.Addr, ":"); i >= 0 && cfg.Addr[i+1:] != "" {
			port = cfg.Addr[i+1:]
		}
		if addr, err = p.line("Puerto", port); err != nil {
			return err
		}
	}
	if addr == "" {
		addr = cfg.Addr
	}
	if cfg.Addr, err = normalizeAddr(addr); err != nil {
		return err
	}
	httpsAddr := *httpsAddrFlag
	if httpsAddr == "" && interactive {
		port := "8443"
		if i := strings.LastIndex(cfg.HTTPSAddr, ":"); i >= 0 && cfg.HTTPSAddr[i+1:] != "" {
			port = cfg.HTTPSAddr[i+1:]
		}
		fmt.Fprintln(stderr, "HTTPS: el host pide solo un certificado de Let's Encrypt para tu IP pública.")
		fmt.Fprintln(stderr, "Para que ande desde afuera, en el router redirigí el puerto 443 (TCP) a esta máquina, a este puerto.")
		if httpsAddr, err = p.line("Puerto HTTPS", port); err != nil {
			return err
		}
	}
	if httpsAddr == "" {
		httpsAddr = firstNonEmpty(cfg.HTTPSAddr, ":8443")
	}
	if cfg.HTTPSAddr, err = normalizeAddr(httpsAddr); err != nil {
		return err
	}

	if err := createOrPromoteAdmin(ctx, st, username, pw); err != nil {
		return err
	}
	if err := config.Save(cfgPath, cfg); err != nil {
		return fmt.Errorf("guardar la configuración: %w", err)
	}
	fmt.Fprintf(stdout, "Listo.\n  Admin:  %s\n  Config: %s\n  Datos:  %s\n  Puerto: %s\n  HTTPS:  %s (redirigí el 443 del router a este puerto)\nArrancá el host con: bgh start\n",
		username, cfgPath, cfg.DataDir, cfg.Addr, cfg.HTTPSAddr)
	return nil
}

func createOrPromoteAdmin(ctx context.Context, st *auth.Store, username, pw string) error {
	u, err := st.FindUser(ctx, username)
	if errors.Is(err, auth.ErrNotFound) {
		_, err = st.CreateUser(ctx, username, pw, db.RoleAdmin)
		return err
	}
	if err != nil {
		return err
	}
	if err := st.SetPassword(ctx, username, pw); err != nil {
		return err
	}
	return st.SetRole(ctx, u.ID, db.RoleAdmin)
}

func cmdAdmin(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "reset-password" {
		return errors.New("uso: bgh admin reset-password <usuario> [--password-stdin]")
	}
	fs := newFlags("admin reset-password", stderr)
	pf := addPathFlags(fs)
	pwStdin := fs.Bool("password-stdin", false, "leer la contraseña de la primera línea de stdin")
	rest := args[1:]
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("uso: bgh admin reset-password <usuario> [--password-stdin]")
	}
	username := fs.Arg(0)
	if err := fs.Parse(fs.Args()[1:]); err != nil { // flags después del usuario
		return err
	}
	_, cfg, _, err := pf.load()
	if err != nil {
		return err
	}
	g, err := openExisting(ctx, cfg.DataDir)
	if err != nil {
		return err
	}
	defer db.Close(g)
	st := auth.NewStore(g)
	if _, err := st.FindUser(ctx, username); err != nil {
		return fmt.Errorf("%s: %w", username, err)
	}
	pw, err := newPrompter(stdin, stderr).password(*pwStdin, "Nueva contraseña para "+username)
	if err != nil {
		return err
	}
	if err := st.SetPassword(ctx, username, pw); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Contraseña de %s cambiada. Se cerraron sus sesiones.\n", username)
	return nil
}

// openExisting abre la base y falla con un mensaje claro si no hay admin.
func openExisting(ctx context.Context, dataDir string) (*gorm.DB, error) {
	if _, err := os.Stat(dataDir); errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no existe la carpeta de datos %s: corré `bgh init` primero", dataDir)
	}
	return db.Open(ctx, dataDir)
}
