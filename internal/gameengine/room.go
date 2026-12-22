package gameengine

import (
	"context"

	"github.com/calli97/Boardgames-host/internal/game"
	"github.com/calli97/Boardgames-host/internal/room"
)

// ForRoom adapta el Engine a la interfaz room.Engine.
func (e *Engine) ForRoom() room.Engine { return roomEngine{e} }

// roomEngine solo cambia los métodos que devuelven *Match: un *Match nil no
// tiene que llegar a la sala como un room.Match distinto de nil.
type roomEngine struct{ *Engine }

func (r roomEngine) NewMatch(ctx context.Context, pkg *game.Package, players []game.Player, options game.OptionValues, userIDs map[string]string) (room.Match, error) {
	m, err := r.Engine.NewMatch(ctx, pkg, players, options, userIDs)
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (r roomEngine) Resume(ctx context.Context, id int64, players []game.Player, userIDs map[string]string) (room.Match, error) {
	m, err := r.Engine.Resume(ctx, id, players, userIDs)
	if err != nil {
		return nil, err
	}
	return m, nil
}
