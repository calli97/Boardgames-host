package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/calli97/Boardgames-host/internal/auth"
	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/gameengine"
	"github.com/calli97/Boardgames-host/internal/room"
)

func TestSavedMatchesAPI(t *testing.T) {
	ctx := context.Background()
	g, err := db.OpenFile(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(g) })
	st := auth.NewStore(g)
	for name, role := range map[string]string{"nahuel": db.RoleAdmin, "ana": db.RolePlayer} {
		if _, err := st.CreateUser(ctx, name, "clave-larga", role); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []db.Match{{GameID: "x/ludo", Phase: db.MatchPlaying}, {GameID: "x/otro", Phase: db.MatchPlaying}, {GameID: "x/ludo", Phase: db.MatchOver}} {
		m.Players, m.Status, m.State, m.RNGState = `[{"id":"p1","name":"Ana","seat":0}]`, `{"phase":"playing"}`, `{"secreto":1}`, []byte{1}
		if err := g.Create(&m).Error; err != nil {
			t.Fatal(err)
		}
	}
	e := &gameengine.Engine{DB: g}
	srv := httptest.NewServer(New(Config{Static: fstest.MapFS{"index.html": {Data: []byte("x")}},
		Auth: auth.NewService(st, nil), Room: room.New(room.Config{Engine: e.ForRoom()})}))
	t.Cleanup(srv.Close)

	player, admin := client(t), client(t)
	login(t, player, srv.URL, "ana", "clave-larga")
	login(t, admin, srv.URL, "nahuel", "clave-larga")
	url := srv.URL + "/api/admin/matches"
	if code := get(t, player, url); code != http.StatusForbidden {
		t.Fatalf("jugador: %d", code)
	}
	code, body := doJSON(t, admin, "GET", url+"?game=x/ludo", "")
	ms, _ := body["matches"].([]any)
	if code != 200 || len(ms) != 1 {
		t.Fatalf("lista: %d %v", code, body)
	}
	m := ms[0].(map[string]any)
	if m["players"].([]any)[0].(map[string]any)["name"] != "Ana" || m["state"] != nil {
		t.Fatalf("partida: %v", m)
	}
	if code, _ := doJSON(t, admin, "DELETE", url+"/1", ""); code != http.StatusNoContent {
		t.Fatalf("borrar: %d", code)
	}
	if code, _ := doJSON(t, admin, "DELETE", url+"/3", ""); code != http.StatusNotFound {
		t.Fatalf("una terminada no es una guardada: %d", code)
	}
}
