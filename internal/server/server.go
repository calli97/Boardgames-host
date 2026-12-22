// Package server arma el servidor HTTP del host: front embebido, API,
// WebSocket y el front de cada juego, todo en un mismo puerto (D-06).
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/calli97/Boardgames-host/internal/auth"
	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/netcheck"
	"github.com/calli97/Boardgames-host/internal/room"
	"github.com/calli97/Boardgames-host/internal/version"
)

// Config es la configuración mínima del servidor.
type Config struct {
	Addr   string // p. ej. ":8080"
	Static fs.FS  // front embebido
	Logger *slog.Logger

	// ProbeNonce se responde en netcheck.ProbePath para que un `bgh probe`
	// pueda confirmar que el puerto llega a este host mientras corre.
	ProbeNonce string
	// Auth: login, sesiones y roles. Sin Auth no se montan las rutas que
	// necesitan usuario (/api/auth, /api/me, /api/netinfo).
	Auth *auth.Service
	// Room es la sala; se atiende por WebSocket en /ws (requiere sesión).
	Room *room.Room
	// NetInfo devuelve el estado del cartel de IP para /api/netinfo (solo admin).
	NetInfo func() any
	// Games: juegos instalados. Sirve /games/... y /api/admin/games.
	Games Games
	// LatestHost devuelve el tag del último release del host (para avisar).
	LatestHost func(ctx context.Context) (string, error)
	// OnListen se llama con la dirección real una vez abierto el puerto.
	OnListen func(addr net.Addr)
	// Extra son otros listeners atendidos por el mismo servidor, p. ej. las
	// conexiones que llegan por el túnel del relay (D-17).
	Extra []net.Listener
	// Wrap envuelve el handler raíz (p. ej. para los desafíos HTTP-01 de ACME).
	Wrap func(http.Handler) http.Handler
}

// New devuelve el handler raíz del host.
func New(cfg Config) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// Sin middleware.RealIP: el host está expuesto directo a internet y
	// X-Forwarded-For lo puede falsear cualquiera (p. ej. para saltarse el
	// límite de intentos de login).
	r.Use(requestLogger(cfg.Logger))
	r.Use(middleware.Recoverer)

	if cfg.ProbeNonce != "" {
		r.Get(netcheck.ProbePath, netcheck.NonceHandler(cfg.ProbeNonce))
	}

	var inUse func(key, version string) bool
	if cfg.Room != nil {
		inUse = cfg.Room.UsesGame
	}

	r.Route("/api", func(r chi.Router) {
		r.Use(middleware.SetHeader("Cache-Control", "no-store"))
		r.Get("/health", handleHealth)
		r.Get("/version", handleVersion)
		if cfg.Auth != nil {
			a := cfg.Auth
			r.Group(func(r chi.Router) {
				r.Use(a.Middleware)
				r.Post("/auth/login", a.Login)
				r.Post("/auth/logout", a.Logout)
				r.With(auth.RequireLogin).Get("/me", a.Me)
				r.Post("/join/{token}", a.Join)
				r.Post("/return", a.Return)
				r.With(auth.RequireLogin).Post("/me/return-code", a.MyReturnCode)
				r.Route("/admin", func(r chi.Router) {
					r.Use(auth.RequireRole(db.RoleAdmin))
					r.Post("/invites", a.CreateInvite)
					r.Get("/invites", a.ListInvites)
					r.Delete("/invites/{id}", a.RevokeInvite)
					r.Post("/users", a.CreateUser)
					r.Get("/users", a.ListUsers)
					r.Patch("/users/{id}", a.UpdateUser)
					r.Delete("/users/{id}", a.DeleteUser)
					r.Post("/users/{id}/return-code", a.UserReturnCode)
					if cfg.LatestHost != nil {
						r.Post("/host/check", checkHost(cfg.LatestHost))
					}
					if cfg.Room != nil {
						r.Get("/matches", listMatches(cfg.Room))
						r.Delete("/matches/{id}", deleteMatch(cfg.Room))
					}
					if cfg.Games != nil {
						r.Get("/games", listGames(cfg.Games, inUse))
						r.Delete("/games/{id}", deleteGame(cfg.Games, inUse))
						r.Post("/games/{id}/check", checkGame(cfg.Games))
						r.Post("/games/{id}/update", updateGame(cfg.Games))
					}
				})
				if cfg.NetInfo != nil {
					r.With(auth.RequireRole(db.RoleAdmin)).Get("/netinfo", func(w http.ResponseWriter, _ *http.Request) {
						writeJSON(w, http.StatusOK, cfg.NetInfo())
					})
				}
			})
		}
		r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		})
	})

	if cfg.Auth != nil && cfg.Room != nil {
		rm := cfg.Room
		r.With(cfg.Auth.Middleware, auth.RequireLogin).Get("/ws", func(w http.ResponseWriter, req *http.Request) {
			u := auth.UserFrom(req.Context())
			rm.ServeWS(w, req, room.User{ID: strconv.FormatInt(u.ID, 10), Name: u.DisplayName, Role: u.Role})
		})
	}

	if cfg.Games != nil {
		r.Get("/games/{owner}/{repo}/{version}/*", serveGame(cfg.Games))
	}

	r.Handle("/*", spaHandler(cfg.Static))
	return r
}

// Run levanta el servidor y lo apaga ordenadamente cuando ctx se cancela.
func Run(ctx context.Context, cfg Config) error {
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	return Serve(ctx, ln, cfg)
}

// Serve es como Run pero con un listener ya abierto (útil en tests).
func Serve(ctx context.Context, ln net.Listener, cfg Config) error {
	h := New(cfg)
	if cfg.Wrap != nil {
		h = cfg.Wrap(h)
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	for _, l := range cfg.Extra {
		go func() {
			if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) && cfg.Logger != nil {
				cfg.Logger.Warn("listener extra cerrado", "addr", l.Addr(), "err", err)
			}
		}()
	}
	if cfg.OnListen != nil {
		cfg.OnListen(ln.Addr())
	}

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return err
		}
		if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

func handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": version.Version})
}

func handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"version": version.Version, "hostApi": version.HostAPI})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func requestLogger(l *slog.Logger) func(http.Handler) http.Handler {
	if l == nil {
		l = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			start := time.Now()
			next.ServeHTTP(ww, r)
			l.Debug("http", "method", r.Method, "path", r.URL.Path, "status", ww.Status(),
				"dur", time.Since(start), "id", middleware.GetReqID(r.Context()))
		})
	}
}
