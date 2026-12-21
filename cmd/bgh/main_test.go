package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/calli97/Boardgames-host/internal/auth"
	"github.com/calli97/Boardgames-host/internal/config"
	"github.com/calli97/Boardgames-host/internal/db"
)

func init() {
	auth.DefaultParams = auth.Params{Memory: 8 * 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
}

// tmpEnv aísla config y datos en carpetas temporales: los tests nunca tocan
// las rutas reales del usuario.
func tmpEnv(t *testing.T) (cfgPath, dataDir string) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "share"))
	t.Setenv("BGH_CONFIG", "")
	t.Setenv("BGH_DATA", "")
	return filepath.Join(dir, "config", "boardgames-host", "config.toml"), filepath.Join(dir, "share", "boardgames-host")
}

func runCmd(stdin string, args ...string) (string, string, error) {
	var out, errb bytes.Buffer
	err := run(args, strings.NewReader(stdin), &out, &errb)
	return out.String(), errb.String(), err
}

func TestInitNonInteractive(t *testing.T) {
	cfgPath, dataDir := tmpEnv(t)
	out, _, err := runCmd("clave-secreta\n", "init", "--admin", "nahuel", "--password-stdin", "--addr", "9090")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Admin:  nahuel") || !strings.Contains(out, ":9090") {
		t.Fatalf("salida: %s", out)
	}
	c, found, err := config.Load(cfgPath)
	if err != nil || !found || c.Addr != ":9090" || c.DataDir != dataDir {
		t.Fatalf("config: %+v %v %v", c, found, err)
	}
	raw, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(raw), "clave-secreta") {
		t.Fatal("la contraseña no puede quedar en el config")
	}
	g, err := db.Open(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	st := auth.NewStore(g)
	if u, err := st.Authenticate(context.Background(), "nahuel", "clave-secreta"); err != nil || u.Role != db.RoleAdmin {
		t.Fatalf("admin: %+v %v", u, err)
	}
	db.Close(g)

	// Segunda vez sin --force: no pisa el admin.
	if _, _, err := runCmd("otra-clave-x\n", "init", "--admin", "otro", "--password-stdin"); err == nil || !strings.Contains(err.Error(), "ya hay un admin") {
		t.Fatalf("debería negarse: %v", err)
	}
	// Con --force cambia la contraseña del mismo usuario.
	if _, _, err := runCmd("otra-clave-x\n", "init", "--admin", "nahuel", "--password-stdin", "--force"); err != nil {
		t.Fatal(err)
	}
	g, _ = db.Open(context.Background(), dataDir)
	defer db.Close(g)
	if _, err := auth.NewStore(g).Authenticate(context.Background(), "nahuel", "otra-clave-x"); err != nil {
		t.Fatalf("después de --force: %v", err)
	}
	// El puerto quedó del config anterior.
	if c, _, _ := config.Load(cfgPath); c.Addr != ":9090" {
		t.Fatalf("addr: %s", c.Addr)
	}
}

func TestInitValidation(t *testing.T) {
	tmpEnv(t)
	if _, _, err := runCmd("corta\n", "init", "--admin", "nahuel", "--password-stdin"); err != auth.ErrWeakPassword {
		t.Fatalf("contraseña corta: %v", err)
	}
	if _, _, err := runCmd("clave-larga\n", "init", "--admin", "con espacio", "--password-stdin"); err == nil {
		t.Fatal("usuario inválido")
	}
	if _, _, err := runCmd("", "init", "--admin", "nahuel"); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("sin terminal ni --password-stdin: %v", err)
	}
	if _, _, err := runCmd("clave-larga\n", "init", "--admin", "nahuel", "--password-stdin", "--addr", "99999"); err == nil {
		t.Fatal("puerto inválido")
	}
}

func TestResetPasswordAndStartNeedsInit(t *testing.T) {
	_, dataDir := tmpEnv(t)
	if _, _, err := runCmd("", "start", "--no-netcheck"); err == nil || !strings.Contains(err.Error(), "bgh init") {
		t.Fatalf("start sin init: %v", err)
	}
	if _, _, err := runCmd("clave-secreta\n", "init", "--admin", "nahuel", "--password-stdin"); err != nil {
		t.Fatal(err)
	}
	out, _, err := runCmd("nueva-clave-1\n", "admin", "reset-password", "nahuel", "--password-stdin")
	if err != nil || !strings.Contains(out, "cambiada") {
		t.Fatalf("reset: %q %v", out, err)
	}
	g, _ := db.Open(context.Background(), dataDir)
	defer db.Close(g)
	if _, err := auth.NewStore(g).Authenticate(context.Background(), "nahuel", "nueva-clave-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runCmd("x\n", "admin", "reset-password", "nadie", "--password-stdin"); err == nil {
		t.Fatal("usuario inexistente")
	}
	if _, _, err := runCmd("", "admin"); err == nil {
		t.Fatal("falta subcomando")
	}
}

func TestNormalizeAddr(t *testing.T) {
	for in, want := range map[string]string{"8080": ":8080", ":9000": ":9000", "127.0.0.1:18080": "127.0.0.1:18080", "[::]:8080": "[::]:8080"} {
		if got, err := normalizeAddr(in); err != nil || got != want {
			t.Errorf("%s → %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "abc", ":0", ":70000"} {
		if _, err := normalizeAddr(bad); err == nil {
			t.Errorf("%q debería fallar", bad)
		}
	}
}
