package installer

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/calli97/Boardgames-host/internal/db"
)

type entry struct {
	name string
	body string
	mode os.FileMode // 0 = archivo común
}

func makeZip(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.mode != 0 {
			h.SetMode(e.mode)
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func manifest(version string, mod func(map[string]any)) string {
	m := map[string]any{
		"id": "contador", "name": "Contador", "version": version, "hostApi": "1",
		"players": map[string]int{"min": 1, "max": 4},
		"logic":   "logic.js", "client": "client/index.html",
	}
	if mod != nil {
		mod(m)
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func goodZip(t *testing.T, version string) []byte {
	return makeZip(t, []entry{
		{name: "boardgame.json", body: manifest(version, nil)},
		{name: "logic.js", body: "globalThis.__boardgame__ = {};"},
		{name: "client/", mode: os.ModeDir | 0o755},
		{name: "client/index.html", body: "<!doctype html><script src=main.js></script>"},
		{name: "client/main.js", body: "console.log(1)"},
	})
}

// fakeGitHub sirve releases de "ana/contador": tag → zip.
type fakeGitHub struct {
	srv       *httptest.Server
	releases  map[string][]byte // tag → zip
	latest    string
	assetName string
	downloads atomic.Int32
	lieSize   int64 // si > 0, el "size" que dice la API
}

func newFake(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{releases: map[string][]byte{}, assetName: "contador-boardgame.zip"}
	mux := http.NewServeMux()
	rel := func(w http.ResponseWriter, tag string) {
		z, ok := f.releases[tag]
		if !ok {
			http.NotFound(w, nil)
			return
		}
		size := int64(len(z))
		if f.lieSize > 0 {
			size = f.lieSize
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"tag_name": tag,
			"assets": []map[string]any{
				{"name": "source.tar.gz", "size": 10, "browser_download_url": f.srv.URL + "/nope"},
				{"name": f.assetName, "size": size, "browser_download_url": f.srv.URL + "/dl/" + tag, "url": f.srv.URL + "/api-asset/" + tag},
			},
		})
	}
	mux.HandleFunc("GET /repos/ana/contador/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		if f.latest == "" {
			http.NotFound(w, r)
			return
		}
		rel(w, f.latest)
	})
	mux.HandleFunc("GET /repos/ana/contador/releases/tags/{tag}", func(w http.ResponseWriter, r *http.Request) {
		rel(w, r.PathValue("tag"))
	})
	mux.HandleFunc("GET /dl/{tag}", func(w http.ResponseWriter, r *http.Request) {
		f.downloads.Add(1)
		_, _ = w.Write(f.releases[r.PathValue("tag")])
	})
	mux.HandleFunc("GET /api-asset/{tag}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secreto" || r.Header.Get("Accept") != "application/octet-stream" {
			http.Error(w, "no", http.StatusNotFound)
			return
		}
		f.downloads.Add(1)
		_, _ = w.Write(f.releases[r.PathValue("tag")])
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func newInstaller(t *testing.T, f *fakeGitHub) *Installer {
	t.Helper()
	dir := t.TempDir()
	g, err := db.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return &Installer{DB: g, DataDir: dir, HostAPI: "1", APIBase: f.srv.URL}
}

func TestParseRepo(t *testing.T) {
	cases := []struct{ in, owner, repo, tag string }{
		{"Ana/Contador", "ana", "contador", ""},
		{"github.com/ana/contador", "ana", "contador", ""},
		{"https://github.com/ana/contador.git", "ana", "contador", ""},
		{"https://github.com/ana/contador/releases/tag/v1.2.0", "ana", "contador", "v1.2.0"},
	}
	for _, c := range cases {
		o, r, tg, err := ParseRepo(c.in)
		if err != nil || o != c.owner || r != c.repo || tg != c.tag {
			t.Errorf("ParseRepo(%q) = %q %q %q %v", c.in, o, r, tg, err)
		}
	}
	for _, bad := range []string{"", "ana", "ana/../x", "https://evil.com/ana/x", "a/b/c", "../x", "ana/.."} {
		if _, _, _, err := ParseRepo(bad); err == nil {
			t.Errorf("ParseRepo(%q) debería fallar", bad)
		}
	}
}

func TestInstallAndReuse(t *testing.T) {
	f := newFake(t)
	f.releases["v1.0.0"] = goodZip(t, "1.0.0")
	f.latest = "v1.0.0"
	in := newInstaller(t, f)
	ctx := context.Background()

	_, isNew, err := in.CheckAuthor(ctx, "ana/contador")
	if err != nil || !isNew {
		t.Fatalf("autor nuevo: %v %v", isNew, err)
	}
	var last float64
	pkg, err := in.Install(ctx, "https://github.com/Ana/Contador", "", func(p float64) {
		if p < last {
			t.Errorf("progreso para atrás: %v → %v", last, p)
		}
		last = p
	})
	if err != nil {
		t.Fatal(err)
	}
	if last != 1 || pkg.Key() != "ana/contador" || pkg.Manifest.Version != "1.0.0" || pkg.Tag != "v1.0.0" {
		t.Fatalf("pkg = %+v progreso %v", pkg, last)
	}
	if want := filepath.Join(in.DataDir, "games", "ana", "contador", "1.0.0"); pkg.Dir != want {
		t.Fatalf("dir %s, quiero %s", pkg.Dir, want)
	}
	if _, err := os.Stat(filepath.Join(pkg.Dir, "client", "main.js")); err != nil {
		t.Fatal(err)
	}
	if _, isNew, _ := in.CheckAuthor(ctx, "ana/otro"); isNew {
		t.Fatal("ana ya es conocida")
	}
	rows, _ := in.List(ctx)
	if len(rows) != 1 || len(rows[0].SHA256) != 64 {
		t.Fatalf("rows = %+v", rows)
	}

	// Segunda vez: reutiliza (latest consulta la API pero no descarga).
	if _, err := in.Install(ctx, "ana/contador", "", nil); err != nil {
		t.Fatal(err)
	}
	// Con tag explícito ni siquiera pregunta a GitHub.
	f.srv.Close()
	if _, err := in.Install(ctx, "ana/contador", "v1.0.0", nil); err != nil {
		t.Fatal(err)
	}
	if n := f.downloads.Load(); n != 1 {
		t.Fatalf("%d descargas, quiero 1", n)
	}
	// Retomar partida.
	if p, err := in.Package(ctx, "ana/contador", "1.0.0"); err != nil || len(p.Logic) == 0 {
		t.Fatalf("Package: %v", err)
	}
	if d, err := in.Dir(ctx, "Ana", "Contador", "1.0.0"); err != nil || d != pkg.Dir {
		t.Fatalf("Dir: %q %v", d, err)
	}
	// Borrar.
	if err := in.Remove(ctx, rows[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pkg.Dir); !os.IsNotExist(err) {
		t.Fatal("la carpeta debería haberse borrado")
	}
}

func TestRemoveInUse(t *testing.T) {
	f := newFake(t)
	f.releases["v1.0.0"] = goodZip(t, "1.0.0")
	in := newInstaller(t, f)
	ctx := context.Background()
	if _, err := in.Install(ctx, "ana/contador", "v1.0.0", nil); err != nil {
		t.Fatal(err)
	}
	err := in.DB.Exec(`INSERT INTO matches (game_id, game_version, phase, seed, rng_state, players, user_ids, options, state, status, created_at, updated_at)
		VALUES ('ana/contador', '1.0.0', 'playing', '', x'', '[]', '{}', '{}', '{}', '{}', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`).Error
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := in.List(ctx)
	if err := in.Remove(ctx, rows[0].ID); !errors.Is(err, ErrInUse) {
		t.Fatalf("err = %v, quiero ErrInUse", err)
	}
}

func TestInstallRejects(t *testing.T) {
	logic := entry{name: "logic.js", body: "x"}
	client := entry{name: "client/index.html", body: "x"}
	ok := func(v string) entry { return entry{name: "boardgame.json", body: manifest(v, nil)} }
	cases := []struct {
		name    string
		entries []entry
		cfg     func(*Installer)
		want    string
	}{
		{"zip-slip", []entry{ok("1.0.0"), logic, client, {name: "../../evil.sh", body: "x"}}, nil, "ruta peligrosa"},
		{"zip-slip anidado", []entry{ok("1.0.0"), logic, client, {name: "client/../../evil", body: "x"}}, nil, "ruta peligrosa"},
		{"absoluta", []entry{ok("1.0.0"), logic, client, {name: "/etc/evil", body: "x"}}, nil, "ruta peligrosa"},
		{"windows", []entry{ok("1.0.0"), logic, client, {name: `..\evil`, body: "x"}}, nil, "ruta peligrosa"},
		{"unidad", []entry{ok("1.0.0"), logic, client, {name: "C:/evil", body: "x"}}, nil, "ruta peligrosa"},
		{"symlink", []entry{ok("1.0.0"), logic, client, {name: "client/link", body: "/etc/passwd", mode: os.ModeSymlink | 0o777}}, nil, "enlace simbólico"},
		{"repetido", []entry{ok("1.0.0"), logic, logic, client}, nil, "repetido"},
		{"sin manifest", []entry{logic, client}, nil, "boardgame.json"},
		{"manifest en subcarpeta", []entry{{name: "pkg/boardgame.json", body: manifest("1.0.0", nil)}, logic, client}, nil, "boardgame.json"},
		{"hostApi", []entry{{name: "boardgame.json", body: manifest("1.0.0", func(m map[string]any) { m["hostApi"] = "2" })}, logic, client}, nil, "hostApi"},
		{"falta logic", []entry{ok("1.0.0"), client}, nil, "logic"},
		{"falta client", []entry{ok("1.0.0"), logic}, nil, "client"},
		{"versión distinta al tag", []entry{ok("1.0.1"), logic, client}, nil, "no coincide"},
		{"demasiados archivos", []entry{ok("1.0.0"), logic, client, {name: "a", body: "x"}}, func(in *Installer) { in.MaxFiles = 3 }, "archivos"},
		{"zip bomb", []entry{ok("1.0.0"), logic, client, {name: "bomb", body: strings.Repeat("0", 1<<20)}}, func(in *Installer) { in.MaxUncompressed = 64 << 10 }, "máximo"},
		{"zip grande", []entry{ok("1.0.0"), logic, client, {name: "big", body: strings.Repeat("0", 1<<20)}}, func(in *Installer) { in.MaxZip = 1 << 10 }, "máximo"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t)
			f.releases["v1.0.0"] = makeZip(t, c.entries)
			in := newInstaller(t, f)
			if c.cfg != nil {
				c.cfg(in)
			}
			_, err := in.Install(context.Background(), "ana/contador", "v1.0.0", nil)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, quiero algo con %q", err, c.want)
			}
			// No queda nada instalado ni basura fuera de .tmp.
			rows, _ := in.List(context.Background())
			if len(rows) != 0 {
				t.Fatalf("quedó instalado: %+v", rows)
			}
			if _, err := os.Stat(filepath.Join(in.DataDir, "games", "ana")); !os.IsNotExist(err) {
				t.Fatal("quedó una carpeta del juego")
			}
			if _, err := os.Stat(filepath.Join(filepath.Dir(in.DataDir), "evil.sh")); !os.IsNotExist(err) {
				t.Fatal("zip-slip escribió fuera")
			}
			left, _ := os.ReadDir(filepath.Join(in.GamesDir(), ".tmp"))
			if len(left) != 0 {
				t.Fatalf("quedaron temporales: %v", left)
			}
		})
	}
}

func TestSizeFromAPIIsNotTrusted(t *testing.T) {
	f := newFake(t)
	f.releases["v1.0.0"] = makeZip(t, []entry{
		{name: "boardgame.json", body: manifest("1.0.0", nil)},
		{name: "logic.js", body: "x"}, {name: "client/index.html", body: "x"},
		{name: "big", body: randomText(256 << 10)},
	})
	f.lieSize = 100 // la API dice 100 bytes, pero se baja más
	in := newInstaller(t, f)
	in.MaxZip = 16 << 10
	_, err := in.Install(context.Background(), "ana/contador", "v1.0.0", nil)
	if err == nil || !strings.Contains(err.Error(), "máximo") {
		t.Fatalf("err = %v", err)
	}
}

func TestNoRelease(t *testing.T) {
	f := newFake(t)
	in := newInstaller(t, f)
	if _, err := in.Install(context.Background(), "ana/contador", "", nil); !errors.Is(err, ErrNoRelease) {
		t.Fatalf("err = %v", err)
	}
	f.releases["v1.0.0"] = goodZip(t, "1.0.0")
	f.assetName = "notes.txt"
	if _, err := in.Install(context.Background(), "ana/contador", "v1.0.0", nil); !errors.Is(err, ErrNoZip) {
		t.Fatalf("err = %v", err)
	}
}

func TestTokenHeader(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		http.NotFound(w, r)
	}))
	defer srv.Close()
	g, _ := db.Open(context.Background(), t.TempDir())
	in := &Installer{DB: g, DataDir: t.TempDir(), HostAPI: "1", APIBase: srv.URL, Token: "tkn"}
	_, _ = in.Install(context.Background(), "ana/contador", "", nil)
	if got != "Bearer tkn" {
		t.Fatalf("Authorization = %q", got)
	}
}

func randomText(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func TestPrivateRepoWithToken(t *testing.T) {
	f := newFake(t)
	f.releases["v1.0.0"] = goodZip(t, "1.0.0")
	in := newInstaller(t, f)
	in.Token = "secreto"
	if _, err := in.Install(context.Background(), "ana/contador", "v1.0.0", nil); err != nil {
		t.Fatal(err)
	}
}
