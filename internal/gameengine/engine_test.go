package gameengine

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/game"
)

func pkg(t *testing.T, file string) *game.Package {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	return &game.Package{Manifest: game.Manifest{ID: strings.TrimSuffix(file, ".js"), Version: "1.0.0"}, Logic: b}
}

func inline(src string) *game.Package {
	return &game.Package{Manifest: game.Manifest{ID: "inline", Version: "0.0.1"}, Logic: []byte(src)}
}

func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	g, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(g) })
	return g
}

var players3 = []game.Player{{ID: "p1", Name: "Nahuel", Seat: 0}, {ID: "p2", Name: "Ana", Seat: 1}, {ID: "p3", Name: "Beto", Seat: 2}}

func fixedSeed(b byte) func() [32]byte {
	return func() (s [32]byte) {
		for i := range s {
			s[i] = b + byte(i)
		}
		return
	}
}

type pkgs map[string]*game.Package

func (p pkgs) Package(_ context.Context, id, _ string) (*game.Package, error) {
	if x, ok := p[id]; ok {
		return x, nil
	}
	return nil, errors.New("no instalado")
}

func TestCounterMatchAndPersistence(t *testing.T) {
	ctx := context.Background()
	g := testDB(t)
	e := &Engine{DB: g, Seed: fixedSeed(1)}
	m, err := e.NewMatch(ctx, pkg(t, "counter.js"), players3[:2], game.OptionValues{"meta": 5.0}, map[string]string{"p1": "1", "p2": "2"})
	if err != nil {
		t.Fatal(err)
	}
	if st := m.Status(); st.Phase != "playing" || !st.IsActive("p1") {
		t.Fatalf("status inicial: %+v", st)
	}
	if merr, err := m.Move(ctx, "p1", false, json.RawMessage(`{"add":7}`)); err != nil || merr == nil || merr.Code != "bad_add" {
		t.Fatalf("jugada inválida: %v %v", merr, err)
	}
	if m.Seq() != 0 {
		t.Fatal("una jugada rechazada no cuenta")
	}
	for i, mv := range []string{`{"add":3}`, `{"add":1}`} {
		if merr, err := m.Move(ctx, players3[i].ID, false, json.RawMessage(mv)); err != nil || merr != nil {
			t.Fatalf("jugada %d: %v %v", i, merr, err)
		}
	}
	v, _ := m.View(ctx, "", false)
	if string(v) != `{"total":4,"rolls":[],"meta":5}` {
		t.Fatalf("vista: %s", v)
	}
	if merr, err := m.Move(ctx, "p1", false, json.RawMessage(`{"add":2}`)); err != nil || merr != nil {
		t.Fatal(merr, err)
	}
	if st := m.Status(); st.Phase != "over" || st.Ranking[0][0] != "p1" || st.Label != "Llegó a 6" {
		t.Fatalf("over: %+v", st)
	}
	if merr, _ := m.Move(ctx, "p2", false, json.RawMessage(`{"add":1}`)); merr == nil || merr.Code != "match_over" {
		t.Fatalf("después de terminar: %v", merr)
	}
	var row db.Match
	g.First(&row, m.ID())
	if row.Seq != 3 || row.Phase != db.MatchOver || row.FinishedAt == nil || !strings.Contains(row.State, `"total":6`) || row.UserIDs != `{"p1":"1","p2":"2"}` {
		t.Fatalf("fila: %+v", row)
	}
	var moves []db.MatchMove
	g.Order("seq").Find(&moves)
	if len(moves) != 3 || moves[0].PlayerID != "p1" || moves[0].Move != `{"add":3}` {
		t.Fatalf("jugadas guardadas: %+v", moves)
	}
}

var cardRE = regexp.MustCompile(`carta-\d\d`)

func TestHiddenInfoNeverLeaks(t *testing.T) {
	ctx := context.Background()
	e := &Engine{DB: testDB(t), Seed: fixedSeed(7)}
	m, err := e.NewMatch(ctx, pkg(t, "hidden.js"), players3, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		var full struct {
			Hands map[string][]string
			Table []string
		}
		_ = json.Unmarshal(m.state, &full)
		table := map[string]bool{}
		for _, c := range full.Table {
			table[c] = true
		}
		for _, viewer := range []string{"p1", "p2", "p3", ""} {
			v, err := m.View(ctx, viewer, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range cardRE.FindAllString(string(v), -1) {
				mine := false
				for _, h := range full.Hands[viewer] {
					mine = mine || h == c
				}
				if !mine && !table[c] {
					t.Fatalf("la vista de %q muestra %s, que no es suya ni está en la mesa: %s", viewer, c, v)
				}
			}
			if viewer == "" && strings.Contains(string(v), `"hand":[`) {
				t.Fatalf("el espectador ve una mano: %s", v)
			}
		}
	}
	check()
	for i := 0; m.Status().Phase == "playing" && i < 20; i++ {
		p := m.Status().ActivePlayers[0]
		var full struct{ Hands map[string][]string }
		_ = json.Unmarshal(m.state, &full)
		mv, _ := json.Marshal(map[string]string{"play": full.Hands[p][0]})
		// Jugar una carta ajena se rechaza.
		other := players3[(i+1)%3].ID
		bad, _ := json.Marshal(map[string]string{"play": full.Hands[other][0]})
		if merr, _ := m.Move(ctx, p, false, bad); merr == nil || merr.Code != "not_in_hand" {
			t.Fatalf("carta ajena: %v", merr)
		}
		if merr, err := m.Move(ctx, p, false, mv); err != nil || merr != nil {
			t.Fatal(merr, err)
		}
		check()
	}
	if m.Status().Phase != "over" {
		t.Fatal("tendría que terminar")
	}
}

func TestDeterminismAndResume(t *testing.T) {
	ctx := context.Background()
	moves := []string{`{"roll":true}`, `{"roll":true}`, `{"add":9}`, `{"roll":true}`, `{"roll":true}`}
	play := func(e *Engine, m *Match, from int) {
		for i := from; i < len(moves); i++ {
			_, _ = m.Move(ctx, m.Status().ActivePlayers[0], false, json.RawMessage(moves[i]))
		}
	}
	opts := game.OptionValues{"meta": 100.0}

	e1 := &Engine{DB: testDB(t), Seed: fixedSeed(42)}
	a, _ := e1.NewMatch(ctx, pkg(t, "counter.js"), players3[:2], opts, nil)
	play(e1, a, 0)

	e2 := &Engine{DB: testDB(t), Seed: fixedSeed(42)}
	b, _ := e2.NewMatch(ctx, pkg(t, "counter.js"), players3[:2], opts, nil)
	play(e2, b, 0)
	if string(a.state) != string(b.state) || !strings.Contains(string(a.state), `"rolls":[`) {
		t.Fatalf("misma semilla, mismas jugadas, distinto estado:\n%s\n%s", a.state, b.state)
	}

	e3 := &Engine{DB: testDB(t), Seed: fixedSeed(43)}
	c, _ := e3.NewMatch(ctx, pkg(t, "counter.js"), players3[:2], opts, nil)
	play(e3, c, 0)
	if string(a.state) == string(c.state) {
		t.Fatal("otra semilla debería dar otros dados")
	}

	// Retomar a mitad de partida (como si se reiniciara el host) da lo mismo.
	g := testDB(t)
	e4 := &Engine{DB: g, Seed: fixedSeed(42), Packages: pkgs{"counter": pkg(t, "counter.js")}}
	d, _ := e4.NewMatch(ctx, pkg(t, "counter.js"), players3[:2], opts, nil)
	for i := 0; i < 3; i++ {
		_, _ = d.Move(ctx, d.Status().ActivePlayers[0], false, json.RawMessage(moves[i]))
	}
	users := map[string]string{"p1": "1", "p2": "2"}
	res, err := e4.Resume(ctx, d.ID(), players3[:2], users)
	if err != nil {
		t.Fatal(err)
	}
	if res.Seq() != 2 || res.ctx.Options.(game.OptionValues)["meta"] != 100.0 {
		t.Fatalf("retomada: seq %d", res.Seq())
	}
	play(e4, res, 3)
	if string(res.state) != string(a.state) {
		t.Fatalf("retomada distinta:\n%s\n%s", res.state, a.state)
	}
	// Siempre con la misma cantidad de jugadores y los mismos lugares.
	if _, err := e4.Resume(ctx, d.ID(), players3, users); err == nil {
		t.Fatal("siguió con otra cantidad de jugadores")
	}
	if _, err := e4.Resume(ctx, d.ID(), []game.Player{players3[1], players3[0]}, users); err == nil {
		t.Fatal("siguió con los lugares cambiados")
	}
	// Una partida cancelada no se retoma.
	_ = res.Abort(ctx)
	if _, err := e4.Resume(ctx, d.ID(), players3[:2], users); !errors.Is(err, ErrNoSaved) {
		t.Fatalf("cancelada: %v", err)
	}
}

const baseGame = `globalThis.__boardgame__ = {
  setup: function (ctx) { return {n: 0}; },
  move: function (s, p, m, ctx) { MOVE },
  view: function (s, v, ctx) { VIEW },
  status: function (s, ctx) { return {phase: "playing", activePlayers: ["p1"]}; }
};`

func game2(move, view string) *game.Package {
	src := strings.Replace(strings.Replace(baseGame, "MOVE", move, 1), "VIEW", view, 1)
	return inline(src)
}

func TestTimeoutAndSandbox(t *testing.T) {
	ctx := context.Background()
	e := &Engine{DB: testDB(t), Timeout: 100 * time.Millisecond}
	m, err := e.NewMatch(ctx, game2(`while (true) {}`, `return s;`), players3[:1], nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = m.Move(ctx, "p1", false, json.RawMessage(`{}`))
	if !errors.Is(err, ErrTimeout) || time.Since(start) > 2*time.Second {
		t.Fatalf("bucle infinito: %v en %v", err, time.Since(start))
	}
	// El intérprete sigue sirviendo después del corte.
	if v, err := m.View(ctx, "p1", false); err != nil || string(v) != `{"n":0}` {
		t.Fatalf("después del timeout: %s %v", v, err)
	}
	// Bucle infinito al cargar el script.
	if _, err := NewRuntime([]byte(`for(;;){}`), Options{Timeout: 50 * time.Millisecond}); !errors.Is(err, ErrTimeout) {
		t.Fatalf("al cargar: %v", err)
	}

	for name, body := range map[string]string{
		"Math.random":  `return {ok: true, state: {n: Math.random()}};`,
		"Date.now":     `return {ok: true, state: {n: Date.now()}};`,
		"new Date":     `return {ok: true, state: {n: String(new Date())}};`,
		"require":      `require("fs"); return {ok: true, state: s};`,
		"setTimeout":   `setTimeout(function(){}, 1); return {ok: true, state: s};`,
		"recursion":    `function f(){ return f() + 1; } return {ok: true, state: {n: f()}};`,
		"throw":        `throw new Error("boom");`,
		"bad result":   `return 42;`,
		"ok sin state": `return {ok: true};`,
	} {
		m, err := e.NewMatch(ctx, game2(body, `return s;`), players3[:1], nil, nil)
		if err != nil {
			t.Fatal(name, err)
		}
		_, err = m.Move(ctx, "p1", false, json.RawMessage(`{}`))
		var le *LogicError
		if !errors.As(err, &le) {
			t.Errorf("%s: esperaba LogicError, got %v", name, err)
		}
	}
	// Fechas con argumentos sí (son determinísticas); console no rompe.
	m, _ = e.NewMatch(ctx, game2(`console.log("hola", {a: 1}); return {ok: true, state: {n: new Date(0).getTime()}};`, `return s;`), players3[:1], nil, nil)
	if merr, err := m.Move(ctx, "p1", false, json.RawMessage(`{}`)); err != nil || merr != nil {
		t.Fatalf("console y new Date(0): %v %v", merr, err)
	}
	// La lógica no puede tocar ctx.players.
	m, _ = e.NewMatch(ctx, game2(`"use strict"; ctx.players[0].id = "hack"; return {ok: true, state: s};`, `return s;`), players3[:1], nil, nil)
	if _, err := m.Move(ctx, "p1", false, json.RawMessage(`{}`)); err == nil {
		t.Fatal("ctx.players tendría que estar congelado")
	}
	// random solo en setup/move.
	m, _ = e.NewMatch(ctx, game2(`return {ok: true, state: s};`, `return {r: ctx.random ? 1 : 0};`), players3[:1], nil, nil)
	if v, _ := m.View(ctx, "p1", false); string(v) != `{"r":0}` {
		t.Fatalf("view con random: %s", v)
	}
}

func TestStateSizeAndBadLogic(t *testing.T) {
	ctx := context.Background()
	e := &Engine{DB: testDB(t), MaxState: 1000}
	big := inline(strings.Replace(baseGame, "return {n: 0};", `return {n: new Array(2000).join("x")};`, 1))
	if _, err := e.NewMatch(ctx, big, players3[:1], nil, nil); err == nil || !strings.Contains(err.Error(), "máximo") {
		t.Fatalf("estado gigante: %v", err)
	}
	if _, err := e.NewMatch(ctx, inline(`var x = 1;`), players3[:1], nil, nil); err == nil || !strings.Contains(err.Error(), "defineGame") {
		t.Fatalf("sin juego: %v", err)
	}
	if _, err := e.NewMatch(ctx, inline(`globalThis.__boardgame__ = {setup: function(){}};`), players3[:1], nil, nil); err == nil {
		t.Fatal("juego incompleto")
	}
	if _, err := e.NewMatch(ctx, inline(`syntax error here (`), players3[:1], nil, nil); err == nil {
		t.Fatal("sintaxis")
	}
	badStatus := inline(strings.Replace(baseGame, `{phase: "playing", activePlayers: ["p1"]}`, `{phase: "jugando"}`, 1))
	if _, err := e.NewMatch(ctx, badStatus, players3[:1], nil, nil); err == nil {
		t.Fatal("status inválido")
	}
}
