package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"gorm.io/gorm"

	"github.com/calli97/Boardgames-host/internal/auth"
	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/installer"
	"github.com/calli97/Boardgames-host/internal/room"
)

type fakeGames struct {
	dir     string
	removed []int64
	list    []db.Game // nil = solo "ana/contador"
}

func (f *fakeGames) List(context.Context) ([]db.Game, error) {
	if f.list != nil {
		return f.list, nil
	}
	return []db.Game{{ID: 7, Owner: "ana", Repo: "contador", Version: "1.0.0",
		Manifest: `{"name":"Contador","players":{"min":1,"max":4}}`}}, nil
}

func (f *fakeGames) Remove(_ context.Context, id int64) error {
	if id != 7 {
		return gorm.ErrRecordNotFound
	}
	f.removed = append(f.removed, id)
	return nil
}

func (f *fakeGames) CheckUpdate(_ context.Context, id int64) (*installer.Update, error) {
	if id != 7 {
		return nil, gorm.ErrRecordNotFound
	}
	return &installer.Update{Current: "1.0.0", Latest: "v1.1.0", Available: true}, nil
}

func (f *fakeGames) InstallUpdate(_ context.Context, id int64) (*installer.Update, error) {
	return nil, errors.New("GitHub respondió 500")
}

func (f *fakeGames) Dir(_ context.Context, owner, repo, version string) (string, error) {
	if owner == "ana" && repo == "contador" && version == "1.0.0" {
		return f.dir, nil
	}
	return "", gorm.ErrRecordNotFound
}

func gamesServer(t *testing.T) (*httptest.Server, *fakeGames) {
	t.Helper()
	dir := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "client"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "client", "index.html"), []byte("<p>hola</p>"), 0o644))
	must(os.WriteFile(filepath.Join(dir, "client", "main.js"), []byte("1"), 0o644))
	must(os.WriteFile(filepath.Join(filepath.Dir(dir), "secreto.txt"), []byte("no"), 0o644))

	g, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	must(err)
	t.Cleanup(func() { _ = db.Close(g) })
	st := auth.NewStore(g)
	_, err = st.CreateUser(context.Background(), "nahuel", "clave-admin", db.RoleAdmin)
	must(err)
	fg := &fakeGames{dir: dir}
	srv := httptest.NewServer(New(Config{
		Static: fstest.MapFS{"index.html": {Data: []byte("x")}},
		Auth:   auth.NewService(st, nil),
		Room:   room.New(room.Config{ServerVersion: "test"}),
		Games:  fg,
	}))
	t.Cleanup(srv.Close)
	return srv, fg
}

func TestServeGameFiles(t *testing.T) {
	srv, _ := gamesServer(t)
	res, err := http.Get(srv.URL + "/games/ana/contador/1.0.0/client/main.js")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || string(body) != "1" {
		t.Fatalf("main.js: %d %q", res.StatusCode, body)
	}
	csp := res.Header.Get("Content-Security-Policy")
	base := srv.URL + "/games/ana/contador/1.0.0/"
	for _, want := range []string{"default-src 'none'", "script-src " + base + ";", "connect-src 'none'", "frame-ancestors 'self'", "sandbox allow-scripts"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP sin %q: %s", want, csp)
		}
	}
	if strings.Contains(csp, "script-src 'self'") {
		t.Error("script-src no debe usar 'self'")
	}
	if res.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("falta nosniff")
	}
	for path, want := range map[string]int{
		"/games/ana/contador/1.0.0/client/":           200, // index.html
		"/games/ana/contador/1.0.0/client":            404, // carpeta: sin listado
		"/games/ana/contador/1.0.0/../secreto.txt":    404,
		"/games/ana/contador/1.0.0/client/%2e%2e/x":   404,
		"/games/ana/contador/1.0.0/..%2f..%2fsecreto": 404,
		"/games/ana/contador/2.0.0/client/main.js":    404,
		"/games/ana/otro/1.0.0/client/main.js":        404,
	} {
		res, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != want || string(b) == "no" {
			t.Errorf("%s: %d (quiero %d) %q", path, res.StatusCode, want, b)
		}
	}
}

func TestAdminGamesAPI(t *testing.T) {
	srv, fg := gamesServer(t)
	if code, _ := doJSON(t, client(t), "GET", srv.URL+"/api/admin/games", ""); code != 401 {
		t.Fatalf("sin login: %d", code)
	}
	admin := client(t)
	login(t, admin, srv.URL, "nahuel", "clave-admin")
	code, m := doJSON(t, admin, "GET", srv.URL+"/api/admin/games", "")
	gs, _ := m["games"].([]any)
	if code != 200 || len(gs) != 1 || gs[0].(map[string]any)["name"] != "Contador" || gs[0].(map[string]any)["inUse"] != false {
		t.Fatalf("lista: %d %v", code, m)
	}
	if code, m := doJSON(t, admin, "POST", srv.URL+"/api/admin/games/7/check", ""); code != 200 || m["available"] != true || m["latest"] != "v1.1.0" {
		t.Fatalf("buscar versión: %d %v", code, m)
	}
	if code, _ := doJSON(t, admin, "POST", srv.URL+"/api/admin/games/8/check", ""); code != 404 {
		t.Fatalf("buscar inexistente: %d", code)
	}
	if code, m := doJSON(t, admin, "POST", srv.URL+"/api/admin/games/7/update", ""); code != 502 || m["message"] == nil {
		t.Fatalf("error al instalar: %d %v", code, m)
	}
	if code, _ := doJSON(t, client(t), "POST", srv.URL+"/api/admin/games/7/update", ""); code != 401 {
		t.Fatalf("actualizar sin login: %d", code)
	}
	if code, _ := doJSON(t, admin, "DELETE", srv.URL+"/api/admin/games/8", ""); code != 404 {
		t.Fatalf("borrar inexistente: %d", code)
	}
	if code, _ := doJSON(t, admin, "DELETE", srv.URL+"/api/admin/games/7", ""); code != 204 || len(fg.removed) != 1 {
		t.Fatalf("borrar: %d %v", code, fg.removed)
	}
}

func TestListGamesNewestFirst(t *testing.T) {
	srv, fg := gamesServer(t)
	fg.list = []db.Game{
		{ID: 1, Owner: "ana", Repo: "contador", Version: "1.9.0", Manifest: "{}"},
		{ID: 2, Owner: "ana", Repo: "contador", Version: "1.10.0", Manifest: "{}"},
		{ID: 3, Owner: "ana", Repo: "ludo", Version: "1.0.0", Manifest: "{}"},
	}
	admin := client(t)
	login(t, admin, srv.URL, "nahuel", "clave-admin")
	_, m := doJSON(t, admin, "GET", srv.URL+"/api/admin/games", "")
	var got []string
	for _, g := range m["games"].([]any) {
		g := g.(map[string]any)
		got = append(got, g["repo"].(string)+" "+g["version"].(string))
	}
	if strings.Join(got, ", ") != "contador 1.10.0, contador 1.9.0, ludo 1.0.0" {
		t.Fatalf("orden: %v", got)
	}
}
