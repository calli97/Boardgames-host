package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"gorm.io/gorm"

	"github.com/calli97/Boardgames-host/internal/db"
)

// Volver a entrar (invitados): al entrar con un link de invitación, el
// invitado recibe un código propio que su navegador guarda. Con ese código
// recupera el mismo usuario (apodo, asiento y partida) aunque haya perdido la
// cookie, haya cambiado de navegador o la dirección del host sea otra.

// ErrReturnCode no distingue entre un código que no existe y un invitado bloqueado.
var ErrReturnCode = errors.New("ese código no sirve: fijate que esté bien escrito o pedile uno nuevo al admin")

// ErrNotGuest: los usuarios con contraseña entran con su contraseña.
var ErrNotGuest = errors.New("solo los invitados usan un código para volver")

// returnAlphabet son 32 símbolos sin 0/O ni 1/I, para poder dictarlo.
const returnAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

const returnCodeLen = 16 // 80 bits

// ReturnPath es la ruta del link personal para volver.
func ReturnPath(code string) string { return "/volver/" + code }

func newReturnCode() (string, error) {
	var b [returnCodeLen]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	var sb strings.Builder
	for i, x := range b {
		if i > 0 && i%4 == 0 {
			sb.WriteByte('-')
		}
		sb.WriteByte(returnAlphabet[x%32])
	}
	return sb.String(), nil
}

// normalizeReturnCode acepta minúsculas y guiones o espacios de más.
func normalizeReturnCode(s string) string {
	return strings.NewReplacer("-", "", " ", "").Replace(strings.ToUpper(strings.TrimSpace(s)))
}

// CreateReturnCode genera un código para el invitado userID.
func (s *Store) CreateReturnCode(ctx context.Context, userID int64) (string, error) {
	u, err := s.GetUser(ctx, userID)
	if err != nil {
		return "", err
	}
	if u.Role != db.RoleGuest {
		return "", ErrNotGuest
	}
	code, err := newReturnCode()
	if err != nil {
		return "", err
	}
	row := db.ReturnCode{CodeHash: hashToken(normalizeReturnCode(code)), UserID: userID, CreatedAt: s.now()}
	return code, s.DB.WithContext(ctx).Create(&row).Error
}

// UserByReturnCode busca al invitado dueño del código.
func (s *Store) UserByReturnCode(ctx context.Context, code string) (*db.User, error) {
	var row db.ReturnCode
	err := s.DB.WithContext(ctx).Where("code_hash = ?", hashToken(normalizeReturnCode(code))).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrReturnCode
	}
	if err != nil {
		return nil, err
	}
	u, err := s.GetUser(ctx, row.UserID)
	if err != nil {
		return nil, err
	}
	if u.Disabled || u.Role != db.RoleGuest {
		return nil, ErrReturnCode
	}
	return u, nil
}

// Return: POST /api/return {code}. Público: abre una sesión nueva del invitado.
func (s *Service) Return(w http.ResponseWriter, r *http.Request) {
	ip := remoteIP(r)
	if ok, wait := s.Limiter.Allow(ip); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "demasiados_intentos", "demasiados intentos fallidos, esperá unos minutos")
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &req) {
		return
	}
	u, err := s.Store.UserByReturnCode(r.Context(), req.Code)
	if errors.Is(err, ErrReturnCode) {
		s.Limiter.Fail(ip)
		writeErr(w, http.StatusGone, "codigo_invalido", err.Error())
		return
	}
	if err != nil {
		s.internal(w, "volver", err)
		return
	}
	tok, exp, err := s.Store.CreateSession(r.Context(), u.ID)
	if err != nil {
		s.internal(w, "crear sesión", err)
		return
	}
	s.setSessionCookie(w, r, tok, exp)
	s.Logger.Info("invitado volvió", "ip", ip, "nick", u.DisplayName)
	writeJSON(w, http.StatusOK, map[string]any{"user": u})
}

func (s *Service) writeReturnCode(w http.ResponseWriter, r *http.Request, id int64) {
	code, err := s.Store.CreateReturnCode(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusNotFound, "no_existe", err.Error())
	case errors.Is(err, ErrNotGuest):
		writeErr(w, http.StatusBadRequest, "no_es_invitado", err.Error())
	case err != nil:
		s.internal(w, "código para volver", err)
	default:
		writeJSON(w, http.StatusCreated, map[string]any{"code": code, "path": ReturnPath(code)})
	}
}

// MyReturnCode: POST /api/me/return-code. Para invitados que ya estaban
// adentro y cuyo navegador todavía no tiene un código.
func (s *Service) MyReturnCode(w http.ResponseWriter, r *http.Request) {
	s.writeReturnCode(w, r, UserFrom(r.Context()).ID)
}

// UserReturnCode: POST /api/admin/users/{id}/return-code. Para el invitado
// que perdió todo: el admin le pasa el link.
func (s *Service) UserReturnCode(w http.ResponseWriter, r *http.Request) {
	if id, ok := userID(w, r); ok {
		s.writeReturnCode(w, r, id)
	}
}
