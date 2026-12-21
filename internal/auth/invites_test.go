package auth

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/calli97/Boardgames-host/internal/db"
)

func TestInvitesAndGuests(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	admin, _ := s.CreateUser(ctx, "nahuel", "12345678", db.RoleAdmin)

	if _, _, err := s.CreateInvite(ctx, admin.ID, 0, 1); err == nil {
		t.Fatal("ttl 0")
	}
	if _, _, err := s.CreateInvite(ctx, admin.ID, time.Hour, 0); err == nil {
		t.Fatal("0 usos")
	}
	tok, inv, err := s.CreateInvite(ctx, admin.ID, 2*time.Hour, 2)
	if err != nil {
		t.Fatal(err)
	}
	if inv.TokenHash == tok || inv.TokenHash != hashToken(tok) {
		t.Fatal("solo el hash del token")
	}

	g1, err := s.JoinWithInvite(ctx, tok, "  Pepe   Grillo ")
	if err != nil {
		t.Fatal(err)
	}
	if g1.Role != db.RoleGuest || g1.DisplayName != "Pepe Grillo" || !strings.HasPrefix(g1.Username, GuestPrefix) || g1.PasswordHash != "" {
		t.Fatalf("invitado: %+v", g1)
	}
	if _, err := s.JoinWithInvite(ctx, tok, "pepe grillo"); err != ErrNicknameTaken {
		t.Fatalf("apodo repetido: %v", err)
	}
	if _, err := s.JoinWithInvite(ctx, tok, "Nahuel"); err != ErrNicknameTaken {
		t.Fatalf("apodo igual a un usuario real: %v", err)
	}
	if _, err := s.JoinWithInvite(ctx, tok, "x"); err != ErrNicknameBad {
		t.Fatalf("apodo corto: %v", err)
	}
	if _, err := s.JoinWithInvite(ctx, tok, "<script>"); err != ErrNicknameBad {
		t.Fatalf("apodo con símbolos: %v", err)
	}
	if _, err := s.JoinWithInvite(ctx, tok, "Ana"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinWithInvite(ctx, tok, "Beto"); err != ErrInviteInvalid {
		t.Fatalf("agotada: %v", err)
	}
	if _, err := s.JoinWithInvite(ctx, "no-existe", "Beto"); err != ErrInviteInvalid {
		t.Fatalf("inexistente: %v", err)
	}
	// Vencida.
	tok2, inv2, _ := s.CreateInvite(ctx, admin.ID, time.Hour, 5)
	now = now.Add(time.Hour)
	if _, err := s.JoinWithInvite(ctx, tok2, "Beto"); err != ErrInviteInvalid {
		t.Fatalf("vencida: %v", err)
	}
	// Un invitado no puede entrar con contraseña vacía.
	if _, err := s.Authenticate(ctx, g1.Username, ""); err != ErrBadCredentials {
		t.Fatalf("invitado con login: %v", err)
	}
	// Un usuario real no puede tomar el nombre de un invitado.
	if _, err := s.CreateUser(ctx, "Ana", "12345678", db.RolePlayer); err != ErrUserExists {
		t.Fatalf("usuario con nombre de invitado: %v", err)
	}
	if err := s.RevokeInvite(ctx, inv2.TokenHash); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeInvite(ctx, inv2.TokenHash); err != ErrNotFound {
		t.Fatalf("revocar dos veces: %v", err)
	}
}

func TestUpdateDeleteUsers(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	a, _ := s.CreateUser(ctx, "nahuel", "12345678", db.RoleAdmin)
	p, _ := s.CreateUser(ctx, "amigo", "12345678", db.RolePlayer)
	tok, _, _ := s.CreateSession(ctx, p.ID)

	yes, no := true, false
	if _, err := s.UpdateUser(ctx, a.ID, UserPatch{Disabled: &yes}); err != ErrLastAdmin {
		t.Fatalf("desactivar el último admin: %v", err)
	}
	player := db.RolePlayer
	if _, err := s.UpdateUser(ctx, a.ID, UserPatch{Role: &player}); err != ErrLastAdmin {
		t.Fatalf("degradar el último admin: %v", err)
	}
	if err := s.DeleteUser(ctx, a.ID); err != ErrLastAdmin {
		t.Fatalf("borrar el último admin: %v", err)
	}
	if _, err := s.UpdateUser(ctx, p.ID, UserPatch{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LookupSession(ctx, tok); err != ErrNoSession {
		t.Fatal("desactivar cierra sesiones")
	}
	if _, err := s.UpdateUser(ctx, p.ID, UserPatch{Disabled: &no}); err != nil {
		t.Fatal(err)
	}
	bad := "root"
	if _, err := s.UpdateUser(ctx, p.ID, UserPatch{Role: &bad}); err == nil {
		t.Fatal("rol inválido")
	}
	admin := db.RoleAdmin
	if _, err := s.UpdateUser(ctx, p.ID, UserPatch{Role: &admin}); err != nil {
		t.Fatal(err)
	}
	// Ahora hay dos admins: se puede degradar a uno.
	if _, err := s.UpdateUser(ctx, a.ID, UserPatch{Role: &player}); err != nil {
		t.Fatal(err)
	}
	pw := "nueva-clave"
	if _, err := s.UpdateUser(ctx, p.ID, UserPatch{Password: &pw}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, "amigo", pw); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, a.ID); err != ErrNotFound {
		t.Fatalf("borrar dos veces: %v", err)
	}
}
