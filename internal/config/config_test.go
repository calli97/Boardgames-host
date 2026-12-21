package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadSave(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	p := filepath.Join(dir, "cfg", "config.toml")
	c, found, err := Load(p)
	if err != nil || found || c.Addr != ":8080" || c.DataDir != filepath.Join(dir, "data", "boardgames-host") {
		t.Fatalf("defaults: %+v %v %v", c, found, err)
	}
	c.Addr, c.ProbeURL = ":9090", "http://vps:7070"
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("permisos %v", st.Mode().Perm())
	}
	b, _ := os.ReadFile(p)
	if strings.Contains(strings.ToLower(string(b)), "password") {
		t.Errorf("no debería mencionar password:\n%s", b)
	}
	got, found, err := Load(p)
	if err != nil || !found || !reflect.DeepEqual(got, c) {
		t.Fatalf("got %+v %v %v", got, found, err)
	}
	if err := os.WriteFile(p, []byte("addr = \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(p); err == nil {
		t.Error("TOML inválido debería fallar")
	}
}
