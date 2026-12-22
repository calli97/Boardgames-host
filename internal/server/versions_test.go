package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/calli97/Boardgames-host/internal/auth"
	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/game"
	"github.com/calli97/Boardgames-host/internal/gameengine"
	"github.com/calli97/Boardgames-host/internal/installer"
	"github.com/calli97/Boardgames-host/internal/room"
)

// versionGames es un instalador en memoria: actualizar agrega la 2.0.0.
type versionGames struct {
	fakeGames
	fail      error
	installed int
	during    func() // corre durante la descarga
}

func (f *versionGames) List(context.Context) ([]db.Game, error) { return slices.Clone(f.list), nil }

func (f *versionGames) Remove(_ context.Context, id int64) error {
	f.list = slices.DeleteFunc(f.list, func(g db.Game) bool { return g.ID == id })
	return nil
}

func (f *versionGames) InstallUpdate(context.Context, int64) (*installer.Update, error) {
	f.installed++
	if f.fail != nil {
		return nil, f.fail
	}
	if f.during != nil {
		f.during()
	}
	f.list = append(f.list, db.Game{ID: 9, Owner: "x", Repo: "ludo", Version: "2.0.0", Manifest: "{}"})
	return &installer.Update{Current: "2.0.0", Latest: "v2.0.0"}, nil
}

func (f *versionGames) versions() string {
	s := ""
	for _, g := range f.list {
		s += g.Repo + "@" + g.Version + " "
	}
	return s
}

func TestUpdateAndDeleteWithMatches(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*versionGames, *room.Room, func(method, path string) (int, map[string]any), func(repo, version string) int64, func() int64) {
		g, err := db.OpenFile(ctx, filepath.Join(t.TempDir(), "t.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close(g) })
		st := auth.NewStore(g)
		if _, err := st.CreateUser(ctx, "nahuel", "clave-larga", db.RoleAdmin); err != nil {
			t.Fatal(err)
		}
		fg := &versionGames{}
		fg.list = []db.Game{
			{ID: 1, Owner: "x", Repo: "ludo", Version: "1.0.0", Manifest: "{}"},
			{ID: 2, Owner: "x", Repo: "ludo", Version: "1.1.0", Manifest: "{}"},
			{ID: 3, Owner: "x", Repo: "otro", Version: "1.0.0", Manifest: "{}"},
		}
		rm := room.New(room.Config{Engine: (&gameengine.Engine{DB: g}).ForRoom()})
		srv := httptest.NewServer(New(Config{Static: fstest.MapFS{"index.html": {Data: []byte("x")}}, Auth: auth.NewService(st, nil), Room: rm, Games: fg}))
		t.Cleanup(srv.Close)
		admin := client(t)
		login(t, admin, srv.URL, "nahuel", "clave-larga")
		do := func(method, path string) (int, map[string]any) {
			return doJSON(t, admin, method, srv.URL+"/api/admin/games"+path, "")
		}
		add := func(repo, version string) int64 {
			m := db.Match{GameID: "x/" + repo, GameVersion: version, Phase: db.MatchPlaying,
				Players: `[{"id":"p1","name":"Ana","seat":0}]`, Status: `{"phase":"playing"}`, State: "{}", RNGState: []byte{1}}
			if err := g.Create(&m).Error; err != nil {
				t.Fatal(err)
			}
			return m.ID
		}
		count := func() (n int64) { g.Model(&db.Match{}).Count(&n); return }
		return fg, rm, do, add, count
	}

	t.Run("actualizar avisa y después borra", func(t *testing.T) {
		fg, _, do, add, count := setup(t)
		a, b := add("ludo", "1.0.0"), add("ludo", "1.1.0")
		add("otro", "1.0.0")
		_, body := do("GET", "")
		if ms := body["games"].([]any)[0].(map[string]any)["matches"].([]any); len(ms) != 1 || ms[0].(map[string]any)["id"] != float64(b) {
			t.Fatalf("partidas de la 1.1.0: %v", ms)
		}
		for _, q := range []string{"", fmt.Sprintf("?deleteMatches=%d", a)} {
			if code, body := do("POST", "/2/update"+q); code != http.StatusConflict || body["error"] != "has_matches" {
				t.Fatalf("%q: %d %v", q, code, body)
			}
		}
		if fg.installed != 0 || count() != 3 {
			t.Fatal("sin confirmar no se toca nada")
		}
		q := fmt.Sprintf("?deleteMatches=%d,%d", a, b)
		fg.fail = fmt.Errorf("GitHub respondió 500")
		if code, _ := do("POST", "/2/update"+q); code != http.StatusBadGateway || count() != 3 || fg.versions() != "ludo@1.0.0 ludo@1.1.0 otro@1.0.0 " {
			t.Fatalf("si falla la descarga no se pierde nada: %d %d %s", code, count(), fg.versions())
		}
		fg.fail = nil
		if code, body := do("POST", "/2/update"+q); code != 200 || body["current"] != "2.0.0" {
			t.Fatalf("actualizar: %d %v", code, body)
		}
		if count() != 1 || fg.versions() != "otro@1.0.0 ludo@2.0.0 " {
			t.Fatalf("quedan %d partidas y %s", count(), fg.versions())
		}
	})

	t.Run("una partida que empieza durante la descarga no se borra", func(t *testing.T) {
		fg, _, do, add, count := setup(t)
		fg.during = func() { add("ludo", "1.1.0") }
		if code, _ := do("POST", "/2/update"); code != 200 || count() != 1 || fg.versions() != "ludo@1.1.0 otro@1.0.0 ludo@2.0.0 " {
			t.Fatalf("%d %d %s", code, count(), fg.versions())
		}
	})

	t.Run("borrar una versión cargada en la sala", func(t *testing.T) {
		fg, rm, do, add, count := setup(t)
		id := add("ludo", "1.0.0")
		pkg := &game.Package{Owner: "x", Repo: "ludo", Manifest: game.Manifest{Name: "Ludo", Version: "1.0.0"}}
		if err := rm.Prepare(&room.LoadedMatch{SavedMatch: room.SavedMatch{ID: id}, Package: pkg}); err != nil {
			t.Fatal(err)
		}
		if code, _ := do("DELETE", "/1"); code != http.StatusConflict || rm.State().Phase != room.PhaseConfiguring {
			t.Fatalf("sin confirmar: %d", code)
		}
		if code, _ := do("DELETE", "/1?deleteMatches=x"); code != http.StatusBadRequest {
			t.Fatalf("id inválido: %d", code)
		}
		if code, _ := do("DELETE", fmt.Sprintf("/1?deleteMatches=%d", id)); code != http.StatusNoContent {
			t.Fatalf("borrar: %d", code)
		}
		if rm.State().Phase != room.PhaseLobby || count() != 0 || fg.versions() != "ludo@1.1.0 otro@1.0.0 " {
			t.Fatalf("%s %d %s", rm.State().Phase, count(), fg.versions())
		}
	})
}
