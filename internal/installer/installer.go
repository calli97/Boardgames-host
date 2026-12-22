// Package installer baja juegos de GitHub Releases (D-12), los verifica y
// los guarda en DATA/games/OWNER/REPO/VERSION/ (D-13). Cualquier repo sirve
// (D-18), con aviso la primera vez que aparece un autor nuevo.
package installer

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/game"
)

// Límites por defecto.
const (
	DefaultMaxZip          = 50 << 20  // bytes del zip
	DefaultMaxUncompressed = 200 << 20 // bytes extraídos en total
	DefaultMaxFiles        = 2000
	maxAPIBody             = 2 << 20
)

// ManifestFile es el nombre del manifest en la raíz del zip.
const ManifestFile = "boardgame.json"

var (
	ErrBadRepo   = errors.New(`repo inválido: usá "usuario/repo" o la URL de GitHub`)
	ErrNoRelease = errors.New("el repo no tiene un release con ese tag (o no tiene releases)")
	ErrNoZip     = errors.New("el release no tiene un .zip con boardgame.json en la raíz")
	ErrInUse     = errors.New("hay una partida en curso o guardada con esa versión del juego")
)

// Installer implementa room.Installer.
type Installer struct {
	DB      *gorm.DB
	DataDir string
	HostAPI string
	Logger  *slog.Logger

	APIBase string // default https://api.github.com
	Token   string // opcional (GITHUB_TOKEN): sube el límite de la API
	Client  *http.Client

	MaxZip, MaxUncompressed int64
	MaxFiles                int
	Now                     func() time.Time

	mu sync.Mutex // una instalación a la vez (la Sala y el panel pueden pedir la misma)
}

func (in *Installer) logger() *slog.Logger {
	if in.Logger != nil {
		return in.Logger
	}
	return slog.Default()
}

func (in *Installer) now() time.Time {
	if in.Now != nil {
		return in.Now().UTC()
	}
	return time.Now().UTC()
}

func (in *Installer) client() *http.Client {
	if in.Client != nil {
		return in.Client
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

func (in *Installer) limits() (zipMax, uncMax int64, files int) {
	zipMax, uncMax, files = in.MaxZip, in.MaxUncompressed, in.MaxFiles
	if zipMax == 0 {
		zipMax = DefaultMaxZip
	}
	if uncMax == 0 {
		uncMax = DefaultMaxUncompressed
	}
	if files == 0 {
		files = DefaultMaxFiles
	}
	return
}

// GamesDir es DATA/games.
func (in *Installer) GamesDir() string { return filepath.Join(in.DataDir, "games") }

var nameRE = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]{0,99})$`)

// ParseRepo acepta "owner/repo", "github.com/owner/repo" o la URL completa
// (también .../releases/tag/vX, que devuelve el tag). Devuelve en minúsculas.
func ParseRepo(s string) (owner, repo, tag string, err error) {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(s, "/")
	if strings.Contains(s, "://") {
		u, perr := url.Parse(s)
		if perr != nil || (u.Host != "github.com" && u.Host != "www.github.com") {
			return "", "", "", ErrBadRepo
		}
		s = strings.Trim(u.Path, "/")
	} else {
		s = strings.TrimPrefix(s, "github.com/")
		s = strings.TrimPrefix(s, "www.github.com/")
	}
	parts := strings.Split(s, "/")
	if len(parts) >= 5 && parts[2] == "releases" && parts[3] == "tag" {
		tag = strings.Join(parts[4:], "/")
		parts = parts[:2]
	}
	if len(parts) != 2 {
		return "", "", "", ErrBadRepo
	}
	owner, repo = parts[0], strings.TrimSuffix(parts[1], ".git")
	if !nameRE.MatchString(owner) || !nameRE.MatchString(repo) || owner == "." || repo == ".." {
		return "", "", "", ErrBadRepo
	}
	return strings.ToLower(owner), strings.ToLower(repo), tag, nil
}

// CheckAuthor dice si el dueño del repo nunca se instaló antes (D-18).
func (in *Installer) CheckAuthor(ctx context.Context, repoInput string) (owner string, isNew bool, err error) {
	owner, _, _, err = ParseRepo(repoInput)
	if err != nil {
		return "", false, err
	}
	var n int64
	err = in.DB.WithContext(ctx).Model(&db.Game{}).Where("owner = ?", owner).Count(&n).Error
	return owner, n == 0, err
}

type release struct {
	TagName string  `json:"tag_name"`
	Assets  []asset `json:"assets"`
}

type asset struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	URL  string `json:"browser_download_url"`
	// APIURL es la URL del asset en la API; con token es la que sirve para
	// repos privados (Accept: application/octet-stream).
	APIURL string `json:"url"`
}

func (in *Installer) apiGet(ctx context.Context, path string, v any) error {
	base := in.APIBase
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "boardgames-host")
	if in.Token != "" {
		req.Header.Set("Authorization", "Bearer "+in.Token)
	}
	res, err := in.client().Do(req)
	if err != nil {
		return fmt.Errorf("GitHub: %w", err)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return ErrNoRelease
	case res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusTooManyRequests:
		return errors.New("GitHub limitó los pedidos; probá en un rato o configurá GITHUB_TOKEN")
	case res.StatusCode != http.StatusOK:
		return fmt.Errorf("GitHub respondió %s", res.Status)
	}
	return json.NewDecoder(io.LimitReader(res.Body, maxAPIBody)).Decode(v)
}

// zipCandidates ordena los .zip del release: primero los que se llaman como
// el juego o "boardgame", después el resto.
func zipCandidates(rel release, repo string) []asset {
	var out []asset
	for _, a := range rel.Assets {
		if strings.HasSuffix(strings.ToLower(a.Name), ".zip") {
			out = append(out, a)
		}
	}
	score := func(a asset) int {
		n := strings.ToLower(a.Name)
		switch {
		case strings.Contains(n, "boardgame"):
			return 0
		case strings.Contains(n, repo):
			return 1
		}
		return 2
	}
	sort.SliceStable(out, func(i, j int) bool { return score(out[i]) < score(out[j]) })
	if len(out) > 3 {
		out = out[:3]
	}
	return out
}

// Install baja (o reutiliza) el juego. progress va de 0 a 1.
func (in *Installer) Install(ctx context.Context, repoInput, tag string, progress func(float64)) (*game.Package, error) {
	owner, repo, urlTag, err := ParseRepo(repoInput)
	if err != nil {
		return nil, err
	}
	if tag == "" {
		tag = urlTag
	}
	if progress == nil {
		progress = func(float64) {}
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	// Con tag explícito, si ya está instalado no hace falta preguntarle a GitHub.
	if tag != "" {
		if p, err := in.lookup(ctx, owner, repo, "tag = ?", tag); err == nil {
			progress(1)
			return p, nil
		}
	}
	var rel release
	path := "/repos/" + owner + "/" + repo + "/releases/latest"
	if tag != "" {
		path = "/repos/" + owner + "/" + repo + "/releases/tags/" + url.PathEscape(tag)
	}
	if err := in.apiGet(ctx, path, &rel); err != nil {
		return nil, err
	}
	if p, err := in.lookup(ctx, owner, repo, "tag = ?", rel.TagName); err == nil {
		progress(1)
		return p, nil
	}
	progress(0.05)
	cands := zipCandidates(rel, repo)
	if len(cands) == 0 {
		return nil, ErrNoZip
	}
	var lastErr error = ErrNoZip
	for _, a := range cands {
		p, err := in.installAsset(ctx, owner, repo, rel.TagName, a, progress)
		if err == nil {
			return p, nil
		}
		lastErr = err
		if !errors.Is(err, errNoManifest) {
			return nil, err // zip con problemas reales: no seguir probando
		}
	}
	return nil, lastErr
}

var errNoManifest = errors.New("falta boardgame.json en la raíz del juego")

func (in *Installer) installAsset(ctx context.Context, owner, repo, tag string, a asset, progress func(float64)) (*game.Package, error) {
	zipMax, _, _ := in.limits()
	if a.Size > zipMax {
		return nil, fmt.Errorf("el zip ocupa %d MB (máximo %d MB)", a.Size>>20, zipMax>>20)
	}
	tmpRoot := filepath.Join(in.GamesDir(), ".tmp")
	if err := os.MkdirAll(tmpRoot, 0o700); err != nil {
		return nil, err
	}
	zf, err := os.CreateTemp(tmpRoot, "dl-*.zip")
	if err != nil {
		return nil, err
	}
	defer os.Remove(zf.Name())
	defer zf.Close()

	sum, err := in.download(ctx, a, zf, func(f float64) { progress(0.05 + 0.75*f) })
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(tmpRoot, "x-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir) // si se movió a su lugar, no queda nada que borrar
	if err := in.extract(zf, dir); err != nil {
		return nil, err
	}
	progress(0.9)
	man, err := in.validate(dir)
	if err != nil {
		return nil, err
	}
	if t := strings.TrimPrefix(tag, "v"); t != man.Version {
		return nil, fmt.Errorf("el tag %q no coincide con la versión %q del boardgame.json", tag, man.Version)
	}
	// Otra instalación pudo terminar mientras tanto.
	if p, err := in.lookup(ctx, owner, repo, "version = ?", man.Version); err == nil {
		progress(1)
		return p, nil
	}
	final := filepath.Join(in.GamesDir(), owner, repo, man.Version)
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(final) // restos de una instalación cortada
	if err := os.Rename(dir, final); err != nil {
		return nil, err
	}
	mj, _ := json.Marshal(man)
	// Llegar acá implica que el admin aceptó al autor (la sala pregunta antes).
	row := db.Game{Owner: owner, Repo: repo, Tag: tag, Version: man.Version, SHA256: sum, Manifest: string(mj),
		Path: final, InstalledAt: in.now(), TrustedAuthor: true}
	if err := in.DB.WithContext(ctx).Create(&row).Error; err != nil {
		_ = os.RemoveAll(final)
		return nil, err
	}
	in.logger().Info("juego instalado", "repo", owner+"/"+repo, "version", man.Version, "sha256", sum)
	progress(1)
	return in.load(&row)
}

func (in *Installer) download(ctx context.Context, a asset, w io.Writer, progress func(float64)) (string, error) {
	zipMax, _, _ := in.limits()
	src := a.URL
	if in.Token != "" && a.APIURL != "" {
		src = a.APIURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "boardgames-host")
	if src == a.APIURL {
		// Go no reenvía Authorization si GitHub redirige a otro dominio (S3).
		req.Header.Set("Accept", "application/octet-stream")
		req.Header.Set("Authorization", "Bearer "+in.Token)
	}
	res, err := in.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("descarga: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("descarga: %s", res.Status)
	}
	total := a.Size
	if total <= 0 {
		total = res.ContentLength
	}
	h := sha256.New()
	var n int64
	buf := make([]byte, 64<<10)
	lastReport := time.Time{}
	for {
		k, rerr := res.Body.Read(buf)
		if k > 0 {
			n += int64(k)
			if n > zipMax {
				return "", fmt.Errorf("el zip pasa el máximo de %d MB", zipMax>>20)
			}
			h.Write(buf[:k])
			if _, err := w.Write(buf[:k]); err != nil {
				return "", err
			}
			if total > 0 && time.Since(lastReport) > 100*time.Millisecond {
				progress(min(float64(n)/float64(total), 1))
				lastReport = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", fmt.Errorf("descarga: %w", rerr)
		}
	}
	progress(1)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extract descomprime con controles: sin rutas absolutas ni "..", sin
// symlinks ni archivos especiales, con tope de archivos y de bytes reales.
func (in *Installer) extract(f *os.File, dir string) error {
	_, uncMax, maxFiles := in.limits()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return fmt.Errorf("zip inválido: %w", err)
	}
	if len(zr.File) > maxFiles {
		return fmt.Errorf("el zip tiene %d archivos (máximo %d)", len(zr.File), maxFiles)
	}
	var total int64
	hasManifest := false
	for _, zf := range zr.File {
		name := zf.Name
		isDir := strings.HasSuffix(name, "/")
		clean := strings.TrimSuffix(name, "/")
		if clean == "" && isDir {
			continue
		}
		if !game.SafePath(clean) || strings.ContainsRune(clean, 0) || filepath.IsAbs(clean) || strings.Contains(clean, ":") {
			return fmt.Errorf("ruta peligrosa en el zip: %q", name)
		}
		mode := zf.Mode()
		if mode&os.ModeSymlink != 0 {
			return fmt.Errorf("el zip tiene un enlace simbólico: %q", name)
		}
		if !isDir && !mode.IsRegular() && mode&os.ModeType != 0 {
			return fmt.Errorf("el zip tiene un archivo especial: %q", name)
		}
		target := filepath.Join(dir, filepath.FromSlash(clean))
		if rel, err := filepath.Rel(dir, target); err != nil || strings.HasPrefix(rel, "..") {
			return fmt.Errorf("ruta peligrosa en el zip: %q", name)
		}
		if isDir || mode.IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if clean == ManifestFile {
			hasManifest = true
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := zf.Open()
		if err != nil {
			return fmt.Errorf("zip inválido (%s): %w", name, err)
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			rc.Close()
			return fmt.Errorf("archivo repetido o inválido en el zip: %q", name)
		}
		// Se cuentan los bytes reales: el tamaño del encabezado puede mentir (zip bomb).
		n, err := io.Copy(out, io.LimitReader(rc, uncMax-total+1))
		rc.Close()
		out.Close()
		if err != nil {
			return fmt.Errorf("zip inválido (%s): %w", name, err)
		}
		total += n
		if total > uncMax {
			return fmt.Errorf("el contenido del zip pasa el máximo de %d MB", uncMax>>20)
		}
	}
	if !hasManifest {
		return errNoManifest
	}
	return nil
}

func (in *Installer) validate(dir string) (*game.Manifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		return nil, errNoManifest
	}
	var m game.Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("boardgame.json inválido: %w", err)
	}
	if errs := m.Validate(in.HostAPI); len(errs) > 0 {
		return nil, fmt.Errorf("boardgame.json: %s", strings.Join(errs, "; "))
	}
	for what, p := range map[string]string{"logic": m.Logic, "client": m.Client} {
		st, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("boardgame.json: %s apunta a %q, que no está en el zip", what, p)
		}
	}
	return &m, nil
}

func (in *Installer) lookup(ctx context.Context, owner, repo, cond string, arg any) (*game.Package, error) {
	var row db.Game
	err := in.DB.WithContext(ctx).Where("owner = ? AND repo = ?", owner, repo).Where(cond, arg).First(&row).Error
	if err != nil {
		return nil, err
	}
	p, err := in.load(&row)
	if err != nil {
		in.logger().Warn("juego registrado pero dañado en disco, se reinstala", "repo", owner+"/"+repo, "err", err)
		_ = in.DB.WithContext(ctx).Delete(&row).Error
		return nil, err
	}
	return p, nil
}

func (in *Installer) load(row *db.Game) (*game.Package, error) {
	var m game.Manifest
	if err := json.Unmarshal([]byte(row.Manifest), &m); err != nil {
		return nil, err
	}
	logic, err := os.ReadFile(filepath.Join(row.Path, filepath.FromSlash(m.Logic)))
	if err != nil {
		return nil, err
	}
	return &game.Package{Owner: row.Owner, Repo: row.Repo, Tag: row.Tag, Manifest: m, Logic: logic, Dir: row.Path}, nil
}

// Package implementa gameengine.PackageSource: key es "owner/repo".
func (in *Installer) Package(ctx context.Context, key, version string) (*game.Package, error) {
	owner, repo, ok := strings.Cut(key, "/")
	if !ok {
		return nil, fmt.Errorf("juego %q no viene de GitHub", key)
	}
	return in.lookup(ctx, owner, repo, "version = ?", version)
}

// List devuelve los juegos instalados.
func (in *Installer) List(ctx context.Context) ([]db.Game, error) {
	var out []db.Game
	err := in.DB.WithContext(ctx).Order("owner, repo, installed_at DESC").Find(&out).Error
	return out, err
}

// Remove borra una versión instalada si no la usa una partida en curso ni una guardada.
func (in *Installer) Remove(ctx context.Context, id int64) error {
	var row db.Game
	if err := in.DB.WithContext(ctx).First(&row, id).Error; err != nil {
		return err
	}
	var n int64
	in.DB.WithContext(ctx).Model(&db.Match{}).
		Where("game_id = ? AND game_version = ? AND phase = ?", row.Owner+"/"+row.Repo, row.Version, db.MatchPlaying).Count(&n)
	if n > 0 {
		return ErrInUse
	}
	if err := in.DB.WithContext(ctx).Delete(&row).Error; err != nil {
		return err
	}
	if rel, err := filepath.Rel(in.GamesDir(), row.Path); err == nil && !strings.HasPrefix(rel, "..") {
		_ = os.RemoveAll(row.Path)
	}
	return nil
}

// Dir devuelve la carpeta de una versión instalada (para servir su front).
func (in *Installer) Dir(ctx context.Context, owner, repo, version string) (string, error) {
	var row db.Game
	err := in.DB.WithContext(ctx).Where("owner = ? AND repo = ? AND version = ?", strings.ToLower(owner), strings.ToLower(repo), version).First(&row).Error
	return row.Path, err
}

// LoadDir valida un juego ya descomprimido (boardgame.json, logic y client)
// y lo devuelve como paquete. Lo usa `bgh validate`.
func LoadDir(dir, hostAPI string) (*game.Package, error) {
	in := &Installer{HostAPI: hostAPI}
	m, err := in.validate(dir)
	if err != nil {
		return nil, err
	}
	logic, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(m.Logic)))
	if err != nil {
		return nil, err
	}
	return &game.Package{Manifest: *m, Logic: logic, Dir: dir}, nil
}

// ExtractZip descomprime un zip de juego en dir con los mismos controles que
// una instalación.
func ExtractZip(path, dir string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	in := &Installer{}
	zipMax, _, _ := in.limits()
	if st, err := f.Stat(); err == nil && st.Size() > zipMax {
		return fmt.Errorf("el zip pasa el máximo de %d MB", zipMax>>20)
	}
	return in.extract(f, dir)
}
