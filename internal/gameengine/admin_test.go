package gameengine

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/room"
)

func moveCode(t *testing.T, c *room.Client) string {
	t.Helper()
	for _, m := range readAll(c) {
		if m["t"] != "match.moveResult" {
			continue
		}
		if m["ok"] == true {
			return "ok"
		}
		return m["error"].(map[string]any)["code"].(string)
	}
	t.Fatal("no llegó match.moveResult")
	return ""
}

func TestAdminMovesAndRemovesPlayer(t *testing.T) {
	s := newSavedTable(t)
	s.p.Logic = pkg(t, "leave.js").Logic
	// El admin mira; juegan tres.
	admin, ana, beto, caro := s.join("1", "Nahuel", "admin"), s.join("2", "Ana", "guest"), s.join("3", "Beto", "player"), s.join("4", "Caro", "guest")
	s.choose(admin)
	s.do(ana, `{"t":"seat.take","seat":0,"color":"rojo"}`)
	s.do(beto, `{"t":"seat.take","seat":1,"color":"azul"}`)
	s.do(caro, `{"t":"seat.take","seat":2,"color":"verde"}`)
	if s.rm.State().CanRemove {
		t.Fatal("sin partida no se saca a nadie")
	}
	s.do(admin, `{"t":"admin.start"}`)
	if !s.rm.State().CanRemove {
		t.Fatal("el juego permite sacar jugadores")
	}
	for _, x := range []struct {
		c     *room.Client
		admin bool
	}{{admin, true}, {ana, false}} {
		if v := lastState(t, x.c)["view"].(map[string]any); v["admin"] != x.admin {
			t.Fatalf("ctx.admin en la vista: %v", v)
		}
	}

	// Por otro mueve solo el admin, aunque los demás lo pidan igual.
	try := func(c *room.Client, mv string) string {
		readAll(c)
		s.do(c, `{"t":"match.move","moveId":"m","move":%s}`, mv)
		return moveCode(t, c)
	}
	for _, x := range []struct {
		c        *room.Client
		mv, want string
	}{
		{beto, `{"add":1,"player":"p1"}`, "not_your_turn"},
		{ana, `{"add":1,"player":"p2"}`, "admin"},
		{ana, `{"add":1,"player":"p2","admin":true}`, "admin"},
		{admin, `{"add":1,"player":"p1"}`, "ok"},
	} {
		if got := try(x.c, x.mv); got != x.want {
			t.Fatalf("%s: %s, quiero %s", x.mv, got, x.want)
		}
	}
	if by := lastState(t, ana)["view"].(map[string]any)["by"]; !reflect.DeepEqual(by, []any{nil}) {
		t.Fatalf("movió el admin, que no juega: %v", by)
	}

	// Sacar: solo el admin y solo a quien se desconectó.
	s.expectErr(ana, "forbidden", `{"t":"admin.removePlayer","playerId":"p2"}`)
	s.expectErr(admin, "bad_member", `{"t":"admin.removePlayer","playerId":"p2"}`)
	s.expectErr(admin, "bad_member", `{"t":"admin.removePlayer","playerId":"p9"}`)
	s.rm.Leave(beto)
	readAll(ana)
	s.do(admin, `{"t":"admin.removePlayer","playerId":"p2"}`)
	st := lastState(t, ana)
	v := st["view"].(map[string]any)
	if !reflect.DeepEqual(v["out"], []any{"p2"}) || !reflect.DeepEqual(v["left"], []any{"p2"}) || !reflect.DeepEqual(st["status"].(map[string]any)["activePlayers"], []any{"p3"}) {
		t.Fatalf("sigue sin Beto: %v", st)
	}
	s.wantSeats("0:Ana/rojo 1:Beto/azul 2:Caro/verde ")
	if seat := (*s.rm.State().Seats)[1]; !seat.Left || seat.UserID != "" {
		t.Fatalf("lugar del que salió: %+v", seat)
	}
	s.expectErr(admin, "bad_member", `{"t":"admin.removePlayer","playerId":"p2"}`)
	// Si vuelve, mira.
	beto = s.join("3", "Beto", "player")
	if st := lastState(t, beto); st["me"] != nil {
		t.Fatalf("el que salió vuelve a mirar: %v", st)
	}
	var moves []db.MatchMove
	if err := s.e.DB.Order("seq").Find(&moves).Error; err != nil || len(moves) != 2 || moves[1].Move != `{"type":"host.remove"}` {
		t.Fatalf("jugadas guardadas: %+v %v", moves, err)
	}

	// Si el juego no lo acepta o falla, no cambia nada.
	s.rm.Leave(ana)
	s.do(admin, `{"t":"match.move","moveId":"m","move":{"add":6,"player":"p3"}}`)
	s.expectErr(admin, "bad_member", `{"t":"admin.removePlayer","playerId":"p1"}`)
	s.do(admin, `{"t":"match.move","moveId":"m","move":{"add":1,"player":"p1"}}`)
	s.expectErr(admin, "engine_error", `{"t":"admin.removePlayer","playerId":"p1"}`)
	if seat := (*s.rm.State().Seats)[0]; seat.Left {
		t.Fatal("no salió")
	}

	// La partida guardada se sigue sin el que salió, y nadie ocupa su lugar.
	s.restart()
	admin = s.join("1", "Nahuel", "admin")
	s.join("3", "Beto", "player")
	ana = s.join("2", "Ana", "guest")
	s.wantSeats("0:Ana/rojo 1:Beto/azul ")
	s.expectErr(admin, "bad_seat", `{"t":"admin.assignSeat","seat":1,"userId":"3"}`)
	s.expectErr(admin, "bad_players", `{"t":"admin.start"}`)
	s.join("4", "Caro", "guest")
	readAll(ana)
	s.do(admin, `{"t":"admin.start"}`)
	if st := lastState(t, ana); st["me"] != "p1" || st["view"].(map[string]any)["total"] != 8.0 {
		t.Fatalf("sigue: %v", st)
	}
	if !(*s.rm.State().Seats)[1].Left {
		t.Fatal("sigue marcado como que salió")
	}
}

// Un juego sin `remove` ni `adminMoves` anda como siempre.
func TestAdminWithOldGame(t *testing.T) {
	ctx := context.Background()
	s := newSavedTable(t)
	admin, ana := s.join("1", "Nahuel", "admin"), s.join("2", "Ana", "guest")
	s.choose(admin)
	s.do(ana, `{"t":"seat.take","seat":0}`)
	s.do(admin, `{"t":"seat.take","seat":1}`)
	s.do(admin, `{"t":"admin.start"}`)
	if s.rm.State().CanRemove {
		t.Fatal("este juego no permite sacar a nadie")
	}
	readAll(admin)
	s.do(admin, `{"t":"match.move","moveId":"m","move":{"add":1}}`)
	if got := moveCode(t, admin); got != "not_your_turn" {
		t.Fatal(got)
	}
	s.rm.Leave(ana)
	s.expectErr(admin, "bad_member", `{"t":"admin.removePlayer","playerId":"p1"}`)

	m, err := s.e.NewMatch(ctx, pkg(t, "hidden.js"), players3, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if merr, err := m.Remove(ctx, "p1"); err != nil || merr == nil || merr.Code != "unsupported" {
		t.Fatalf("%v %v", merr, err)
	}
	if b, _ := json.Marshal(m.players); string(b) != `[{"id":"p1","name":"Nahuel","seat":0},{"id":"p2","name":"Ana","seat":1},{"id":"p3","name":"Beto","seat":2}]` {
		t.Fatalf("jugadores: %s", b)
	}
}
