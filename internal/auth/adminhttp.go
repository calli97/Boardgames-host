package auth

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/calli97/Boardgames-host/internal/db"
)

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "pedido_invalido", "pedido inválido")
		return false
	}
	return true
}

func (s *Service) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, exp time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: token, Path: "/",
		Expires: exp, MaxAge: int(time.Until(exp).Seconds()),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil,
	})
}

func (s *Service) internal(w http.ResponseWriter, what string, err error) {
	s.Logger.Error(what, "err", err)
	writeErr(w, http.StatusInternalServerError, "interno", "error interno")
}

// ── invitaciones ──────────────────────────────────────────────

type inviteJSON struct {
	ID        string     `json:"id"` // SHA-256 del token: sirve para revocar, no para entrar
	CreatedBy *int64     `json:"createdBy,omitempty"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	MaxUses   int        `json:"maxUses"`
	Uses      int        `json:"uses"`
	Usable    bool       `json:"usable"`
	CreatedAt time.Time  `json:"createdAt"`
}

func (s *Service) inviteOut(inv *db.Invite) inviteJSON {
	return inviteJSON{ID: inv.TokenHash, CreatedBy: inv.CreatedBy, ExpiresAt: inv.ExpiresAt, MaxUses: inv.MaxUses,
		Uses: inv.Uses, Usable: InviteUsable(inv, s.Store.now()), CreatedAt: inv.CreatedAt}
}

// JoinPath es la ruta del link de invitación que abre el amigo.
func JoinPath(token string) string { return "/join/" + token }

// CreateInvite: POST /api/admin/invites {ttlHours, maxUses}.
func (s *Service) CreateInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TTLHours float64 `json:"ttlHours"`
		MaxUses  int     `json:"maxUses"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.TTLHours == 0 {
		req.TTLHours = 24
	}
	if req.MaxUses == 0 {
		req.MaxUses = 1
	}
	tok, inv, err := s.Store.CreateInvite(r.Context(), UserFrom(r.Context()).ID, time.Duration(req.TTLHours*float64(time.Hour)), req.MaxUses)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invitacion_invalida", err.Error())
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"invite": s.inviteOut(inv),
		"token":  tok, // se muestra una sola vez
		"path":   JoinPath(tok),
		"url":    scheme + "://" + r.Host + JoinPath(tok),
	})
}

// ListInvites: GET /api/admin/invites.
func (s *Service) ListInvites(w http.ResponseWriter, r *http.Request) {
	invs, err := s.Store.ListInvites(r.Context())
	if err != nil {
		s.internal(w, "listar invitaciones", err)
		return
	}
	out := make([]inviteJSON, 0, len(invs))
	for i := range invs {
		out = append(out, s.inviteOut(&invs[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"invites": out})
}

// RevokeInvite: DELETE /api/admin/invites/{id}.
func (s *Service) RevokeInvite(w http.ResponseWriter, r *http.Request) {
	err := s.Store.RevokeInvite(r.Context(), chi.URLParam(r, "id"))
	if errors.Is(err, ErrNotFound) {
		writeErr(w, http.StatusNotFound, "no_existe", "no existe esa invitación")
		return
	}
	if err != nil {
		s.internal(w, "revocar invitación", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Join: POST /api/join/{token} {nickname}. Público.
func (s *Service) Join(w http.ResponseWriter, r *http.Request) {
	ip := remoteIP(r)
	if ok, wait := s.Limiter.Allow(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "demasiados_intentos", "demasiados intentos fallidos, esperá unos minutos")
		return
	}
	var req struct {
		Nickname string `json:"nickname"`
	}
	if !decode(w, r, &req) {
		return
	}
	u, err := s.Store.JoinWithInvite(r.Context(), chi.URLParam(r, "token"), req.Nickname)
	switch {
	case errors.Is(err, ErrInviteInvalid):
		s.Limiter.Fail(ip)
		writeErr(w, http.StatusGone, "invitacion_invalida", err.Error())
		return
	case errors.Is(err, ErrNicknameTaken):
		writeErr(w, http.StatusConflict, "apodo_en_uso", err.Error())
		return
	case errors.Is(err, ErrNicknameBad):
		writeErr(w, http.StatusBadRequest, "apodo_invalido", err.Error())
		return
	case err != nil:
		s.internal(w, "join", err)
		return
	}
	tok, exp, err := s.Store.CreateSession(r.Context(), u.ID)
	if err != nil {
		s.internal(w, "crear sesión", err)
		return
	}
	s.setSessionCookie(w, r, tok, exp)
	s.Logger.Info("invitado entró", "ip", ip, "nick", u.DisplayName)
	out := map[string]any{"user": u}
	if code, err := s.Store.CreateReturnCode(r.Context(), u.ID); err == nil {
		out["returnCode"] = code
	} else {
		s.Logger.Warn("código para volver", "err", err) // ya entró: el front pide otro después
	}
	writeJSON(w, http.StatusCreated, out)
}

// ── usuarios ──────────────────────────────────────────────────

func userID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no_existe", "usuario no encontrado")
		return 0, false
	}
	return id, true
}

func (s *Service) userErr(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, "no_existe", err.Error())
	case errors.Is(err, ErrUserExists), errors.Is(err, ErrNicknameTaken):
		writeErr(w, http.StatusConflict, "ya_existe", err.Error())
	case errors.Is(err, ErrLastAdmin):
		writeErr(w, http.StatusConflict, "ultimo_admin", err.Error())
	default:
		// Errores de validación del store (mensajes para el usuario).
		writeErr(w, http.StatusBadRequest, "invalido", err.Error())
	}
}

// ListUsers: GET /api/admin/users.
func (s *Service) ListUsers(w http.ResponseWriter, r *http.Request) {
	us, err := s.Store.ListUsers(r.Context())
	if err != nil {
		s.internal(w, "listar usuarios", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": us})
}

// CreateUser: POST /api/admin/users {username, password, role}.
func (s *Service) CreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Role == "" {
		req.Role = db.RolePlayer
	}
	u, err := s.Store.CreateUser(r.Context(), req.Username, req.Password, req.Role)
	if err != nil {
		s.userErr(w, "crear usuario", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"user": u})
}

// UpdateUser: PATCH /api/admin/users/{id} {disabled?, role?, password?, displayName?}.
func (s *Service) UpdateUser(w http.ResponseWriter, r *http.Request) {
	id, ok := userID(w, r)
	if !ok {
		return
	}
	var p UserPatch
	if !decode(w, r, &p) {
		return
	}
	if me := UserFrom(r.Context()); me.ID == id && (p.Disabled != nil && *p.Disabled || p.Role != nil && *p.Role != db.RoleAdmin) {
		writeErr(w, http.StatusConflict, "sobre_vos", "no podés desactivarte ni sacarte el rol de admin")
		return
	}
	u, err := s.Store.UpdateUser(r.Context(), id, p)
	if err != nil {
		s.userErr(w, "modificar usuario", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

// DeleteUser: DELETE /api/admin/users/{id}.
func (s *Service) DeleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := userID(w, r)
	if !ok {
		return
	}
	if UserFrom(r.Context()).ID == id {
		writeErr(w, http.StatusConflict, "sobre_vos", "no podés borrarte a vos mismo")
		return
	}
	if err := s.Store.DeleteUser(r.Context(), id); err != nil {
		s.userErr(w, "borrar usuario", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
