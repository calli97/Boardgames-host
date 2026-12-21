package gameengine

import (
	"context"

	"github.com/calli97/Boardgames-host/internal/game"
	"github.com/calli97/Boardgames-host/internal/room"
)

// ForRoom adapta el Engine a la interfaz room.Engine.
func (e *Engine) ForRoom() room.Engine { return roomEngine{e} }

type roomEngine struct{ e *Engine }

func (r roomEngine) NewMatch(ctx context.Context, pkg *game.Package, players []game.Player, options game.OptionValues, userIDs map[string]string) (room.Match, error) {
	m, err := r.e.NewMatch(ctx, pkg, players, options, userIDs)
	if err != nil {
		return nil, err
	}
	return m, nil
}

// RestoreInto retoma la última partida en curso y la pone en la sala.
func (e *Engine) RestoreInto(ctx context.Context, rm *room.Room) error {
	res, err := e.ResumeActive(ctx)
	if err != nil {
		return err
	}
	return rm.Restore(res.Package, res.Match.Players(), res.UserIDs, res.Options, res.Match)
}
