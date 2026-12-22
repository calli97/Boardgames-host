package gameengine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/calli97/Boardgames-host/internal/game"
	"github.com/calli97/Boardgames-host/internal/room"
)

type oneGame struct{ p *game.Package }

func (o oneGame) Install(context.Context, string, string, func(float64)) (*game.Package, error) {
	return o.p, nil
}

func readAll(c *room.Client) []map[string]any {
	var out []map[string]any
	for {
		select {
		case b := <-c.Outbox():
			var m map[string]any
			_ = json.Unmarshal(b, &m)
			out = append(out, m)
		default:
			return out
		}
	}
}

func lastState(t *testing.T, c *room.Client) map[string]any {
	t.Helper()
	var st map[string]any
	for _, m := range readAll(c) {
		if m["t"] == "match.state" {
			st = m
		}
	}
	if st == nil {
		t.Fatal("no llegó match.state")
	}
	return st
}

func TestRoomWithEngine(t *testing.T) {
	ctx := context.Background()
	p := pkg(t, "hidden.js")
	p.Manifest = game.Manifest{ID: "hidden", Name: "Oculto", Version: "1.0.0", Players: game.PlayerRange{Min: 2, Max: 3}}
	g := testDB(t)
	e := &Engine{DB: g, Seed: fixedSeed(3), Packages: pkgs{"hidden": p}}
	rm := room.New(room.Config{Installer: oneGame{p}, Engine: e.ForRoom()})

	a := room.NewClient(room.User{ID: "1", Name: "Nahuel", Role: "admin"})
	b := room.NewClient(room.User{ID: "2", Name: "Ana", Role: "guest"})
	s := room.NewClient(room.User{ID: "3", Name: "Mira", Role: "player"})
	for _, c := range []*room.Client{a, b, s} {
		rm.Join(c)
	}
	do := func(c *room.Client, msg string) { rm.Handle(ctx, c, []byte(msg)) }
	do(a, `{"t":"admin.chooseGame","repo":"calli97/oculto"}`)
	for rm.State().Phase != room.PhaseConfiguring {
		time.Sleep(time.Millisecond)
	}
	do(a, `{"t":"seat.take","seat":0}`)
	do(b, `{"t":"seat.take","seat":1}`)
	do(a, `{"t":"admin.start"}`)
	if rm.State().Phase != room.PhasePlaying {
		t.Fatalf("fase %s", rm.State().Phase)
	}
	va, vb, vs := lastState(t, a), lastState(t, b), lastState(t, s)
	handA := va["view"].(map[string]any)["hand"].([]any)
	handB := vb["view"].(map[string]any)["hand"].([]any)
	if va["me"] != "p1" || vb["me"] != "p2" || vs["me"] != nil || vs["view"].(map[string]any)["hand"] != nil || len(handA) != 3 {
		t.Fatalf("vistas: %v / %v / %v", va, vb, vs)
	}
	raw, _ := json.Marshal(vb)
	for _, c := range handA {
		if strings.Contains(string(raw), c.(string)) {
			t.Fatalf("Ana ve la carta %v de Nahuel", c)
		}
	}
	// Nahuel juega; todos reciben el estado nuevo con seq 1.
	do(a, `{"t":"match.move","moveId":"x1","move":{"play":"`+handA[0].(string)+`"}}`)
	if st := lastState(t, b); st["seq"] != 1.0 || st["status"].(map[string]any)["activePlayers"].([]any)[0] != "p2" {
		t.Fatalf("después de jugar: %v", st)
	}
	// Ana intenta jugar una carta de Nahuel: la lógica la rechaza.
	do(b, `{"t":"match.move","moveId":"x2","move":{"play":"`+handA[1].(string)+`"}}`)
	var res map[string]any
	for _, m := range readAll(b) {
		if m["t"] == "match.moveResult" {
			res = m
		}
	}
	if res["ok"] != false || res["error"].(map[string]any)["code"] != "not_in_hand" {
		t.Fatalf("carta ajena: %v", res)
	}
	_ = handB

	// Reinicio del host: la partida queda preparada en la sala nueva y cada uno
	// cae en su lugar al entrar; sigue cuando el admin la continúa.
	rm2 := room.New(room.Config{Engine: e.ForRoom()})
	if err := e.RestoreInto(ctx, rm2); err != nil {
		t.Fatal(err)
	}
	if st := rm2.State(); st.Phase != room.PhaseConfiguring || st.Saved == nil || st.Saved.Seq != 1 {
		t.Fatalf("sala preparada: %+v", st)
	}
	a2 := room.NewClient(room.User{ID: "1", Name: "Nahuel", Role: "admin"})
	b2 := room.NewClient(room.User{ID: "2", Name: "Ana", Role: "guest"})
	rm2.Join(a2)
	rm2.Join(b2)
	rm2.Handle(ctx, a2, []byte(`{"t":"admin.start"}`))
	if st := lastState(t, b2); st["me"] != "p2" || st["seq"] != 1.0 {
		t.Fatalf("retomada: %v", st)
	}
	if rm2.State().Phase != room.PhasePlaying || len(*rm2.State().Seats) != 2 {
		t.Fatalf("sala retomada: %+v", rm2.State())
	}
}
