package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/calli97/Boardgames-host/internal/db"
)

// SessionTTL es la duración de una sesión.
const SessionTTL = 30 * 24 * time.Hour

var (
	// ErrBadCredentials es el único error que ve quien intenta entrar, sea
	// que el usuario no existe, la contraseña es incorrecta o está desactivado.
	ErrBadCredentials = errors.New("usuario o contraseña incorrectos")
	ErrNoSession      = errors.New("sesión inválida o vencida")
	ErrUserExists     = errors.New("ya existe un usuario con ese nombre")
	ErrNotFound       = errors.New("usuario no encontrado")
)

// Store es el acceso a usuarios y sesiones.
type Store struct {
	DB  *gorm.DB
	Now func() time.Time
}

// NewStore crea un Store sobre una base ya migrada.
func NewStore(g *gorm.DB) *Store {
	return &Store{DB: g, Now: func() time.Time { return time.Now().UTC() }}
}

func (s *Store) now() time.Time { return s.Now().UTC() }

// ValidUsername: 2 a 32 caracteres, letras, números, punto, guion y guion bajo.
func ValidUsername(u string) bool {
	if len(u) < 2 || len(u) > 32 {
		return false
	}
	for _, r := range u {
		ok := r == '.' || r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !ok {
			return false
		}
	}
	return true
}

// CreateUser crea un usuario con contraseña.
func (s *Store) CreateUser(ctx context.Context, username, password, role string) (*db.User, error) {
	username = strings.TrimSpace(username)
	if !ValidUsername(username) {
		return nil, errors.New("usuario inválido: de 2 a 32 letras, números, '.', '-' o '_'")
	}
	if role != db.RoleAdmin && role != db.RolePlayer {
		return nil, errors.New("rol inválido")
	}
	if len(password) < MinPasswordLen {
		return nil, ErrWeakPassword
	}
	if taken, err := s.displayNameTaken(s.DB.WithContext(ctx), username); err != nil {
		return nil, err
	} else if taken {
		return nil, ErrUserExists
	}
	h, err := HashPassword(password)
	if err != nil {
		return nil, err
	}
	u := &db.User{Username: username, DisplayName: username, PasswordHash: h, Role: role, CreatedAt: s.now()}
	if err := s.DB.WithContext(ctx).Create(u).Error; err != nil {
		return nil, err
	}
	return u, nil
}

// FindUser busca por nombre (sin distinguir mayúsculas).
func (s *Store) FindUser(ctx context.Context, username string) (*db.User, error) {
	var u db.User
	err := s.DB.WithContext(ctx).Where("username = ?", strings.TrimSpace(username)).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// SetPassword cambia la contraseña y cierra todas las sesiones del usuario.
func (s *Store) SetPassword(ctx context.Context, username, password string) error {
	if len(password) < MinPasswordLen {
		return ErrWeakPassword
	}
	u, err := s.FindUser(ctx, username)
	if err != nil {
		return err
	}
	h, err := HashPassword(password)
	if err != nil {
		return err
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&db.User{}).Where("id = ?", u.ID).Update("password_hash", h).Error; err != nil {
			return err
		}
		return tx.Where("user_id = ?", u.ID).Delete(&db.Session{}).Error
	})
}

// SetRole cambia el rol de un usuario.
func (s *Store) SetRole(ctx context.Context, userID int64, role string) error {
	return s.DB.WithContext(ctx).Model(&db.User{}).Where("id = ?", userID).Update("role", role).Error
}

// FirstAdmin devuelve el primer admin activo, o ErrNotFound.
func (s *Store) FirstAdmin(ctx context.Context) (*db.User, error) {
	var u db.User
	err := s.DB.WithContext(ctx).Where("role = ? AND disabled = ?", db.RoleAdmin, false).Order("id").First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &u, err
}

// dummyHash se usa cuando el usuario no existe, para que la respuesta tarde
// lo mismo y no delate qué usuarios existen.
var dummyHash, _ = HashPassword("no-existe-este-usuario")

// Authenticate verifica usuario y contraseña.
func (s *Store) Authenticate(ctx context.Context, username, password string) (*db.User, error) {
	u, err := s.FindUser(ctx, username)
	if errors.Is(err, ErrNotFound) {
		VerifyPassword(password, dummyHash)
		return nil, ErrBadCredentials
	}
	if err != nil {
		return nil, err
	}
	if !VerifyPassword(password, u.PasswordHash) || u.Disabled {
		return nil, ErrBadCredentials
	}
	return u, nil
}

func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// CreateSession crea una sesión y devuelve el token (32 bytes aleatorios);
// en la base solo queda su SHA-256.
func (s *Store) CreateSession(ctx context.Context, userID int64) (token string, expires time.Time, err error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", time.Time{}, err
	}
	token = base64.RawURLEncoding.EncodeToString(b[:])
	now := s.now()
	sess := db.Session{TokenHash: hashToken(token), UserID: userID, CreatedAt: now, ExpiresAt: now.Add(SessionTTL), LastSeenAt: now}
	if err := s.DB.WithContext(ctx).Create(&sess).Error; err != nil {
		return "", time.Time{}, err
	}
	return token, sess.ExpiresAt, nil
}

// LookupSession devuelve el usuario de un token válido.
func (s *Store) LookupSession(ctx context.Context, token string) (*db.User, error) {
	if token == "" {
		return nil, ErrNoSession
	}
	var sess db.Session
	err := s.DB.WithContext(ctx).Where("token_hash = ?", hashToken(token)).First(&sess).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNoSession
	}
	if err != nil {
		return nil, err
	}
	now := s.now()
	if !now.Before(sess.ExpiresAt) {
		_ = s.DB.WithContext(ctx).Delete(&sess).Error
		return nil, ErrNoSession
	}
	var u db.User
	if err := s.DB.WithContext(ctx).First(&u, sess.UserID).Error; err != nil || u.Disabled {
		return nil, ErrNoSession
	}
	if now.Sub(sess.LastSeenAt) > time.Minute {
		_ = s.DB.WithContext(ctx).Model(&sess).Update("last_seen_at", now).Error
	}
	return &u, nil
}

// DeleteSession cierra la sesión del token (si existe).
func (s *Store) DeleteSession(ctx context.Context, token string) error {
	return s.DB.WithContext(ctx).Where("token_hash = ?", hashToken(token)).Delete(&db.Session{}).Error
}

// PurgeExpired borra las sesiones vencidas.
func (s *Store) PurgeExpired(ctx context.Context) error {
	return s.DB.WithContext(ctx).Where("expires_at <= ?", s.now()).Delete(&db.Session{}).Error
}
