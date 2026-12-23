package room

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/calli97/Boardgames-host/internal/game"
)

// Partidas guardadas. El admin carga una mientras configura el juego: la sala
// queda en "configuring" con los lugares de esa partida. Quien tenía un lugar
// (mismo usuario o mismo nombre) cae solo en el suyo; el admin puede cambiar a
// cualquiera. Sigue solo con todos los lugares ocupados y conectados.

// SavedMatch es una partida sin terminar (ws.ts: SavedMatch).
type SavedMatch struct {
	ID      int64  `json:"id"`
	Game    string `json:"game"` // "owner/repo"
	Version string `json:"version"`
	// Players son los lugares, con el nombre de quien los jugaba.
	Players   []game.Player `json:"players"`
	Seq       int           `json:"seq"`
	Label     string        `json:"label,omitempty"`
	CreatedAt time.Time     `json:"createdAt"`
	UpdatedAt time.Time     `json:"updatedAt"` // última jugada
}

// LoadedMatch es una SavedMatch con lo que hace falta para prepararla.
type LoadedMatch struct {
	SavedMatch
	Package *game.Package
	Options game.OptionValues
	UserIDs map[string]string // playerID → userID
}

// ErrSavedInUse: la partida está en la sala.
var ErrSavedInUse = errors.New("esa partida está abierta en la sala")

// ErrBusy se usa cuando hay una partida y se pide algo incompatible.
var ErrBusy = errors.New("la sala está ocupada")

// Prepare deja cargada una partida guardada (al arrancar el host).
func (r *Room) Prepare(l *LoadedMatch) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.phase != PhaseLobby {
		return ErrBusy
	}
	r.setSaved(l)
	return nil
}

func (r *Room) setSaved(l *LoadedMatch) {
	r.pkg, r.options, r.saved = l.Package, l.Options, l
	r.match, r.players = nil, nil
	r.seats, r.fixed = map[int]Seat{}, map[int]bool{}
	// Los que el admin sacó siguen con su nombre, sin nadie en su lugar.
	for _, p := range l.Players {
		if p.Left {
			r.seats[p.Seat] = Seat{Player: p}
		}
	}
	r.phase = PhaseConfiguring
	// Primero por usuario y después por nombre: si alguien se cambió el nombre,
	// otro que ahora se llame así no le saca el lugar.
	for _, id := range r.order {
		r.autoSeatByUser(id)
	}
	for _, id := range r.order {
		r.autoSeatByName(id)
	}
	r.broadcastRoom()
}

func (r *Room) loadMatch(ctx context.Context, c *Client, id int64) {
	if r.phase == PhaseInstalling || r.phase == PhasePlaying {
		r.sendErr(c, "wrong_phase", "primero terminá o guardá la partida actual")
		return
	}
	if r.cfg.Engine == nil {
		r.sendErr(c, "no_engine", "este host todavía no puede correr partidas")
		return
	}
	l, err := r.cfg.Engine.LoadSaved(ctx, id)
	if err != nil {
		r.sendErr(c, "load_failed", "no se pudo cargar la partida: "+err.Error())
		return
	}
	r.resetGame(ctx)
	r.setSaved(l)
}

// autoSeat pone a quien entra en el lugar que tenía, si está libre y el admin
// no lo tocó.
func (r *Room) autoSeat(userID string) {
	if !r.autoSeatByUser(userID) {
		r.autoSeatByName(userID)
	}
}

func (r *Room) autoSeatByUser(userID string) bool {
	return r.autoSeatIf(userID, func(p game.Player) bool { return r.saved.UserIDs[p.ID] == userID })
}

func (r *Room) autoSeatByName(userID string) bool {
	name := strings.TrimSpace(r.members[userID].Name)
	return r.autoSeatIf(userID, func(p game.Player) bool { return strings.EqualFold(strings.TrimSpace(p.Name), name) })
}

func (r *Room) autoSeatIf(userID string, match func(game.Player) bool) bool {
	if r.saved == nil || r.phase != PhaseConfiguring || r.seatOf(userID) >= 0 {
		return false
	}
	for _, p := range r.saved.Players {
		if _, taken := r.seats[p.Seat]; taken || r.fixed[p.Seat] || !match(p) {
			continue
		}
		r.seatSaved(p, userID)
		return true
	}
	return false
}

// seatSaved sienta a userID en el lugar p, con su nombre de ahora.
func (r *Room) seatSaved(p game.Player, userID string) {
	p.Name = r.members[userID].Name
	r.seats[p.Seat] = Seat{Player: p, UserID: userID}
}

func (r *Room) savedPlayer(seat int) (game.Player, bool) {
	for _, p := range r.saved.Players {
		if p.Seat == seat {
			return p, true
		}
	}
	return game.Player{}, false
}

// assignSeat: el admin pone a userID en un lugar de la partida guardada (""
// lo deja libre). Si los dos ya tenían lugar, se intercambian.
func (r *Room) assignSeat(c *Client, seat *int, userID string) {
	if r.phase != PhaseConfiguring || r.saved == nil {
		r.sendErr(c, "wrong_phase", "los lugares se asignan con una partida guardada cargada")
		return
	}
	if seat == nil {
		r.sendErr(c, "bad_seat", "falta el lugar")
		return
	}
	p, ok := r.savedPlayer(*seat)
	if !ok {
		r.sendErr(c, "bad_seat", "ese lugar no existe en la partida guardada")
		return
	}
	if p.Left {
		r.sendErr(c, "bad_seat", p.Name+" salió de la partida: ese lugar no se vuelve a ocupar")
		return
	}
	if userID != "" && r.members[userID] == nil {
		r.sendErr(c, "bad_member", "esa persona ya no está en la sala")
		return
	}
	prev, occupied := r.seats[*seat]
	if occupied && prev.UserID == userID {
		return
	}
	delete(r.seats, *seat)
	r.fixed[*seat] = true
	if userID != "" {
		if from := r.seatOf(userID); from >= 0 {
			delete(r.seats, from)
			r.fixed[from] = true
			if occupied {
				if q, ok := r.savedPlayer(from); ok {
					r.seatSaved(q, prev.UserID)
				}
			}
		}
		r.seatSaved(p, userID)
	}
	r.dropAway()
	r.broadcastRoom()
}

// resume sigue la partida guardada. Regla fija para todos los juegos: tienen
// que estar todos los lugares ocupados, y todos conectados (menos los que el
// admin sacó).
func (r *Room) resume(ctx context.Context, c *Client) {
	n, left := len(r.saved.Players), 0
	for _, p := range r.saved.Players {
		if p.Left {
			left++
		}
	}
	if len(r.seats) != n {
		r.sendErr(c, "bad_players", fmt.Sprintf("esta partida se sigue con %d jugadores y hay %d", n-left, len(r.seats)-left))
		return
	}
	var away []string
	for _, s := range r.sortedSeats() {
		if m := r.members[s.UserID]; !s.Left && (m == nil || !m.Online) {
			away = append(away, s.Name)
		}
	}
	if len(away) > 0 {
		r.sendErr(c, "bad_players", "para seguir tienen que estar todos conectados; falta: "+strings.Join(away, ", "))
		return
	}
	players := make([]game.Player, 0, n)
	byUser, userIDs := map[string]string{}, map[string]string{}
	for _, p := range r.saved.Players {
		s := r.seats[p.Seat]
		players = append(players, s.Player)
		if !s.Left {
			byUser[s.UserID], userIDs[p.ID] = p.ID, s.UserID
		}
	}
	match, err := r.cfg.Engine.Resume(ctx, r.saved.ID, players, userIDs)
	if err != nil {
		r.cfg.Logger.Error("no se pudo seguir la partida guardada", "id", r.saved.ID, "err", err)
		r.sendErr(c, "start_failed", "no se pudo seguir la partida: "+err.Error())
		return
	}
	r.saved, r.fixed = nil, nil
	r.players, r.match, r.phase = byUser, match, PhasePlaying
	r.afterMatchChange(ctx)
}

// saveAndLeave deja la partida guardada y vuelve al lobby.
func (r *Room) saveAndLeave(ctx context.Context, c *Client) {
	if r.phase != PhasePlaying || r.match == nil {
		r.sendErr(c, "no_match", "no hay una partida en curso")
		return
	}
	if err := r.match.Park(ctx); err != nil {
		r.cfg.Logger.Error("guardar la partida", "err", err)
		r.sendErr(c, "save_failed", "no se pudo guardar la partida: "+err.Error())
		return
	}
	r.resetGame(ctx)
	r.match, r.players = nil, nil
	r.phase = PhaseLobby
	r.broadcastRoom()
}

// SavedMatches lista las partidas guardadas de un juego ("" = todos), sin la
// que se está jugando.
func (r *Room) SavedMatches(ctx context.Context, gameKey string) ([]SavedMatch, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.Engine == nil {
		return []SavedMatch{}, nil
	}
	all, err := r.cfg.Engine.ListSaved(ctx, gameKey)
	if err != nil {
		return nil, err
	}
	out := make([]SavedMatch, 0, len(all))
	for _, s := range all {
		if r.match == nil || r.match.ID() != s.ID {
			out = append(out, s)
		}
	}
	return out, nil
}

// DeleteSaved borra una partida guardada, salvo que esté en la sala. Va con el
// lock tomado para que nadie la cargue mientras se borra.
func (r *Room) DeleteSaved(ctx context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if (r.saved != nil && r.saved.ID == id) || (r.match != nil && r.match.ID() == id) {
		return ErrSavedInUse
	}
	if r.cfg.Engine == nil {
		return errors.New("este host no tiene partidas")
	}
	return r.cfg.Engine.DeleteSaved(ctx, id)
}
