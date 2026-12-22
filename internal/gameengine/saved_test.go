package gameengine

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/calli97/Boardgames-host/internal/game"
	"github.com/calli97/Boardgames-host/internal/room"
)

type savedTable struct {
	t  *testing.T
	e  *Engine
	rm *room.Room
	p  *game.Package
}

func newSavedTable(t *testing.T) *savedTable {
	p := pkg(t, "counter.js")
	p.Manifest = game.Manifest{ID: "counter", Name: "Contador", Version: "1.0.0",
		Players: game.PlayerRange{Min: 2, Max: 4}, Colors: []string{"rojo", "azul", "verde"}}
	now := time.Date(2026, 12, 21, 20, 0, 0, 0, time.UTC)
	e := &Engine{DB: testDB(t), Seed: fixedSeed(1), Packages: pkgs{"counter": p},
		Now: func() time.Time { now = now.Add(time.Hour); return now }}
	s := &savedTable{t: t, e: e, p: p}
	s.restart()
	return s
}

// restart simula apagar y prender el host.
func (s *savedTable) restart() {
	s.rm = room.New(room.Config{Installer: oneGame{s.p}, Engine: s.e.ForRoom()})
	if err := s.e.RestoreInto(context.Background(), s.rm); err != nil && !errors.Is(err, ErrNoActive) {
		s.t.Fatal(err)
	}
}

func (s *savedTable) join(id, name, role string) *room.Client {
	c := room.NewClient(room.User{ID: id, Name: name, Role: role})
	s.rm.Join(c)
	return c
}

func (s *savedTable) do(c *room.Client, msg string, args ...any) {
	s.rm.Handle(context.Background(), c, []byte(fmt.Sprintf(msg, args...)))
}

func (s *savedTable) expectErr(c *room.Client, code, msg string, args ...any) {
	s.t.Helper()
	readAll(c)
	s.do(c, msg, args...)
	for _, m := range readAll(c) {
		if m["t"] == "error" && m["code"] == code {
			return
		}
	}
	s.t.Fatalf("%s: esperaba el error %s", msg, code)
}

func (s *savedTable) choose(admin *room.Client) {
	s.do(admin, `{"t":"admin.chooseGame","repo":"x/counter"}`)
	for s.rm.State().Phase != room.PhaseConfiguring {
		time.Sleep(time.Millisecond)
	}
}

// seats devuelve quién está en cada lugar, p. ej. "0:Ana/rojo 1:Beto/azul".
func (s *savedTable) seats() string {
	out := ""
	for _, x := range *s.rm.State().Seats {
		out += fmt.Sprintf("%d:%s/%s ", x.Seat, x.Name, x.Color)
	}
	return out
}

func (s *savedTable) wantSeats(want string) {
	s.t.Helper()
	if got := s.seats(); got != want {
		s.t.Fatalf("lugares %q, quiero %q", got, want)
	}
}

func (s *savedTable) saved() []room.SavedMatch {
	s.t.Helper()
	l, err := s.rm.SavedMatches(context.Background(), "counter")
	if err != nil {
		s.t.Fatal(err)
	}
	return l
}

func TestSaveSeveralAndLoad(t *testing.T) {
	ctx := context.Background()
	s := newSavedTable(t)
	admin, ana, beto := s.join("1", "Nahuel", "admin"), s.join("2", "Ana", "guest"), s.join("3", "Beto", "guest")

	// Dos partidas del mismo juego: una de tres y otra de dos.
	s.choose(admin)
	s.do(admin, `{"t":"seat.take","seat":0,"color":"rojo"}`)
	s.do(ana, `{"t":"seat.take","seat":1,"color":"azul"}`)
	s.do(beto, `{"t":"seat.take","seat":2,"color":"verde"}`)
	s.do(admin, `{"t":"admin.start"}`)
	s.do(admin, `{"t":"match.move","moveId":"a","move":{"add":3}}`)
	s.expectErr(ana, "forbidden", `{"t":"admin.saveAndLeave"}`)
	if l := s.saved(); len(l) != 0 {
		t.Fatalf("la que se está jugando no se ofrece: %+v", l)
	}
	s.do(admin, `{"t":"admin.saveAndLeave"}`)
	if s.rm.State().Phase != room.PhaseLobby {
		t.Fatal("guardar y salir vuelve al lobby")
	}
	s.choose(admin)
	s.do(ana, `{"t":"seat.take","seat":0}`)
	s.do(admin, `{"t":"seat.take","seat":1}`)
	s.do(admin, `{"t":"admin.start"}`)
	s.do(admin, `{"t":"admin.saveAndLeave"}`)

	l := s.saved()
	if len(l) != 2 || len(l[0].Players) != 2 || len(l[1].Players) != 3 || l[1].Seq != 1 || !l[0].UpdatedAt.After(l[1].UpdatedAt) {
		t.Fatalf("guardadas: %+v", l)
	}
	three := l[1]

	// Otro día: nada en la sala hasta que el admin elige. Beto entró con un
	// usuario nuevo y el mismo nombre; Ana no vino y está Caro.
	s.restart()
	if s.rm.State().Phase != room.PhaseLobby {
		t.Fatal("una partida guardada no se prepara sola")
	}
	admin = s.join("1", "Nahuel", "admin")
	s.join("4", "Caro", "guest")
	s.choose(admin)
	s.expectErr(admin, "load_failed", `{"t":"admin.loadMatch","id":999}`)
	s.do(admin, `{"t":"admin.loadMatch","id":%d}`, three.ID)
	s.wantSeats("0:Nahuel/rojo ")
	beto = s.join("9", "beto", "guest")
	s.wantSeats("0:Nahuel/rojo 2:beto/verde ")

	// Con 2 de 3 no se sigue, aunque el juego acepte 2. Los lugares son del admin.
	s.expectErr(admin, "bad_players", `{"t":"admin.start"}`)
	s.expectErr(beto, "forbidden", `{"t":"seat.take","seat":1}`)
	s.expectErr(beto, "forbidden", `{"t":"seat.leave"}`)
	s.expectErr(beto, "forbidden", `{"t":"admin.assignSeat","seat":1,"userId":"9"}`)
	s.expectErr(admin, "bad_seat", `{"t":"admin.assignSeat","seat":3,"userId":"4"}`)
	s.expectErr(admin, "bad_member", `{"t":"admin.assignSeat","seat":1,"userId":"77"}`)

	// El admin manda: Caro en el lugar de Ana, y cambia a beto por Nahuel.
	s.do(admin, `{"t":"admin.assignSeat","seat":1,"userId":"4"}`)
	s.do(admin, `{"t":"admin.assignSeat","seat":0,"userId":"9"}`)
	s.wantSeats("0:beto/rojo 1:Caro/azul 2:Nahuel/verde ")
	// Aunque llegue Ana, el lugar que tocó el admin no cambia, ni ocupado ni libre.
	ana = s.join("2", "Ana", "guest")
	s.do(admin, `{"t":"admin.assignSeat","seat":1}`)
	s.rm.Leave(ana)
	ana = s.join("2", "Ana", "guest")
	s.wantSeats("0:beto/rojo 2:Nahuel/verde ")
	s.do(admin, `{"t":"admin.assignSeat","seat":1,"userId":"4"}`)

	// Todos conectados, o no se sigue.
	s.rm.Leave(beto)
	s.expectErr(admin, "bad_players", `{"t":"admin.start"}`)
	beto = s.join("9", "beto", "guest")
	if err := s.rm.DeleteSaved(ctx, three.ID); !errors.Is(err, room.ErrSavedInUse) {
		t.Fatalf("borrar la que está cargada: %v", err)
	}
	s.do(admin, `{"t":"admin.start"}`)
	if st := lastState(t, admin); st["me"] != "p3" || st["seq"] != 1.0 || st["view"].(map[string]any)["total"] != 3.0 {
		t.Fatalf("sigue donde estaba: %v", st)
	}
	if st := lastState(t, ana); st["me"] != nil {
		t.Fatalf("Ana ahora mira: %v", st)
	}

	// Los lugares nuevos quedan guardados y, si el host se corta, la partida
	// queda preparada con ellos.
	s.restart()
	admin = s.join("1", "Nahuel", "admin")
	s.join("4", "Caro", "guest")
	s.wantSeats("1:Caro/azul 2:Nahuel/verde ")
	// Salir sin continuar no la pierde.
	s.do(admin, `{"t":"admin.abort"}`)
	if l := s.saved(); len(l) != 2 || l[1].ID != three.ID || l[1].Players[0].Name != "beto" || !l[1].UpdatedAt.Equal(three.UpdatedAt) {
		t.Fatalf("después de salir: %+v", l)
	}
	s.restart()
	if s.rm.State().Phase != room.PhaseLobby {
		t.Fatal("la que se dejó no se vuelve a preparar")
	}

	if err := s.rm.DeleteSaved(ctx, three.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.rm.DeleteSaved(ctx, three.ID); !errors.Is(err, ErrNoSaved) || len(s.saved()) != 1 {
		t.Fatalf("borrada: %v", err)
	}
}

// Si alguien se cambió el nombre, conserva su lugar aunque otro use ahora el viejo.
func TestLoadPrefersSameUser(t *testing.T) {
	s := newSavedTable(t)
	admin, ana := s.join("1", "Nahuel", "admin"), s.join("2", "Ana", "guest")
	s.choose(admin)
	s.do(admin, `{"t":"seat.take","seat":0}`)
	s.do(ana, `{"t":"seat.take","seat":1}`)
	s.do(admin, `{"t":"admin.start"}`)
	s.do(admin, `{"t":"admin.saveAndLeave"}`)
	id := s.saved()[0].ID

	s.restart()
	admin = s.join("1", "Nahuel", "admin")
	s.join("5", "Ana", "guest")
	s.join("2", "Anita", "guest")
	s.do(admin, `{"t":"admin.loadMatch","id":%d}`, id)
	s.wantSeats("0:Nahuel/ 1:Anita/ ")

	// Sin la versión con la que se guardó, no se carga.
	delete(s.e.Packages.(pkgs), "counter")
	s.expectErr(admin, "load_failed", `{"t":"admin.loadMatch","id":%d}`, id)
}

func TestDropVersionWhilePlaying(t *testing.T) {
	ctx := context.Background()
	s := newSavedTable(t)
	admin, ana := s.join("1", "Nahuel", "admin"), s.join("2", "Ana", "guest")
	s.choose(admin)
	s.do(admin, `{"t":"seat.take","seat":0}`)
	s.do(ana, `{"t":"seat.take","seat":1}`)
	s.do(admin, `{"t":"admin.start"}`)
	all, live, err := s.rm.Unfinished(ctx)
	if err != nil || len(all) != 1 || live != all[0].ID {
		t.Fatalf("%+v %d %v", all, live, err)
	}
	removed := 0
	remove := func() error { removed++; return nil }
	if err := s.rm.DropVersion(ctx, "counter", "1.0.0", nil, remove); !errors.Is(err, room.ErrUnconfirmed) || removed != 0 || s.rm.State().Phase != room.PhasePlaying {
		t.Fatalf("sin confirmar: %v", err)
	}
	// Otra versión del mismo juego no toca esta partida.
	if err := s.rm.DropVersion(ctx, "counter", "0.9.0", nil, remove); err != nil || s.rm.State().Phase != room.PhasePlaying {
		t.Fatalf("otra versión: %v", err)
	}
	if err := s.rm.DropVersion(ctx, "counter", "1.0.0", []int64{live}, remove); err != nil || removed != 2 {
		t.Fatalf("confirmada: %v", err)
	}
	if all, live, _ := s.rm.Unfinished(ctx); len(all) != 0 || live != 0 || s.rm.State().Phase != room.PhaseLobby {
		t.Fatalf("quedó algo: %+v %d", all, live)
	}
	s.expectErr(ana, "wrong_phase", `{"t":"seat.take","seat":0}`)
}
