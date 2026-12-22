package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenMigratesAndReopens(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "datos")
	ctx := context.Background()
	g, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{"users", "sessions", "invites", "settings", "goose_db_version"} {
		if !g.Migrator().HasTable(tbl) {
			t.Errorf("falta la tabla %s", tbl)
		}
	}
	u := User{Username: "Nahuel", Role: RoleAdmin, CreatedAt: time.Now()}
	if err := g.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	// username único sin distinguir mayúsculas.
	if err := g.Create(&User{Username: "nahuel", Role: RolePlayer, CreatedAt: time.Now()}).Error; err == nil {
		t.Error("debería rechazar un username repetido con otras mayúsculas")
	}
	var got User
	if err := g.Where("username = ?", "NAHUEL").First(&got).Error; err != nil || got.ID != u.ID {
		t.Errorf("búsqueda sin mayúsculas: %+v %v", got, err)
	}
	if err := g.Create(&User{Username: "x", Role: "root", CreatedAt: time.Now()}).Error; err == nil {
		t.Error("el rol tiene que ser admin o player")
	}
	// Las sesiones se borran con el usuario (foreign_keys activas).
	if err := g.Create(&Session{TokenHash: "h", UserID: u.ID, CreatedAt: time.Now(), ExpiresAt: time.Now(), LastSeenAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Delete(&User{}, u.ID).Error; err != nil {
		t.Fatal(err)
	}
	var n int64
	g.Model(&Session{}).Count(&n)
	if n != 0 {
		t.Errorf("ON DELETE CASCADE: quedan %d sesiones", n)
	}
	if err := Close(g); err != nil {
		t.Fatal(err)
	}
	// Reabrir: las migraciones ya aplicadas no fallan.
	g2, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer Close(g2)
}

func TestMigrationGuestsKeepsData(t *testing.T) {
	// Base en la versión 1 con un usuario y una sesión; al migrar a la 2 no
	// se pierde nada (en especial, la sesión no se borra en cascada).
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "v1.db")
	g, err := openNoMigrate(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrateTo(ctx, g, 1); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := g.Exec(`INSERT INTO users (username, display_name, password_hash, role, created_at) VALUES ('nahuel', '', 'h', 'admin', ?)`, now).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Exec(`INSERT INTO sessions (token_hash, user_id, created_at, expires_at, last_seen_at) VALUES ('t', 1, ?, ?, ?)`, now, now, now).Error; err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, g); err != nil {
		t.Fatal(err)
	}
	var u User
	if err := g.First(&u, 1).Error; err != nil || u.DisplayName != "nahuel" {
		t.Fatalf("usuario migrado: %+v %v", u, err)
	}
	var n int64
	g.Model(&Session{}).Count(&n)
	if n != 1 {
		t.Fatalf("sesiones después de migrar: %d", n)
	}
	if err := g.Create(&User{Username: "guest:1", DisplayName: "Pepe", Role: RoleGuest, CreatedAt: now}).Error; err != nil {
		t.Fatalf("rol guest: %v", err)
	}
	if err := g.Create(&User{Username: "guest:2", DisplayName: "pepe", Role: RoleGuest, CreatedAt: now}).Error; err == nil {
		t.Fatal("display_name repetido debería fallar")
	}
	var fk int
	g.Raw("PRAGMA foreign_keys").Scan(&fk)
	if fk != 1 {
		t.Fatal("las foreign keys tienen que quedar activas")
	}
	Close(g)
}

func TestNewerDatabaseAndBackup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	g, err := Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Create(&User{Username: "nahuel", DisplayName: "nahuel", Role: RoleAdmin, CreatedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	// Con la base abierta (datos todavía en el WAL) la copia sale completa.
	bdir := t.TempDir()
	if err := Backup(ctx, dir, filepath.Join(bdir, FileName)); err != nil {
		t.Fatal(err)
	}
	b, err := Open(ctx, bdir)
	if err != nil {
		t.Fatal(err)
	}
	var u User
	if err := b.First(&u).Error; err != nil || u.Username != "nahuel" {
		t.Fatalf("copia: %+v %v", u, err)
	}
	Close(b)
	if on, err := HasActiveMatch(ctx, dir); err != nil || on {
		t.Fatalf("sin partidas: %v %v", on, err)
	}
	// Una partida en la sala cuenta como en curso; una guardada para otro día, no.
	m := &Match{RNGState: []byte{1}, Phase: MatchPlaying}
	if err := g.Create(m).Error; err != nil {
		t.Fatal(err)
	}
	if on, err := HasActiveMatch(ctx, dir); err != nil || !on {
		t.Fatalf("en curso: %v %v", on, err)
	}
	g.Model(m).Update("parked", true)
	if on, err := HasActiveMatch(ctx, dir); err != nil || on {
		t.Fatalf("guardada: %v %v", on, err)
	}
	// Una migración que este binario no conoce: no se abre.
	if err := g.Exec("INSERT INTO goose_db_version (version_id, is_applied) VALUES (9999, 1)").Error; err != nil {
		t.Fatal(err)
	}
	Close(g)
	if _, err := Open(ctx, dir); !errors.Is(err, ErrNewer) {
		t.Fatalf("base más nueva: %v", err)
	}
}
