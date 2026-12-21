package auth

import (
	"context"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/calli97/Boardgames-host/internal/db"
)

func init() {
	// En tests, argon2 liviano para que corran rápido.
	DefaultParams = Params{Memory: 8 * 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
}

func newStore(t *testing.T) *Store {
	t.Helper()
	g, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(g) })
	return NewStore(g)
}

func TestPasswordHashVerify(t *testing.T) {
	h, err := HashPassword("correcto caballo")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=8192,t=1,p=1$") {
		t.Fatalf("formato PHC: %s", h)
	}
	if !VerifyPassword("correcto caballo", h) || VerifyPassword("incorrecto", h) {
		t.Fatal("verificación")
	}
	h2, _ := HashPassword("correcto caballo")
	if h == h2 {
		t.Fatal("la sal tiene que ser aleatoria")
	}
	// Un hash con los parámetros de producción también se verifica.
	ph, _ := hashWith("x", Params{Memory: 64 * 1024, Time: 3, Threads: 2, SaltLen: 16, KeyLen: 32})
	if !VerifyPassword("x", ph) {
		t.Fatal("parámetros leídos del hash")
	}
	for _, bad := range []string{"", "$argon2i$v=19$m=1,t=1,p=1$a$b", "$argon2id$v=19$m=x$a$b", "texto"} {
		if VerifyPassword("x", bad) {
			t.Errorf("hash malo aceptado: %q", bad)
		}
	}
}

func TestUsersAndSessions(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }

	if _, err := s.FirstAdmin(ctx); err != ErrNotFound {
		t.Fatalf("sin admin: %v", err)
	}
	if _, err := s.CreateUser(ctx, "nahuel", "corta", db.RoleAdmin); err != ErrWeakPassword {
		t.Fatalf("contraseña corta: %v", err)
	}
	if _, err := s.CreateUser(ctx, "con espacio", "12345678", db.RoleAdmin); err == nil {
		t.Fatal("usuario inválido aceptado")
	}
	u, err := s.CreateUser(ctx, "Nahuel", "12345678", db.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(ctx, "nahuel", "12345678", db.RolePlayer); err != ErrUserExists {
		t.Fatalf("repetido: %v", err)
	}
	if a, err := s.FirstAdmin(ctx); err != nil || a.ID != u.ID {
		t.Fatalf("FirstAdmin: %+v %v", a, err)
	}
	if _, err := s.Authenticate(ctx, "NAHUEL", "12345678"); err != nil {
		t.Fatalf("login sin mayúsculas: %v", err)
	}
	if _, err := s.Authenticate(ctx, "nahuel", "mala"); err != ErrBadCredentials {
		t.Fatalf("mala: %v", err)
	}
	if _, err := s.Authenticate(ctx, "nadie", "12345678"); err != ErrBadCredentials {
		t.Fatalf("inexistente: %v", err)
	}

	tok, exp, err := s.CreateSession(ctx, u.ID)
	if err != nil || len(tok) < 40 || !exp.Equal(now.Add(SessionTTL)) {
		t.Fatalf("sesión: %q %v %v", tok, exp, err)
	}
	var stored db.Session
	s.DB.First(&stored)
	if stored.TokenHash == tok || stored.TokenHash != hashToken(tok) {
		t.Fatal("solo se guarda el hash del token")
	}
	if got, err := s.LookupSession(ctx, tok); err != nil || got.ID != u.ID {
		t.Fatalf("lookup: %v", err)
	}
	if _, err := s.LookupSession(ctx, "otro"); err != ErrNoSession {
		t.Fatalf("token malo: %v", err)
	}
	// Vencida.
	now = now.Add(SessionTTL + time.Second)
	if _, err := s.LookupSession(ctx, tok); err != ErrNoSession {
		t.Fatalf("vencida: %v", err)
	}
	// Cambiar contraseña cierra las sesiones.
	tok2, _, _ := s.CreateSession(ctx, u.ID)
	if err := s.SetPassword(ctx, "nahuel", "nueva-clave"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LookupSession(ctx, tok2); err != ErrNoSession {
		t.Fatalf("después de cambiar la contraseña: %v", err)
	}
	if _, err := s.Authenticate(ctx, "nahuel", "nueva-clave"); err != nil {
		t.Fatal(err)
	}
	// Desactivado: no entra.
	s.DB.Model(&db.User{}).Where("id = ?", u.ID).Update("disabled", true)
	if _, err := s.Authenticate(ctx, "nahuel", "nueva-clave"); err != ErrBadCredentials {
		t.Fatalf("desactivado: %v", err)
	}
}

func TestLimiter(t *testing.T) {
	now := time.Unix(0, 0)
	l := &Limiter{Max: 3, Window: time.Minute, Now: func() time.Time { return now }}
	ip := netip.MustParseAddr("203.0.113.7")
	other := netip.MustParseAddr("203.0.113.8")
	for range 3 {
		if ok, _ := l.Allow(ip); !ok {
			t.Fatal("todavía debería dejar")
		}
		l.Fail(ip)
		now = now.Add(10 * time.Second)
	}
	ok, wait := l.Allow(ip)
	if ok || wait != 30*time.Second {
		t.Fatalf("bloqueo: %v %v", ok, wait)
	}
	if ok, _ := l.Allow(other); !ok {
		t.Fatal("otra IP no se bloquea")
	}
	now = now.Add(31 * time.Second)
	if ok, _ := l.Allow(ip); !ok {
		t.Fatal("después de la ventana vuelve a dejar")
	}
	l.Fail(ip)
	l.Reset(ip)
	if ok, _ := l.Allow(ip); !ok {
		t.Fatal("reset")
	}
}
