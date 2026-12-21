package db

import (
	"context"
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
