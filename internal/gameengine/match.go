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

// PackageSource consigue un juego instalado (para retomar partidas).
type PackageSource interface {
	Package(ctx context.Context, gameID, version string) (*game.Package, error)
}

// Engine crea y retoma partidas. Implementa room.Engine.
type Engine struct {
	DB       *gorm.DB
	Logger   *slog.Logger
	Packages PackageSource // nil = no se pueden retomar partidas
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
		GameID: pkg.Manifest.ID, GameVersion: pkg.Manifest.Version, Seed: hex.EncodeToString(seed[:]),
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
func (m *Match) Move(ctx context.Context, player string, mv json.RawMessage) (*game.MoveError, error) {
	if m.status.Phase != "playing" {
		return &game.MoveError{Code: "match_over", Message: "la partida terminó"}, nil
	}
	if !json.Valid(mv) {
		return &game.MoveError{Code: "bad_move", Message: "jugada inválida"}, nil
	}
	snapshot, err := m.rng.MarshalBinary()
	if err != nil {
		return nil, err
	}
	restore := func() { _ = m.rng.UnmarshalBinary(snapshot) }

	raw, err := m.rt.Call("move", m.ctx, mrand.New(m.rng), m.state, player, mv)
	if err != nil {
		restore()
		return nil, err
	}
	var res moveResult
	if err := json.Unmarshal(raw, &res); err != nil {
		restore()
		return nil, &LogicError{Func: "move", Msg: "tiene que devolver {ok, state} o {ok:false, error}"}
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
		return nil, &LogicError{Func: "move", Msg: "ok sin state"}
	}
	prevState, prevStatus := m.state, m.status
	m.state = res.State
	if err := m.refreshStatus(); err != nil {
		m.state, m.status = prevState, prevStatus
		restore()
		return nil, err
	}
	if err := m.save(ctx, player, mv); err != nil {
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
	now := m.e.now()
	upd := map[string]any{
		"state": string(m.state), "status": string(sj), "rng_state": rs,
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
	m.row.State, m.row.Status, m.row.RNGState, m.row.Phase = string(m.state), string(sj), rs, phaseOf(m.status)
	return nil
}

// View devuelve lo que ve viewer ("" = espectador: view(state, null)).
func (m *Match) View(_ context.Context, viewer string) (json.RawMessage, error) {
	var v any
	if viewer != "" {
		v = viewer
	}
	return m.rt.Call("view", m.ctx, nil, m.state, v)
}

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

// Resumed es una partida retomada desde la base.
type Resumed struct {
	Match   *Match
	Package *game.Package
	Options game.OptionValues
	UserIDs map[string]string // playerID → userID
}

// ErrNoActive: no hay partida para retomar.
var ErrNoActive = errors.New("no hay partida en curso")

// ResumeActive carga la última partida en curso (al reiniciar el host).
func (e *Engine) ResumeActive(ctx context.Context) (*Resumed, error) {
	var row db.Match
	err := e.DB.WithContext(ctx).Where("phase = ?", db.MatchPlaying).Order("id DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNoActive
	}
	if err != nil {
		return nil, err
	}
	if e.Packages == nil {
		return nil, errors.New("no hay de dónde cargar el juego para retomar la partida")
	}
	pkg, err := e.Packages.Package(ctx, row.GameID, row.GameVersion)
	if err != nil {
		return nil, fmt.Errorf("juego %s %s: %w", row.GameID, row.GameVersion, err)
	}
	rt, err := e.runtime(pkg)
	if err != nil {
		return nil, err
	}
	var players []game.Player
	var options game.OptionValues
	var users map[string]string
	var status game.Status
	if err := errors.Join(json.Unmarshal([]byte(row.Players), &players), json.Unmarshal([]byte(row.Options), &options),
		json.Unmarshal([]byte(row.UserIDs), &users), json.Unmarshal([]byte(row.Status), &status)); err != nil {
		return nil, fmt.Errorf("partida %d dañada: %w", row.ID, err)
	}
	rng := &mrand.ChaCha8{}
	if err := rng.UnmarshalBinary(row.RNGState); err != nil {
		return nil, fmt.Errorf("partida %d: generador: %w", row.ID, err)
	}
	m := &Match{e: e, rt: rt, row: row, ctx: ViewCtx{Players: players, Options: options}, rng: rng,
		state: json.RawMessage(row.State), status: status, players: players}
	return &Resumed{Match: m, Package: pkg, Options: options, UserIDs: users}, nil
}
