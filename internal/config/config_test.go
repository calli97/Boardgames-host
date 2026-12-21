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
	// Todos los campos tienen que sobrevivir a guardar y leer.
	off := false
	c = Config{Addr: ":9090", DataDir: c.DataDir, ProbeURL: "http://vps:7070", ProbeToken: "p",
		Relay: "vps:7000", RelayToken: "r", HTTPS: &off, HTTPSAddr: ":9443",
		HTTPSNames: []string{"1.2.3.4"}, ACMECA: "https://ca", ACMEEmail: "a@b.c"}
	for v, i := reflect.ValueOf(c), 0; i < v.NumField(); i++ {
		if v.Field(i).IsZero() {
			t.Fatalf("falta %s en este test", v.Type().Field(i).Name)
		}
	}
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
