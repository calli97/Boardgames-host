package gameengine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	mrand "math/rand/v2"
	"time"

	"gorm.io/gorm"

	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/game"
)

// PackageSource consigue un juego instalado (para cargar partidas guardadas).
type PackageSource interface {
	Package(ctx context.Context, gameID, version string) (*game.Package, error)
}

// Engine crea y retoma partidas. Implementa room.Engine.
type Engine struct {
	DB       *gorm.DB
	Logger   *slog.Logger
	Packages PackageSource // nil = no se pueden cargar partidas
	Timeout  time.Duration
	MaxState int
	// Seed genera la semilla de cada partida; nil = crypto/rand.
	Seed func() [32]byte
	Now  func() time.Time
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now().UTC()
	}
	return time.Now().UTC()
}

func (e *Engine) logger() *slog.Logger {
	if e.Logger != nil {
		return e.Logger
	}
	return slog.Default()
}

func (e *Engine) runtime(pkg *game.Package) (*Runtime, error) {
	return NewRuntime(pkg.Logic, Options{Timeout: e.Timeout, MaxState: e.MaxState,
		Logger: e.logger().With("game", pkg.Manifest.ID)})
}

// Match es una partida en curso. Implementa room.Match.
type Match struct {
	e       *Engine
	rt      *Runtime
	row     db.Match
	ctx     ViewCtx
	rng     *mrand.ChaCha8
	state   json.RawMessage
	status  game.Status
	players []game.Player
}

// NewMatch corre setup y guarda la partida.
func (e *Engine) NewMatch(ctx context.Context, pkg *game.Package, players []game.Player, options game.OptionValues, userIDs map[string]string) (*Match, error) {
	rt, err := e.runtime(pkg)
	if err != nil {
		return nil, err
	}
	var seed [32]byte
	if e.Seed != nil {
		seed = e.Seed()
	} else if _, err := rand.Read(seed[:]); err != nil {
		return nil, err
	}
	if options == nil {
		options = game.OptionValues{}
	}
	m := &Match{e: e, rt: rt, ctx: ViewCtx{Players: players, Options: options}, rng: mrand.NewChaCha8(seed), players: players}
	state, err := rt.Call("setup", m.ctx, mrand.New(m.rng))
	if err != nil {
		return nil, err
	}
	m.state = state
	if err := m.refreshStatus(); err != nil {
		return nil, err
	}
	pj, _ := json.Marshal(players)
	uj, _ := json.Marshal(userIDs)
	oj, _ := json.Marshal(options)
	sj, _ := json.Marshal(m.status)
	rs, err := m.rng.MarshalBinary()
	if err != nil {
		return nil, err
	}
	now := e.now()
	m.row = db.Match{
		GameID: pkg.Key(), GameVersion: pkg.Manifest.Version, Seed: hex.EncodeToString(seed[:]),
		RNGState: rs, Players: string(pj), UserIDs: string(uj), Options: string(oj),
		State: string(state), Status: string(sj), Phase: phaseOf(m.status), CreatedAt: now, UpdatedAt: now,
	}
	if m.row.Phase == db.MatchOver {
		m.row.FinishedAt = &now
	}
	if err := e.DB.WithContext(ctx).Create(&m.row).Error; err != nil {
		return nil, fmt.Errorf("guardar la partida: %w", err)
	}
	return m, nil
}

func phaseOf(s game.Status) string {
	if s.Phase == "over" {
		return db.MatchOver
	}
	return db.MatchPlaying
}

func (m *Match) refreshStatus() error {
	raw, err := m.rt.Call("status", m.ctx, nil, m.state)
	if err != nil {
		return err
	}
	st, err := parseStatus(raw)
	if err != nil {
		return err
	}
	m.status = st
	return nil
}

func parseStatus(raw json.RawMessage) (game.Status, error) {
	var st game.Status
	if err := json.Unmarshal(raw, &st); err != nil {
		return st, &LogicError{Func: "status", Msg: "status inválido: " + err.Error()}
	}
	switch st.Phase {
	case "playing":
	case "over":
	default:
		return st, &LogicError{Func: "status", Msg: fmt.Sprintf("phase tiene que ser \"playing\" u \"over\", no %q", st.Phase)}
	}
	return st, nil
}

// ID es el id de la partida en la base.
func (m *Match) ID() int64 { return m.row.ID }

// Players devuelve los jugadores.
func (m *Match) Players() []game.Player { return m.players }

// Status devuelve el último estado conocido.
func (m *Match) Status() game.Status { return m.status }

// Seq es la cantidad de jugadas aceptadas.
func (m *Match) Seq() int { return m.row.Seq }

type moveResult struct {
	OK    bool            `json:"ok"`
	State json.RawMessage `json:"state"`
	Error *game.MoveError `json:"error"`
}

// Move valida y aplica la jugada. Si se rechaza o falla, el generador
// vuelve a como estaba: solo las jugadas aceptadas consumen aleatoriedad,
// así la partida se puede repetir con la semilla y la lista de jugadas.
//
// admin dice si quien mueve es el admin; player es "" si además no juega.
func (m *Match) Move(ctx context.Context, player string, admin bool, mv json.RawMessage) (*game.MoveError, error) {
	if m.status.Phase != "playing" {
		return &game.MoveError{Code: "match_over", Message: "la partida terminó"}, nil
	}
	if !json.Valid(mv) {
		return &game.MoveError{Code: "bad_move", Message: "jugada inválida"}, nil
	}
	vc := m.ctx
	vc.Admin = admin
	return m.apply(ctx, "move", vc, player, mv, m.state, orNull(player), mv)
}

// removeMove es lo que queda en match_moves cuando el admin saca a alguien.
var removeMove = json.RawMessage(`{"type":"host.remove"}`)

// CanRemove dice si el juego permite sacar a un jugador.
func (m *Match) CanRemove() bool { return m.rt.Has("remove") }

// Remove saca a un jugador de la partida: el juego sigue sin él.
func (m *Match) Remove(ctx context.Context, player string) (*game.MoveError, error) {
	if m.status.Phase != "playing" {
		return &game.MoveError{Code: "match_over", Message: "la partida terminó"}, nil
	}
	if !m.CanRemove() {
		return &game.MoveError{Code: "unsupported", Message: "este juego no permite sacar a un jugador"}, nil
	}
	players := append([]game.Player(nil), m.players...)
	found := false
	for i := range players {
		if players[i].ID == player && !players[i].Left {
			players[i].Left, found = true, true
		}
	}
	if !found {
		return &game.MoveError{Code: "bad_player", Message: "ese jugador no está en la partida"}, nil
	}
	oldPlayers, oldCtx := m.players, m.ctx
	m.players, m.ctx.Players = players, players
	vc := m.ctx
	vc.Admin = true
	merr, err := m.apply(ctx, "remove", vc, player, removeMove, m.state, player)
	if merr != nil || err != nil {
		m.players, m.ctx = oldPlayers, oldCtx
	}
	return merr, err
}

// orNull pasa "" (no juega) como null a la lógica.
func orNull(player string) any {
	if player == "" {
		return nil
	}
	return player
}

// apply llama a fn (move o remove) y guarda el estado que devuelve.
func (m *Match) apply(ctx context.Context, fn string, vc ViewCtx, player string, record json.RawMessage, args ...any) (*game.MoveError, error) {
	snapshot, err := m.rng.MarshalBinary()
	if err != nil {
		return nil, err
	}
	restore := func() { _ = m.rng.UnmarshalBinary(snapshot) }

	raw, err := m.rt.Call(fn, vc, mrand.New(m.rng), args...)
	if err != nil {
		restore()
		return nil, err
	}
	var res moveResult
	if err := json.Unmarshal(raw, &res); err != nil {
		restore()
		return nil, &LogicError{Func: fn, Msg: "tiene que devolver {ok, state} o {ok:false, error}"}
	}
	if !res.OK {
		restore()
		if res.Error == nil || res.Error.Code == "" {
			res.Error = &game.MoveError{Code: "invalid", Message: "jugada no válida"}
		}
		return res.Error, nil
	}
	if len(res.State) == 0 || string(res.State) == "null" {
		restore()
		return nil, &LogicError{Func: fn, Msg: "ok sin state"}
	}
	prevState, prevStatus := m.state, m.status
	m.state = res.State
	if err := m.refreshStatus(); err != nil {
		m.state, m.status = prevState, prevStatus
		restore()
		return nil, err
	}
	if err := m.save(ctx, player, record); err != nil {
		m.state, m.status = prevState, prevStatus
		restore()
		return nil, err
	}
	return nil, nil
}

func (m *Match) save(ctx context.Context, player string, mv json.RawMessage) error {
	rs, err := m.rng.MarshalBinary()
	if err != nil {
		return err
	}
	sj, _ := json.Marshal(m.status)
	pj, _ := json.Marshal(m.players)
	now := m.e.now()
	upd := map[string]any{
		"state": string(m.state), "status": string(sj), "players": string(pj), "rng_state": rs,
		"seq": m.row.Seq + 1, "phase": phaseOf(m.status), "updated_at": now,
	}
	if m.status.Phase == "over" {
		upd["finished_at"] = now
	}
	err = m.e.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&db.MatchMove{MatchID: m.row.ID, Seq: m.row.Seq + 1, PlayerID: player, Move: string(mv), CreatedAt: now}).Error; err != nil {
			return err
		}
		res := tx.Model(&db.Match{}).Where("id = ? AND seq = ?", m.row.ID, m.row.Seq).Updates(upd)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errors.New("la partida cambió en la base mientras se jugaba")
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("guardar la jugada: %w", err)
	}
	m.row.Seq++
	m.row.State, m.row.Status, m.row.Players, m.row.RNGState, m.row.Phase = string(m.state), string(sj), string(pj), rs, phaseOf(m.status)
	return nil
}

// View devuelve lo que ve viewer ("" = espectador: view(state, null)).
func (m *Match) View(_ context.Context, viewer string, admin bool) (json.RawMessage, error) {
	vc := m.ctx
	vc.Admin = admin
	return m.rt.Call("view", vc, nil, m.state, orNull(viewer))
}

// Park deja la partida guardada y fuera de la sala. El estado ya está en la
// base: se guarda en cada jugada.
func (m *Match) Park(ctx context.Context) error { return m.e.Park(ctx, m.row.ID) }

// Abort marca la partida como cancelada.
func (m *Match) Abort(ctx context.Context) error {
	if m.row.Phase != db.MatchPlaying {
		return nil
	}
	now := m.e.now()
	err := m.e.DB.WithContext(ctx).Model(&db.Match{}).Where("id = ?", m.row.ID).
		Updates(map[string]any{"phase": db.MatchAborted, "updated_at": now, "finished_at": now}).Error
	if err == nil {
		m.row.Phase = db.MatchAborted
	}
	return err
}
