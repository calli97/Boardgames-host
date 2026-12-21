package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/calli97/Boardgames-host/internal/db"
)

// Invitaciones (D-09): el admin genera un link /join/<token>; el amigo
// entra con un apodo y queda como usuario "guest", sin contraseña.

var (
	ErrInviteInvalid = errors.New("la invitación no existe, venció o ya se usó")
	ErrNicknameTaken = errors.New("ese apodo ya está en uso, elegí otro")
	ErrNicknameBad   = errors.New("el apodo tiene que tener de 2 a 24 caracteres (letras, números, espacios, '.', '-' o '_')")
)

// GuestPrefix va delante del username de los invitados. ValidUsername no
// acepta ':', así que un usuario real nunca choca con un invitado.
const GuestPrefix = "guest:"

// MaxInviteTTL y MaxInviteUses acotan lo que puede pedir el admin.
const (
	MaxInviteTTL  = 30 * 24 * time.Hour
	MaxInviteUses = 100
)

func randomToken() (string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// CreateInvite crea una invitación y devuelve el token (se muestra una sola vez).
func (s *Store) CreateInvite(ctx context.Context, createdBy int64, ttl time.Duration, maxUses int) (string, *db.Invite, error) {
	if ttl <= 0 || ttl > MaxInviteTTL {
		return "", nil, errors.New("la duración tiene que ser de 1 hora a 30 días")
	}
	if maxUses < 1 || maxUses > MaxInviteUses {
		return "", nil, errors.New("los usos tienen que ser de 1 a 100")
	}
	tok, err := randomToken()
	if err != nil {
		return "", nil, err
	}
	now := s.now()
	exp := now.Add(ttl)
	inv := &db.Invite{TokenHash: hashToken(tok), CreatedBy: &createdBy, ExpiresAt: &exp, MaxUses: maxUses, CreatedAt: now}
	if err := s.DB.WithContext(ctx).Create(inv).Error; err != nil {
		return "", nil, err
	}
	return tok, inv, nil
}

// ListInvites devuelve las invitaciones, las más nuevas primero.
func (s *Store) ListInvites(ctx context.Context) ([]db.Invite, error) {
	var out []db.Invite
	err := s.DB.WithContext(ctx).Order("created_at DESC").Find(&out).Error
	return out, err
}

// RevokeInvite borra una invitación por su hash.
func (s *Store) RevokeInvite(ctx context.Context, tokenHash string) error {
	if _, err := hex.DecodeString(tokenHash); err != nil || len(tokenHash) != 64 {
		return ErrNotFound
	}
	res := s.DB.WithContext(ctx).Where("token_hash = ?", tokenHash).Delete(&db.Invite{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// InviteUsable dice si la invitación sigue sirviendo a esta hora.
func InviteUsable(inv *db.Invite, now time.Time) bool {
	return inv.Uses < inv.MaxUses && (inv.ExpiresAt == nil || now.Before(*inv.ExpiresAt))
}

// CleanNickname normaliza y valida un apodo.
func CleanNickname(n string) (string, error) {
	n = strings.Join(strings.Fields(n), " ")
	if c := utf8.RuneCountInString(n); c < 2 || c > 24 {
		return "", ErrNicknameBad
	}
	for _, r := range n {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == ' ' || r == '.' || r == '-' || r == '_') {
			return "", ErrNicknameBad
		}
	}
	return n, nil
}

// displayNameTaken dice si algún usuario (real o invitado) ya usa ese nombre.
func (s *Store) displayNameTaken(tx *gorm.DB, name string) (bool, error) {
	var n int64
	err := tx.Model(&db.User{}).Where("display_name = ? OR username = ?", name, name).Count(&n).Error
	return n > 0, err
}

// JoinWithInvite usa la invitación y crea el invitado. Todo en una
// transacción: dos amigos no pueden gastar el último uso a la vez.
func (s *Store) JoinWithInvite(ctx context.Context, token, nickname string) (*db.User, error) {
	nick, err := CleanNickname(nickname)
	if err != nil {
		return nil, err
	}
	var user *db.User
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var inv db.Invite
		if err := tx.Where("token_hash = ?", hashToken(token)).First(&inv).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInviteInvalid
			}
			return err
		}
		now := s.now()
		if !InviteUsable(&inv, now) {
			return ErrInviteInvalid
		}
		taken, err := s.displayNameTaken(tx, nick)
		if err != nil {
			return err
		}
		if taken {
			return ErrNicknameTaken
		}
		suffix, err := randomToken()
		if err != nil {
			return err
		}
		u := &db.User{Username: GuestPrefix + suffix[:12], DisplayName: nick, Role: db.RoleGuest, CreatedAt: now}
		if err := tx.Create(u).Error; err != nil {
			return err
		}
		res := tx.Model(&db.Invite{}).Where("token_hash = ? AND uses = ?", inv.TokenHash, inv.Uses).Update("uses", inv.Uses+1)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrInviteInvalid
		}
		user = u
		return nil
	})
	return user, err
}

// ── gestión de usuarios (admin) ───────────────────────────────

// ListUsers devuelve todos los usuarios.
func (s *Store) ListUsers(ctx context.Context) ([]db.User, error) {
	var out []db.User
	err := s.DB.WithContext(ctx).Order("id").Find(&out).Error
	return out, err
}

// GetUser busca por id.
func (s *Store) GetUser(ctx context.Context, id int64) (*db.User, error) {
	var u db.User
	err := s.DB.WithContext(ctx).First(&u, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	return &u, err
}

// ErrLastAdmin evita quedarse sin admin activo.
var ErrLastAdmin = errors.New("tiene que quedar al menos un admin activo")

func (s *Store) activeAdmins(tx *gorm.DB) (int64, error) {
	var n int64
	err := tx.Model(&db.User{}).Where("role = ? AND disabled = ?", db.RoleAdmin, false).Count(&n).Error
	return n, err
}

// UserPatch son los cambios que puede hacer el admin.
type UserPatch struct {
	Disabled    *bool   `json:"disabled,omitempty"`
	Role        *string `json:"role,omitempty"`
	Password    *string `json:"password,omitempty"`
	DisplayName *string `json:"displayName,omitempty"`
}

// UpdateUser aplica un UserPatch. Desactivar o cambiar la contraseña cierra
// las sesiones del usuario.
func (s *Store) UpdateUser(ctx context.Context, id int64, p UserPatch) (*db.User, error) {
	var out *db.User
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var u db.User
		if err := tx.First(&u, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		upd := map[string]any{}
		killSessions := false
		wasActiveAdmin := u.Role == db.RoleAdmin && !u.Disabled
		if p.Role != nil {
			r := *p.Role
			if r != db.RoleAdmin && r != db.RolePlayer {
				return errors.New("rol inválido: admin o player")
			}
			if u.Role == db.RoleGuest {
				return errors.New("un invitado no puede cambiar de rol")
			}
			upd["role"], u.Role = r, r
		}
		if p.Disabled != nil {
			upd["disabled"], u.Disabled = *p.Disabled, *p.Disabled
			killSessions = killSessions || *p.Disabled
		}
		if p.DisplayName != nil {
			n, err := CleanNickname(*p.DisplayName)
			if err != nil {
				return err
			}
			var c int64
			tx.Model(&db.User{}).Where("(display_name = ? OR username = ?) AND id <> ?", n, n, id).Count(&c)
			if c > 0 {
				return ErrNicknameTaken
			}
			upd["display_name"], u.DisplayName = n, n
		}
		if p.Password != nil {
			if u.Role == db.RoleGuest {
				return errors.New("los invitados no tienen contraseña")
			}
			if len(*p.Password) < MinPasswordLen {
				return ErrWeakPassword
			}
			h, err := HashPassword(*p.Password)
			if err != nil {
				return err
			}
			upd["password_hash"] = h
			killSessions = true
		}
		if wasActiveAdmin && (u.Role != db.RoleAdmin || u.Disabled) {
			n, err := s.activeAdmins(tx)
			if err != nil {
				return err
			}
			if n <= 1 {
				return ErrLastAdmin
			}
		}
		if len(upd) > 0 {
			if err := tx.Model(&db.User{}).Where("id = ?", id).Updates(upd).Error; err != nil {
				return err
			}
		}
		if killSessions {
			if err := tx.Where("user_id = ?", id).Delete(&db.Session{}).Error; err != nil {
				return err
			}
		}
		out = &u
		return nil
	})
	return out, err
}

// DeleteUser borra un usuario (y sus sesiones, en cascada).
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var u db.User
		if err := tx.First(&u, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if u.Role == db.RoleAdmin && !u.Disabled {
			n, err := s.activeAdmins(tx)
			if err != nil {
				return err
			}
			if n <= 1 {
				return ErrLastAdmin
			}
		}
		return tx.Delete(&db.User{}, id).Error
	})
}
