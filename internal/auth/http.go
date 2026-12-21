package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/calli97/Boardgames-host/internal/db"
)

// CookieName es la cookie de sesión.
const CookieName = "bgh_session"

type ctxKey struct{}

// UserFrom devuelve el usuario logueado del contexto (o nil).
func UserFrom(ctx context.Context) *db.User {
	u, _ := ctx.Value(ctxKey{}).(*db.User)
	return u
}

// Service junta el store, el limitador y los handlers HTTP.
type Service struct {
	Store   *Store
	Limiter *Limiter
	Logger  *slog.Logger
}

// NewService arma el servicio con el limitador por defecto.
func NewService(s *Store, l *slog.Logger) *Service {
	if l == nil {
		l = slog.Default()
	}
	return &Service{Store: s, Limiter: NewLimiter(), Logger: l}
}

// remoteIP usa la IP de la conexión: el host está expuesto directo, así que
// no se confía en X-Forwarded-For (lo podría falsear cualquiera para
// saltarse el límite de intentos).
func remoteIP(r *http.Request) netip.Addr {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr().Unmap()
}

// Middleware carga el usuario de la cookie (si hay) en el contexto.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(CookieName); err == nil && c.Value != "" {
			if u, err := s.Store.LookupSession(r.Context(), c.Value); err == nil {
				r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, u))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// RequireLogin responde 401 si no hay usuario.
func RequireLogin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if UserFrom(r.Context()) == nil {
			writeErr(w, http.StatusUnauthorized, "no_autenticado", "tenés que iniciar sesión")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireRole responde 401 sin sesión y 403 si el rol no alcanza.
func RequireRole(role string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return RequireLogin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if UserFrom(r.Context()).Role != role {
				writeErr(w, http.StatusForbidden, "prohibido", "no tenés permiso para esto")
				return
			}
			next.ServeHTTP(w, r)
		}))
	}
}

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Login: POST /api/auth/login {username, password}.
func (s *Service) Login(w http.ResponseWriter, r *http.Request) {
	ip := remoteIP(r)
	if ok, wait := s.Limiter.Allow(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		writeErr(w, http.StatusTooManyRequests, "demasiados_intentos", "demasiados intentos fallidos, esperá unos minutos")
		return
	}
	var req loginReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "pedido_invalido", "pedido inválido")
		return
	}
	u, err := s.Store.Authenticate(r.Context(), req.Username, req.Password)
	if errors.Is(err, ErrBadCredentials) {
		s.Limiter.Fail(ip)
		s.Logger.Info("login fallido", "ip", ip, "user", req.Username)
		writeErr(w, http.StatusUnauthorized, "credenciales", ErrBadCredentials.Error())
		return
	}
	if err != nil {
		s.Logger.Error("login", "err", err)
		writeErr(w, http.StatusInternalServerError, "interno", "error interno")
		return
	}
	token, exp, err := s.Store.CreateSession(r.Context(), u.ID)
	if err != nil {
		s.Logger.Error("crear sesión", "err", err)
		writeErr(w, http.StatusInternalServerError, "interno", "error interno")
		return
	}
	s.Limiter.Reset(ip)
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: token, Path: "/",
		Expires: exp, MaxAge: int(time.Until(exp).Seconds()),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil,
	})
	s.Logger.Info("login", "ip", ip, "user", u.Username)
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

// Logout: POST /api/auth/logout. Siempre 204, haya sesión o no.
func (s *Service) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(CookieName); err == nil && c.Value != "" {
		_ = s.Store.DeleteSession(r.Context(), c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil,
	})
	w.WriteHeader(http.StatusNoContent)
}

// Me: GET /api/me (montar detrás de RequireLogin).
func (s *Service) Me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"user": UserFrom(r.Context())})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"error": code, "message": msg})
}
