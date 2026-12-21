package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"strings"

	"github.com/calli97/Boardgames-host/internal/game"
	"github.com/calli97/Boardgames-host/internal/gameengine"
	"github.com/calli97/Boardgames-host/internal/installer"
	"github.com/calli97/Boardgames-host/internal/version"
)

// cmdValidate revisa un juego (carpeta dist/ o el zip del release) como lo
// haría el host al instalarlo, y además carga logic.js en goja y corre
// setup, view y status para cada cantidad de jugadores.
func cmdValidate(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("validate", stderr)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("uso: bgh validate <carpeta o .zip>")
	}
	path := fs.Arg(0)
	dir := path
	if strings.HasSuffix(strings.ToLower(path), ".zip") {
		tmp, err := os.MkdirTemp("", "bgh-validate-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if err := installer.ExtractZip(path, tmp); err != nil {
			return err
		}
		dir = tmp
	}
	pkg, err := installer.LoadDir(dir, version.HostAPI)
	if err != nil {
		return err
	}
	m := pkg.Manifest
	rt, err := gameengine.NewRuntime(pkg.Logic, gameengine.Options{})
	if err != nil {
		return err
	}
	opts := m.DefaultOptions()
	for n := m.Players.Min; n <= m.Players.Max; n++ {
		players := make([]game.Player, n)
		for i := range players {
			players[i] = game.Player{ID: fmt.Sprintf("p%d", i+1), Name: fmt.Sprintf("Jugador %d", i+1), Seat: i}
			if i < len(m.Colors) {
				players[i].Color = m.Colors[i]
			}
		}
		ctx := gameengine.ViewCtx{Players: players, Options: opts}
		rng := rand.New(rand.NewChaCha8([32]byte{byte(n)}))
		state, err := rt.Call("setup", ctx, rng)
		if err != nil {
			return fmt.Errorf("%d jugadores: %w", n, err)
		}
		raw, err := rt.Call("status", ctx, nil, state)
		if err != nil {
			return fmt.Errorf("%d jugadores: %w", n, err)
		}
		var st game.Status
		if err := json.Unmarshal(raw, &st); err != nil || (st.Phase != "playing" && st.Phase != "over") {
			return fmt.Errorf("%d jugadores: status inválido: %s", n, raw)
		}
		for _, v := range append(players, game.Player{}) {
			var viewer any
			if v.ID != "" {
				viewer = v.ID
			}
			if _, err := rt.Call("view", ctx, nil, state, viewer); err != nil {
				return fmt.Errorf("%d jugadores, vista de %v: %w", n, viewer, err)
			}
		}
	}
	fmt.Fprintf(stdout, "%s %s: OK (manifest válido, logic.js carga en goja y arranca con %d a %d jugadores)\n", m.Name, m.Version, m.Players.Min, m.Players.Max)
	return nil
}
