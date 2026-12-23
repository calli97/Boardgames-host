package room

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/calli97/Boardgames-host/internal/game"
)

var testManifest = game.Manifest{
	ID: "contador", Name: "Contador", Version: "1.0.0", HostAPI: "1",
	Players: game.PlayerRange{Min: 2, Max: 3}, Logic: "logic.js", Client: "index.html",
	Colors:  []string{"rojo", "azul", "verde"},
	Options: []game.OptionDef{{ID: "meta", Label: "Meta", Type: "int", Default: json.RawMessage("10"), Min: ptr(5.0), Max: ptr(50.0)}},
}

func ptr[T any](v T) *T { return &v }

type fakeInstaller struct {
	gate chan struct{} // si no es nil, espera a que se cierre
	fail bool
}

func (f *fakeInstaller) Install(ctx context.Context, repo, tag string, progress func(float64)) (*game.Package, error) {
	progress(0.5)
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.fail {
		return nil, errors.New("no existe el repo")
	}
	return &game.Package{Manifest: testManifest}, nil
}

// fakeMatch: se suma por turnos hasta llegar a la meta. Cada jugador tiene
// un "secreto" que solo ve él.
type fakeMatch struct {
	players []game.Player
	total   int
	meta    int
	turn    int
	seq     int
	aborted bool
}

type fakeEngine struct {
	Engine // las partidas guardadas se prueban en gameengine, con la base
	last   *fakeMatch
}

func (e *fakeEngine) NewMatch(_ context.Context, _ *game.Package, players []game.Player, opts game.OptionValues, _ map[string]string) (Match, error) {
	e.last = &fakeMatch{players: players, meta: int(opts["meta"].(float64))}
	return e.last, nil
}

func (m *fakeMatch) Move(_ context.Context, p string, admin bool, mv json.RawMessage) (*game.MoveError, error) {
	var v struct{ Add int }
	_ = json.Unmarshal(mv, &v)
	if v.Add < 1 || v.Add > 3 {
		return &game.MoveError{Code: "bad", Message: "de 1 a 3"}, nil
	}
	m.total += v.Add
	m.turn = (m.turn + 1) % len(m.players)
	m.seq++
	return nil, nil
}

func (m *fakeMatch) View(_ context.Context, viewer string, admin bool) (json.RawMessage, error) {
	secret := ""
	if viewer != "" {
		secret = "secreto-de-" + viewer
	}
	return json.Marshal(map[string]any{"total": m.total, "secret": secret})
}

func (m *fakeMatch) CanRemove() bool                                         { return false }
func (m *fakeMatch) Remove(context.Context, string) (*game.MoveError, error) { return nil, nil }
func (m *fakeMatch) Status() game.Status {
	if m.total >= m.meta {
		return game.Status{Phase: "over", Ranking: [][]string{{m.players[(m.turn+len(m.players)-1)%len(m.players)].ID}}}
	}
	return game.Status{Phase: "playing", ActivePlayers: []string{m.players[m.turn].ID}}
}
func (m *fakeMatch) Seq() int                    { return m.seq }
func (m *fakeMatch) ID() int64                   { return 1 }
func (m *fakeMatch) Park(context.Context) error  { return nil }
func (m *fakeMatch) Abort(context.Context) error { m.aborted = true; return nil }

// ── helpers ───────────────────────────────────────────────────

type tc struct {
	*Client
	t *testing.T
}

func join(t *testing.T, r *Room, id, name, role string) tc {
	c := NewClient(User{ID: id, Name: name, Role: role})
	r.Join(c)
	return tc{c, t}
}

// drain devuelve los mensajes pendientes, decodificados.
func (c tc) drain() []map[string]any {
	var out []map[string]any
	for {
		select {
		case b := <-c.Outbox():
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				c.t.Fatal(err)
			}
			out = append(out, m)
		default:
			return out
		}
	}
}

func (c tc) last(typ string) map[string]any {
	var found map[string]any
	for _, m := range c.drain() {
		if m["t"] == typ {
			found = m
		}
	}
	if found == nil {
		c.t.Fatalf("no llegó ningún %q", typ)
	}
	return found
}

func (c tc) do(r *Room, msg string) { r.Handle(context.Background(), c.Client, []byte(msg)) }

func (c tc) expectErr(r *Room, msg, code string) {
	c.t.Helper()
	c.drain()
	c.do(r, msg)
	e := c.last("error")
	if e["code"] != code {
		c.t.Fatalf("%s: esperaba error %q, got %v", msg, code, e)
	}
}

func waitPhase(t *testing.T, r *Room, p Phase) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for r.State().Phase != p {
		if time.Now().After(deadline) {
			t.Fatalf("fase %s, esperaba %s", r.State().Phase, p)
		}
		time.Sleep(time.Millisecond)
	}
}

// ── tests ─────────────────────────────────────────────────────

func TestJoinLeaveMembers(t *testing.T) {
	r := New(Config{ServerVersion: "test"})
	a := join(t, r, "1", "Nahuel", "admin")
	msgs := a.drain()
	if msgs[0]["t"] != "welcome" || msgs[0]["you"].(map[string]any)["name"] != "Nahuel" || msgs[0]["serverVersion"] != "test" {
		t.Fatalf("welcome: %v", msgs[0])
	}
	if msgs[1]["t"] != "room" || msgs[1]["room"].(map[string]any)["phase"] != "lobby" {
		t.Fatalf("room: %v", msgs[1])
	}
	// Dos pestañas del mismo usuario: un solo miembro.
	b1 := join(t, r, "2", "Ana", "guest")
	b2 := join(t, r, "2", "Ana", "guest")
	if st := r.State(); len(st.Members) != 2 || !st.Members[1].Online {
		t.Fatalf("miembros: %+v", st.Members)
	}
	r.Leave(b1.Client)
	if st := r.State(); len(st.Members) != 2 || !st.Members[1].Online {
		t.Fatalf("con una pestaña abierta sigue online: %+v", st.Members)
	}
	r.Leave(b2.Client)
	if st := r.State(); len(st.Members) != 1 {
		t.Fatalf("sin asiento y sin conexiones se va: %+v", st.Members)
	}
	b2.do(r, `{"t":"ping"}`) // una conexión cerrada no hace nada
	a.drain()
	a.do(r, `{"t":"ping"}`)
	if a.last("pong") == nil {
		t.Fatal("pong")
	}
	a.expectErr(r, `{"t":"nada"}`, "unknown_message")
	a.expectErr(r, `no es json`, "bad_message")
}

func TestChat(t *testing.T) {
	now := time.Unix(1000, 0)
	r := New(Config{Now: func() time.Time { return now }})
	a := join(t, r, "1", "Nahuel", "admin")
	b := join(t, r, "2", "Ana", "player")
	a.drain()
	b.drain()
	a.do(r, `{"t":"chat.send","text":"  hola  "}`)
	m := b.last("chat")
	if m["from"] != "Nahuel" || m["text"] != "hola" || m["at"] != "1970-01-01T00:16:40Z" {
		t.Fatalf("chat: %v", m)
	}
	a.expectErr(r, `{"t":"chat.send","text":"`+strings.Repeat("x", MaxChatLen+1)+`"}`, "chat_too_long")
	for range ChatBurst - 1 {
		a.do(r, `{"t":"chat.send","text":"spam"}`)
	}
	a.expectErr(r, `{"t":"chat.send","text":"uno más"}`, "chat_rate")
	now = now.Add(2 * ChatRefill)
	a.drain()
	a.do(r, `{"t":"chat.send","text":"ya puedo"}`)
	if a.last("chat")["text"] != "ya puedo" {
		t.Fatal("se recarga con el tiempo")
	}
	// Quien llega después recibe el historial.
	c := join(t, r, "3", "Beto", "player")
	n := 0
	for _, m := range c.drain() {
		if m["t"] == "chat" {
			n++
		}
	}
	if n != ChatBurst+1 {
		t.Fatalf("historial: %d", n)
	}
}

func TestFullFlow(t *testing.T) {
	inst := &fakeInstaller{gate: make(chan struct{})}
	eng := &fakeEngine{}
	r := New(Config{Installer: inst, Engine: eng})
	a := join(t, r, "1", "Nahuel", "admin")
	b := join(t, r, "2", "Ana", "guest")
	s := join(t, r, "3", "Espectador", "player")

	b.expectErr(r, `{"t":"admin.chooseGame","repo":"x/y"}`, "forbidden")
	a.expectErr(r, `{"t":"seat.take","seat":0}`, "wrong_phase")
	a.expectErr(r, `{"t":"admin.start"}`, "wrong_phase")

	a.do(r, `{"t":"admin.chooseGame","repo":"calli97/contador","tag":"v1.0.0"}`)
	waitPhase(t, r, PhaseInstalling)
	deadline := time.Now().Add(time.Second)
	for r.State().InstallProgress == nil || *r.State().InstallProgress != 0.5 {
		if time.Now().After(deadline) {
			t.Fatal("progreso")
		}
		time.Sleep(time.Millisecond)
	}
	close(inst.gate)
	waitPhase(t, r, PhaseConfiguring)
	st := r.State()
	if st.Game == nil || st.Game.ID != "contador" || st.Options["meta"] != 10.0 || st.Seats == nil || len(*st.Seats) != 0 {
		t.Fatalf("configurando: %+v", st)
	}

	b.expectErr(r, `{"t":"seat.take","seat":3}`, "bad_seat")
	b.expectErr(r, `{"t":"seat.take","seat":0,"color":"violeta"}`, "bad_color")
	b.do(r, `{"t":"seat.take","seat":1,"color":"rojo"}`)
	a.expectErr(r, `{"t":"seat.take","seat":1}`, "seat_taken")
	a.expectErr(r, `{"t":"seat.take","seat":0,"color":"rojo"}`, "color_taken")
	a.expectErr(r, `{"t":"admin.start"}`, "bad_players")
	a.do(r, `{"t":"seat.take","seat":2,"color":"azul"}`)
	a.do(r, `{"t":"seat.take","seat":0,"color":"azul"}`) // cambiarse de asiento
	if seats := *r.State().Seats; len(seats) != 2 || seats[0].UserID != "1" || seats[1].Seat != 1 {
		t.Fatalf("asientos: %+v", seats)
	}
	a.expectErr(r, `{"t":"admin.setOptions","options":{"meta":1}}`, "bad_options")
	a.do(r, `{"t":"admin.setOptions","options":{"meta":5}}`)
	if r.State().Options["meta"] != 5.0 {
		t.Fatal("opciones")
	}

	// Empezar: los asientos se renumeran 0..n-1 y los ids son p1, p2.
	a.drain()
	b.drain()
	s.drain()
	a.do(r, `{"t":"admin.start"}`)
	if r.State().Phase != PhasePlaying || len(eng.last.players) != 2 || eng.last.players[1].ID != "p2" || eng.last.players[1].Seat != 1 || eng.last.players[1].Color != "rojo" {
		t.Fatalf("start: %+v %+v", r.State(), eng.last.players)
	}
	// Cada uno ve su vista; el espectador, la pública.
	ma, mb, ms := a.last("match.state"), b.last("match.state"), s.last("match.state")
	if ma["me"] != "p1" || ma["view"].(map[string]any)["secret"] != "secreto-de-p1" {
		t.Fatalf("vista admin: %v", ma)
	}
	if mb["me"] != "p2" || mb["view"].(map[string]any)["secret"] != "secreto-de-p2" {
		t.Fatalf("vista ana: %v", mb)
	}
	if ms["me"] != nil || ms["view"].(map[string]any)["secret"] != "" {
		t.Fatalf("vista espectador: %v", ms)
	}
	if st := ma["status"].(map[string]any); st["phase"] != "playing" || st["activePlayers"].([]any)[0] != "p1" {
		t.Fatalf("status: %v", st)
	}

	mv := func(c tc, id, body string) map[string]any {
		c.drain()
		c.do(r, `{"t":"match.move","moveId":"`+id+`","move":`+body+`}`)
		return c.last("match.moveResult")
	}
	if res := mv(b, "m1", `{"add":1}`); res["ok"] != false || res["error"].(map[string]any)["code"] != "not_your_turn" {
		t.Fatalf("turno ajeno: %v", res)
	}
	if res := mv(s, "m2", `{"add":1}`); res["error"].(map[string]any)["code"] != "spectator" {
		t.Fatalf("espectador: %v", res)
	}
	if res := mv(a, "m3", `{"add":9}`); res["ok"] != false || res["error"].(map[string]any)["code"] != "bad" {
		t.Fatalf("jugada inválida: %v", res)
	}
	if res := mv(a, "m4", `{"add":3}`); res["ok"] != true || res["moveId"] != "m4" {
		t.Fatalf("jugada ok: %v", res)
	}
	if st := b.last("match.state"); st["seq"] != 1.0 || st["view"].(map[string]any)["total"] != 3.0 {
		t.Fatalf("estado después de la jugada: %v", st)
	}

	// Reconexión: Ana cierra y vuelve; conserva el asiento y recibe el estado.
	r.Leave(b.Client)
	if seats := *r.State().Seats; len(seats) != 2 || r.State().Members[1].Online {
		t.Fatalf("sigue sentada offline: %+v", r.State())
	}
	b2 := join(t, r, "2", "Ana", "guest")
	if st := b2.last("match.state"); st["me"] != "p2" {
		t.Fatalf("reconexión: %v", st)
	}
	if res := mv(b2, "m5", `{"add":2}`); res["ok"] != true {
		t.Fatalf("mueve después de reconectar: %v", res)
	}
	// 3 + 2 llega a la meta (5): resultados, gana p2.
	if r.State().Phase != PhaseResults {
		t.Fatalf("fase: %s", r.State().Phase)
	}
	if st := s.last("match.state")["status"].(map[string]any); st["phase"] != "over" || st["ranking"].([]any)[0].([]any)[0] != "p2" {
		t.Fatalf("over: %v", st)
	}
	if res := mv(a, "m6", `{"add":1}`); res["error"].(map[string]any)["code"] != "no_match" {
		t.Fatalf("jugada en resultados: %v", res)
	}
	a.do(r, `{"t":"admin.abort"}`)
	if st := r.State(); st.Phase != PhaseLobby || st.Game != nil || st.Seats != nil {
		t.Fatalf("vuelta al lobby: %+v", st)
	}
	if !eng.last.aborted {
		t.Fatal("abort llama al match")
	}
}

func TestInstallFailAndAbort(t *testing.T) {
	r := New(Config{Installer: &fakeInstaller{fail: true}})
	a := join(t, r, "1", "Nahuel", "admin")
	a.do(r, `{"t":"admin.chooseGame","repo":"x/y"}`)
	waitPhase(t, r, PhaseLobby)
	time.Sleep(5 * time.Millisecond)
	found := false
	for _, m := range a.drain() {
		if m["t"] == "error" && m["code"] == "install_failed" {
			found = true
		}
	}
	if !found {
		t.Fatal("falta el error de instalación")
	}
	// Cancelar una instalación en curso.
	inst := &fakeInstaller{gate: make(chan struct{})}
	r2 := New(Config{Installer: inst})
	b := join(t, r2, "1", "Nahuel", "admin")
	b.do(r2, `{"t":"admin.chooseGame","repo":"x/y"}`)
	waitPhase(t, r2, PhaseInstalling)
	b.do(r2, `{"t":"admin.abort"}`)
	close(inst.gate)
	time.Sleep(10 * time.Millisecond)
	if r2.State().Phase != PhaseLobby {
		t.Fatalf("la instalación cancelada no debe pasar a configurando: %s", r2.State().Phase)
	}
	b.expectErr(r2, `{"t":"admin.abort"}`, "wrong_phase")
}

func TestSlowClientIsKicked(t *testing.T) {
	r := New(Config{})
	a := join(t, r, "1", "Nahuel", "admin")
	slow := join(t, r, "2", "Lento", "player")
	_ = slow
	for i := range clientBufSize + 10 {
		a.do(r, fmt.Sprintf(`{"t":"ping","n":%d}`, i))
		a.drain()
		r.mu.Lock()
		r.broadcastRoom()
		r.mu.Unlock()
	}
	select {
	case <-slow.Done():
	default:
		t.Fatal("el cliente que no lee tiene que quedar afuera")
	}
	select {
	case <-a.Done():
		t.Fatal("el que lee no")
	default:
	}
}

type checkingInstaller struct {
	fakeInstaller
	known map[string]bool
}

func (c *checkingInstaller) CheckAuthor(_ context.Context, repo string) (string, bool, error) {
	owner, _, _ := strings.Cut(repo, "/")
	return owner, !c.known[owner], nil
}

func TestNewAuthorNeedsConfirm(t *testing.T) {
	inst := &checkingInstaller{known: map[string]bool{"ana": true}}
	r := New(Config{Installer: inst})
	a := join(t, r, "1", "Nahuel", "admin")
	a.drain()
	a.do(r, `{"t":"admin.chooseGame","repo":"beto/juego"}`)
	var got map[string]any
	for _, m := range a.drain() {
		if m["t"] == "error" {
			got = m
		}
	}
	if got == nil || got["code"] != "new_author" || got["author"] != "beto" {
		t.Fatalf("quiero new_author de beto, llegó %v", got)
	}
	if r.State().Phase != PhaseLobby {
		t.Fatal("sin confirmar no se instala")
	}
	a.do(r, `{"t":"admin.chooseGame","repo":"beto/juego","confirmNewAuthor":true}`)
	waitPhase(t, r, PhaseConfiguring)
	if !r.UsesGame("contador", "1.0.0") || r.UsesGame("contador", "2.0.0") {
		t.Fatal("UsesGame")
	}
	// Autor conocido: sin pregunta.
	r2 := New(Config{Installer: inst})
	b := join(t, r2, "1", "Nahuel", "admin")
	b.do(r2, `{"t":"admin.chooseGame","repo":"ana/juego"}`)
	waitPhase(t, r2, PhaseConfiguring)
}

func TestSwitchGame(t *testing.T) {
	eng := &fakeEngine{}
	r := New(Config{Installer: &fakeInstaller{}, Engine: eng})
	a := join(t, r, "1", "Nahuel", "admin")
	b := join(t, r, "2", "Ana", "player")
	choose := `{"t":"admin.chooseGame","repo":"x/y","tag":"v1.0.0"}`
	a.do(r, choose)
	waitPhase(t, r, PhaseConfiguring)
	a.do(r, `{"t":"seat.take","seat":0}`)

	// Configurando se puede cambiar sin cancelar antes; se arranca de cero.
	a.do(r, choose)
	waitPhase(t, r, PhaseConfiguring)
	if st := r.State(); len(*st.Seats) != 0 {
		t.Fatalf("asientos del juego anterior: %+v", *st.Seats)
	}
	a.do(r, `{"t":"seat.take","seat":0}`)
	b.do(r, `{"t":"seat.take","seat":1}`)
	a.do(r, `{"t":"admin.start"}`)
	a.expectErr(r, choose, "wrong_phase")

	eng.last.total = eng.last.meta - 1
	a.do(r, `{"t":"match.move","moveId":"m","move":{"add":1}}`)
	waitPhase(t, r, PhaseResults)
	a.do(r, choose)
	waitPhase(t, r, PhaseConfiguring)
	// El que entra ahora no recibe la partida vieja.
	for _, m := range join(t, r, "3", "Beto", "guest").drain() {
		if m["t"] == "match.state" {
			t.Fatalf("estado de la partida anterior: %v", m)
		}
	}
}
