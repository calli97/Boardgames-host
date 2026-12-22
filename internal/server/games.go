package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"

	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/game"
	"github.com/calli97/Boardgames-host/internal/installer"
	"github.com/calli97/Boardgames-host/internal/room"
	"github.com/calli97/Boardgames-host/internal/version"
)

// Games es lo que el servidor necesita del instalador.
type Games interface {
	List(ctx context.Context) ([]db.Game, error)
	Remove(ctx context.Context, id int64) error
	Dir(ctx context.Context, owner, repo, version string) (string, error)
	CheckUpdate(ctx context.Context, id int64) (*installer.Update, error)
	InstallUpdate(ctx context.Context, id int64) (*installer.Update, error)
}

// updateErr responde un error de buscar o instalar una versión nueva. El
// mensaje es para el admin (GitHub no contesta, zip inválido, hostApi...).
func updateErr(w http.ResponseWriter, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	writeJSON(w, http.StatusBadGateway, map[string]string{"error": "update_failed", "message": err.Error()})
}

func gameID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_id"})
	}
	return id, err == nil
}

// checkGame: POST /api/admin/games/{id}/check. Busca si hay una versión nueva.
func checkGame(g Games) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := gameID(w, r)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		u, err := g.CheckUpdate(ctx, id)
		if err != nil {
			updateErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, u)
	}
}

// confirmedMatches lee ?deleteMatches=3,5: las partidas que el admin aceptó
// perder en el aviso. Van por id para no borrar una que no haya visto.
func confirmedMatches(r *http.Request) ([]int64, error) {
	var ids []int64
	for s := range strings.SplitSeq(r.URL.Query().Get("deleteMatches"), ",") {
		if s == "" {
			continue
		}
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func unconfirmed(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]string{"error": "has_matches", "message": room.ErrUnconfirmed.Error()})
}

// dropVersion desinstala una versión junto con sus partidas confirmadas.
func dropVersion(ctx context.Context, g Games, rm *room.Room, row db.Game, confirmed []int64) error {
	remove := func() error { return g.Remove(ctx, row.ID) }
	if rm == nil {
		return remove()
	}
	return rm.DropVersion(ctx, row.Owner+"/"+row.Repo, row.Version, confirmed, remove)
}

// updateGame: POST /api/admin/games/{id}/update[?deleteMatches=ID,ID]. Instala
// el último release y saca las versiones anteriores con sus partidas sin
// terminar. Si alguna no está confirmada responde 409 antes de bajar nada; las
// partidas se borran recién cuando la versión nueva ya quedó instalada.
func updateGame(g Games, rm *room.Room) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := gameID(w, r)
		if !ok {
			return
		}
		confirmed, err := confirmedMatches(r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_id"})
			return
		}
		// Si el admin cierra la pestaña, una instalación empezada termina igual.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Minute)
		defer cancel()
		old, err := versionsOf(ctx, g, id)
		if err != nil {
			updateErr(w, err)
			return
		}
		if rm != nil {
			ms, _, err := rm.Unfinished(ctx)
			if err != nil {
				updateErr(w, err)
				return
			}
			for _, row := range old {
				for _, m := range matchesOf(row, ms) {
					if !slices.Contains(confirmed, m.ID) {
						unconfirmed(w)
						return
					}
				}
			}
		}
		u, err := g.InstallUpdate(ctx, id)
		if err != nil {
			updateErr(w, err)
			return
		}
		for _, row := range old {
			if !version.Newer(u.Current, row.Version) {
				continue
			}
			// Puede haber una partida que empezó durante la descarga: esa versión
			// queda instalada, y se puede borrar después desde el panel.
			if err := dropVersion(ctx, g, rm, row, confirmed); err != nil {
				slog.Warn("no se pudo sacar la versión anterior", "juego", row.Owner+"/"+row.Repo, "version", row.Version, "err", err)
			}
		}
		writeJSON(w, http.StatusOK, u)
	}
}

// versionsOf devuelve todas las versiones instaladas del juego de la fila id.
func versionsOf(ctx context.Context, g Games, id int64) ([]db.Game, error) {
	rows, err := g.List(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(rows, func(x db.Game) bool { return x.ID == id })
	if i < 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var out []db.Game
	for _, x := range rows {
		if x.Owner == rows[i].Owner && x.Repo == rows[i].Repo {
			out = append(out, x)
		}
	}
	return out, nil
}

// matchesOf filtra las partidas que se juegan con esa versión.
func matchesOf(row db.Game, ms []room.SavedMatch) []room.SavedMatch {
	out := []room.SavedMatch{}
	for _, m := range ms {
		if m.Game == row.Owner+"/"+row.Repo && m.Version == row.Version {
			out = append(out, m)
		}
	}
	return out
}

// checkHost: POST /api/admin/host/check. Solo avisa: el host se actualiza con
// `bgh update`.
func checkHost(latest func(context.Context) (string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		tag, err := latest(ctx)
		if err != nil {
			updateErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"current": version.Version, "latest": tag, "available": version.Newer(tag, version.Version)})
	}
}

// gameCSP arma la CSP del front de un juego. El documento corre en un origen
// opaco (sandbox sin allow-same-origin), donde 'self' no matchea nada: por
// eso se nombra el origen del host más la carpeta de esa versión.
func gameCSP(origin, base string) string {
	src := origin + base
	return "default-src 'none'; " +
		"script-src " + src + "; " +
		"style-src " + src + " 'unsafe-inline'; " +
		"img-src " + src + " data: blob:; " +
		"font-src " + src + " data:; " +
		"media-src " + src + " data: blob:; " +
		"connect-src 'none'; " +
		"frame-ancestors 'self'; " +
		"base-uri 'none'; form-action 'none'; " +
		"sandbox allow-scripts"
}

func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// serveGame atiende /games/{owner}/{repo}/{version}/* desde disco. Es
// público: desde el origen opaco del iframe no viajan cookies igual.
func serveGame(g Games) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		owner, repo, ver := chi.URLParam(r, "owner"), chi.URLParam(r, "repo"), chi.URLParam(r, "version")
		rest := chi.URLParam(r, "*")
		if !game.SafePath(owner) || !game.SafePath(repo) || !game.SafePath(ver) || strings.Contains(ver, "/") {
			http.NotFound(w, r)
			return
		}
		if rest == "" || strings.HasSuffix(rest, "/") {
			rest += "index.html"
		}
		if !game.SafePath(rest) {
			http.NotFound(w, r)
			return
		}
		dir, err := g.Dir(r.Context(), owner, repo, ver)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(filepath.Join(dir, filepath.FromSlash(path.Clean(rest))))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() {
			http.NotFound(w, r) // sin listados de carpetas
			return
		}
		base := "/games/" + owner + "/" + repo + "/" + ver + "/"
		h := w.Header()
		h.Set("Content-Security-Policy", gameCSP(requestOrigin(r), base))
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		// Los <script type=module> desde un origen opaco van con CORS (Origin: null).
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Cache-Control", "public, max-age=3600")
		http.ServeContent(w, r, st.Name(), st.ModTime(), f)
	}
}

type gameView struct {
	db.Game
	Name    string `json:"name"`
	InUse   bool   `json:"inUse"` // la sala la tiene elegida o se está jugando
	Players any    `json:"players"`
	// Matches: partidas sin terminar que se pierden si se borra esta versión.
	// Live es la que se está jugando ahora, si es una de ellas.
	Matches []room.SavedMatch `json:"matches"`
	Live    int64             `json:"live,omitempty"`
}

func listGames(g Games, rm *room.Room) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := g.List(r.Context())
		var ms []room.SavedMatch
		var live int64
		if err == nil && rm != nil {
			ms, live, err = rm.Unfinished(r.Context())
		}
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
			return
		}
		// De cada juego, la versión más nueva primero (List ya los agrupa por repo).
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := rows[i], rows[j]
			if a.Owner != b.Owner {
				return a.Owner < b.Owner
			}
			if a.Repo != b.Repo {
				return a.Repo < b.Repo
			}
			return version.Newer(a.Version, b.Version)
		})
		out := make([]gameView, 0, len(rows))
		for _, row := range rows {
			v := gameView{Game: row, Matches: matchesOf(row, ms)}
			var m game.Manifest
			if err := json.Unmarshal([]byte(row.Manifest), &m); err == nil {
				v.Name, v.Players = m.Name, m.Players
			}
			v.InUse = rm != nil && rm.UsesGame(row.Owner+"/"+row.Repo, row.Version)
			if slices.ContainsFunc(v.Matches, func(m room.SavedMatch) bool { return m.ID == live }) {
				v.Live = live
			}
			out = append(out, v)
		}
		writeJSON(w, http.StatusOK, map[string]any{"games": out})
	}
}

// deleteGame: DELETE /api/admin/games/{id}[?deleteMatches=ID,ID]. Borra una
// versión y sus partidas sin terminar, si el admin las confirmó todas.
func deleteGame(g Games, rm *room.Room) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := gameID(w, r)
		if !ok {
			return
		}
		confirmed, err := confirmedMatches(r)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_id"})
			return
		}
		rows, err := g.List(r.Context())
		if err == nil {
			if i := slices.IndexFunc(rows, func(x db.Game) bool { return x.ID == id }); i >= 0 {
				err = dropVersion(r.Context(), g, rm, rows[i], confirmed)
			} else {
				err = gorm.ErrRecordNotFound
			}
		}
		switch {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, gorm.ErrRecordNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		case errors.Is(err, room.ErrUnconfirmed):
			unconfirmed(w)
		case errors.Is(err, installer.ErrInUse):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "in_use", "message": err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		}
	}
}
