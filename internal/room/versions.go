package room

import (
	"context"
	"errors"
	"slices"
)

// Borrar una versión de un juego (a mano o al actualizarlo) se lleva sus
// partidas sin terminar: solo se pueden seguir con esa versión.

// ErrUnconfirmed: hay partidas que el admin no aceptó perder.
var ErrUnconfirmed = errors.New("esa versión tiene partidas sin terminar que se perderían; revisalas y confirmá de nuevo")

// Unfinished lista todas las partidas sin terminar, también la que se está
// jugando (live es su id; 0 si no hay).
func (r *Room) Unfinished(ctx context.Context) (all []SavedMatch, live int64, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.Engine == nil {
		return nil, 0, nil
	}
	if r.phase == PhasePlaying && r.match != nil {
		live = r.match.ID()
	}
	all, err = r.cfg.Engine.ListSaved(ctx, "")
	return all, live, err
}

// DropVersion borra las partidas sin terminar de esa versión y después llama a
// remove, que la desinstala. Si hay alguna partida fuera de confirmed no toca
// nada y devuelve ErrUnconfirmed. Si la sala estaba usando la versión, vuelve
// al lobby. Va todo con el lock tomado para que nadie la elija mientras tanto.
func (r *Room) DropVersion(ctx context.Context, key, version string, confirmed []int64, remove func() error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var ids []int64
	if r.cfg.Engine != nil {
		ms, err := r.cfg.Engine.ListSaved(ctx, key)
		if err != nil {
			return err
		}
		for _, m := range ms {
			if m.Version != version {
				continue
			}
			if !slices.Contains(confirmed, m.ID) {
				return ErrUnconfirmed
			}
			ids = append(ids, m.ID)
		}
	}
	if r.usesGame(key, version) {
		name := r.pkg.Manifest.Name
		r.resetGame(ctx)
		r.match, r.players = nil, nil
		r.phase = PhaseLobby
		r.broadcast(errorMsg{T: "error", Code: "game_removed", Message: "el admin actualizó o borró " + name + " v" + version + ": la sala vuelve al inicio"})
		r.broadcastRoom()
	}
	for _, id := range ids {
		if err := r.cfg.Engine.DeleteSaved(ctx, id); err != nil {
			return err
		}
	}
	return remove()
}
