package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"

	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/game"
	"github.com/calli97/Boardgames-host/internal/installer"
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

func gameUpdate(timeout time.Duration, f func(context.Context, int64) (*installer.Update, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_id"})
			return
		}
		// Si el admin cierra la pestaña, una instalación empezada termina igual.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
		defer cancel()
		u, err := f(ctx, id)
		if err != nil {
			updateErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, u)
	}
}

// checkGame: POST /api/admin/games/{id}/check. Busca si hay una versión nueva.
func checkGame(g Games) http.HandlerFunc { return gameUpdate(20*time.Second, g.CheckUpdate) }

// updateGame: POST /api/admin/games/{id}/update. La instala al lado de la
// actual; una partida en curso sigue con la suya.
func updateGame(g Games) http.HandlerFunc { return gameUpdate(5*time.Minute, g.InstallUpdate) }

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
	InUse   bool   `json:"inUse"`
	Players any    `json:"players"`
}

func listGames(g Games, inUse func(key, version string) bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := g.List(r.Context())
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
			v := gameView{Game: row}
			var m game.Manifest
			if err := json.Unmarshal([]byte(row.Manifest), &m); err == nil {
				v.Name, v.Players = m.Name, m.Players
			}
			v.InUse = inUse != nil && inUse(row.Owner+"/"+row.Repo, row.Version)
			out = append(out, v)
		}
		writeJSON(w, http.StatusOK, map[string]any{"games": out})
	}
}

func deleteGame(g Games, inUse func(key, version string) bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_id"})
			return
		}
		if inUse != nil {
			rows, _ := g.List(r.Context())
			for _, row := range rows {
				if row.ID == id && inUse(row.Owner+"/"+row.Repo, row.Version) {
					writeJSON(w, http.StatusConflict, map[string]string{"error": "in_use", "message": installer.ErrInUse.Error()})
					return
				}
			}
		}
		switch err := g.Remove(r.Context(), id); {
		case err == nil:
			w.WriteHeader(http.StatusNoContent)
		case errors.Is(err, gorm.ErrRecordNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		case errors.Is(err, installer.ErrInUse):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "in_use", "message": err.Error()})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		}
	}
}
