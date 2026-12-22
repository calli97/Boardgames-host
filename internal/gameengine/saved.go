package gameengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	mrand "math/rand/v2"

	"gorm.io/gorm"

	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/game"
	"github.com/calli97/Boardgames-host/internal/room"
)

// Partidas guardadas: toda partida sin terminar (phase "playing") se puede
// cargar, con la versión del juego con la que se jugaba.

var (
	// ErrNoActive: no había ninguna partida en la sala.
	ErrNoActive = errors.New("no hay partida en curso")
	// ErrNoSaved: el id no existe, o esa partida ya terminó.
	ErrNoSaved = errors.New("esa partida guardada ya no existe")
)

func savedInfo(row *db.Match) (room.SavedMatch, error) {
	s := room.SavedMatch{ID: row.ID, Game: row.GameID, Version: row.GameVersion, Seq: row.Seq,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
	var st game.Status
	if err := errors.Join(json.Unmarshal([]byte(row.Players), &s.Players), json.Unmarshal([]byte(row.Status), &st)); err != nil {
		return s, fmt.Errorf("partida %d dañada: %w", row.ID, err)
	}
	s.Label = st.Label
	return s, nil
}

// ListSaved devuelve las partidas sin terminar de un juego ("" = de todos),
// la última que se jugó primero.
func (e *Engine) ListSaved(ctx context.Context, gameKey string) ([]room.SavedMatch, error) {
	q := e.DB.WithContext(ctx).Select("id", "game_id", "game_version", "players", "status", "seq", "created_at", "updated_at").
		Where("phase = ?", db.MatchPlaying)
	if gameKey != "" {
		q = q.Where("game_id = ?", gameKey)
	}
	var rows []db.Match
	if err := q.Order("updated_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]room.SavedMatch, 0, len(rows))
	for i := range rows {
		s, err := savedInfo(&rows[i])
		if err != nil {
			e.logger().Warn("partida guardada ilegible", "err", err)
			continue
		}
		out = append(out, s)
	}
	return out, nil
}

func (e *Engine) savedRow(ctx context.Context, id int64) (*db.Match, *game.Package, error) {
	var row db.Match
	err := e.DB.WithContext(ctx).Where("id = ? AND phase = ?", id, db.MatchPlaying).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrNoSaved
	}
	if err != nil {
		return nil, nil, err
	}
	if e.Packages == nil {
		return nil, nil, errors.New("no hay de dónde cargar el juego de esa partida")
	}
	pkg, err := e.Packages.Package(ctx, row.GameID, row.GameVersion)
	if err != nil {
		return nil, nil, fmt.Errorf("para seguir esa partida hace falta %s versión %s, que no está instalada: %w", row.GameID, row.GameVersion, err)
	}
	return &row, pkg, nil
}

// LoadSaved trae lo que la sala necesita para preparar la partida.
func (e *Engine) LoadSaved(ctx context.Context, id int64) (*room.LoadedMatch, error) {
	row, pkg, err := e.savedRow(ctx, id)
	if err != nil {
		return nil, err
	}
	s, err := savedInfo(row)
	if err != nil {
		return nil, err
	}
	l := &room.LoadedMatch{SavedMatch: s, Package: pkg}
	if err := errors.Join(json.Unmarshal([]byte(row.Options), &l.Options), json.Unmarshal([]byte(row.UserIDs), &l.UserIDs)); err != nil {
		return nil, fmt.Errorf("partida %d dañada: %w", id, err)
	}
	return l, nil
}

// Resume sigue una partida guardada donde había quedado. players son los
// mismos lugares (ids, asientos y colores), quizás con otra gente: acá se
// guarda quién quedó en cada uno.
func (e *Engine) Resume(ctx context.Context, id int64, players []game.Player, userIDs map[string]string) (*Match, error) {
	row, pkg, err := e.savedRow(ctx, id)
	if err != nil {
		return nil, err
	}
	var old []game.Player
	var options game.OptionValues
	if err := errors.Join(json.Unmarshal([]byte(row.Players), &old), json.Unmarshal([]byte(row.Options), &options)); err != nil {
		return nil, fmt.Errorf("partida %d dañada: %w", id, err)
	}
	if len(players) != len(old) {
		return nil, fmt.Errorf("la partida se guardó con %d jugadores, no con %d", len(old), len(players))
	}
	for i, p := range players {
		if p.ID != old[i].ID || p.Seat != old[i].Seat || p.Color != old[i].Color {
			return nil, fmt.Errorf("el lugar %d no es el de la partida guardada", i+1)
		}
	}
	rng := &mrand.ChaCha8{}
	if err := rng.UnmarshalBinary(row.RNGState); err != nil {
		return nil, fmt.Errorf("partida %d: generador: %w", id, err)
	}
	rt, err := e.runtime(pkg)
	if err != nil {
		return nil, err
	}
	m := &Match{e: e, rt: rt, row: *row, ctx: ViewCtx{Players: players, Options: options}, rng: rng,
		state: json.RawMessage(row.State), players: players}
	// El status se recalcula: su texto puede nombrar a los jugadores.
	if err := m.refreshStatus(); err != nil {
		return nil, err
	}
	pj, _ := json.Marshal(players)
	uj, _ := json.Marshal(userIDs)
	sj, _ := json.Marshal(m.status)
	// updated_at no cambia: es la fecha en que se jugó por última vez.
	res := e.DB.WithContext(ctx).Model(&db.Match{}).Where("id = ? AND phase = ? AND seq = ?", id, db.MatchPlaying, row.Seq).
		UpdateColumns(map[string]any{"players": string(pj), "user_ids": string(uj), "status": string(sj), "parked": false})
	if res.Error != nil {
		return nil, fmt.Errorf("guardar los lugares: %w", res.Error)
	}
	if res.RowsAffected != 1 {
		return nil, ErrNoSaved
	}
	m.row.Players, m.row.UserIDs, m.row.Status, m.row.Parked = string(pj), string(uj), string(sj), false
	return m, nil
}

// Park saca la partida de la sala y la deja guardada: al arrancar el host no
// se prepara sola.
func (e *Engine) Park(ctx context.Context, id int64) error {
	return e.DB.WithContext(ctx).Model(&db.Match{}).Where("id = ?", id).UpdateColumn("parked", true).Error
}

// DeleteSaved borra una partida guardada y sus jugadas.
func (e *Engine) DeleteSaved(ctx context.Context, id int64) error {
	res := e.DB.WithContext(ctx).Where("id = ? AND phase = ?", id, db.MatchPlaying).Delete(&db.Match{})
	if res.Error == nil && res.RowsAffected == 0 {
		return ErrNoSaved
	}
	return res.Error
}

// RestoreInto prepara en la sala la partida que estaba en curso cuando se
// apagó el host. Sigue cuando están todos y el admin la continúa.
func (e *Engine) RestoreInto(ctx context.Context, rm *room.Room) error {
	var row db.Match
	err := e.DB.WithContext(ctx).Select("id").Where("phase = ? AND parked = ?", db.MatchPlaying, false).
		Order("updated_at DESC, id DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNoActive
	}
	if err != nil {
		return err
	}
	l, err := e.LoadSaved(ctx, row.ID)
	if err != nil {
		return err
	}
	return rm.Prepare(l)
}
