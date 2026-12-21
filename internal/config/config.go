// Package config lee y escribe ~/.config/boardgames-host/config.toml. La
// contraseña del admin nunca va acá: solo su hash, en la base.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// Config es el contenido de config.toml.
type Config struct {
	Addr       string `toml:"addr"`                  // p. ej. ":8080"
	DataDir    string `toml:"data_dir"`              // base, juegos, logs
	ProbeURL   string `toml:"probe_url,omitempty"`   // `bgh probe` para la prueba de alcanzabilidad
	ProbeToken string `toml:"probe_token,omitempty"` // token de ese probe
	Relay      string `toml:"relay,omitempty"`       // host:puerto del túnel de un `bgh relay` (D-17)
	RelayToken string `toml:"relay_token,omitempty"` // token compartido con ese relay
	// HTTPS automático (D-10): activo salvo https = false.
	HTTPS      *bool    `toml:"https,omitempty"`
	HTTPSAddr  string   `toml:"https_addr,omitempty"`  // default ":8443"
	HTTPSNames []string `toml:"https_names,omitempty"` // IPs o dominios; vacío = la IP pública alcanzable
	ACMECA     string   `toml:"acme_ca,omitempty"`     // default Let's Encrypt
	ACMEEmail  string   `toml:"acme_email,omitempty"`
}

const appDir = "boardgames-host"

// DefaultPath es $XDG_CONFIG_HOME/boardgames-host/config.toml
// (~/.config/... si no está definida).
func DefaultPath() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, appDir, "config.toml")
}

// DefaultDataDir es $XDG_DATA_HOME/boardgames-host (~/.local/share/... si no está).
func DefaultDataDir() string {
	base := os.Getenv("XDG_DATA_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, appDir)
}

// Defaults devuelve la configuración por defecto.
func Defaults() Config {
	return Config{Addr: ":8080", DataDir: DefaultDataDir()}
}

// Load lee path. Si no existe devuelve los valores por defecto y found=false.
// Los campos vacíos del archivo toman el valor por defecto.
func Load(path string) (c Config, found bool, err error) {
	c = Defaults()
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, err
	}
	var f Config
	if _, err := toml.Decode(string(b), &f); err != nil {
		return c, true, fmt.Errorf("config %s: %w", path, err)
	}
	// Se parte de todo lo leído: así un campo nuevo de Config no se pierde.
	def := c
	c = f
	if c.Addr == "" {
		c.Addr = def.Addr
	}
	if c.DataDir == "" {
		c.DataDir = def.DataDir
	}
	return c, true, nil
}

// Save escribe la configuración (0600, puede tener el token del probe).
func Save(path string, c Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString("# Configuración de BoardGames Host (bgh). La contraseña del admin no se guarda acá.\n")
	if err := toml.NewEncoder(&buf).Encode(c); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
