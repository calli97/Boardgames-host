// Package service arma la unidad de systemd para correr bgh como servicio
// (D-19). No ejecuta sudo: con --system hay que invocar bgh con sudo.
package service

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

// Name es el nombre de la unidad (sin .service).
const Name = "boardgames-host"

// Options describe una instalación.
type Options struct {
	System bool   // unidad de sistema (/etc/systemd/system) en lugar de usuario
	Binary string // ruta absoluta a bgh
	Config string // ruta absoluta al config.toml
	Data   string // carpeta de datos, si no es la del config
	User   string // usuario que corre el servicio (solo System)
	Group  string // grupo (solo System)
}

// Unit devuelve el contenido del archivo .service.
func Unit(o Options) string {
	var b strings.Builder
	b.WriteString("# Generado por `bgh service install`. Se borra con `bgh service uninstall`.\n")
	b.WriteString("[Unit]\nDescription=BoardGames Host\n")
	b.WriteString("After=network-online.target\nWants=network-online.target\n\n")
	b.WriteString("[Service]\nType=simple\n")
	args := []string{o.Binary, "start", "--config", o.Config}
	if o.Data != "" {
		args = append(args, "--data", o.Data)
	}
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = quote(a)
	}
	fmt.Fprintf(&b, "ExecStart=%s\n", strings.Join(quoted, " "))
	b.WriteString("Restart=on-failure\nRestartSec=5\n")
	if o.System {
		fmt.Fprintf(&b, "User=%s\n", o.User)
		if o.Group != "" {
			fmt.Fprintf(&b, "Group=%s\n", o.Group)
		}
		// Permite escuchar en 80/443 sin ser root.
		b.WriteString("AmbientCapabilities=CAP_NET_BIND_SERVICE\n")
		b.WriteString("NoNewPrivileges=yes\nPrivateTmp=yes\nProtectSystem=full\n")
	}
	b.WriteString("\n[Install]\n")
	if o.System {
		b.WriteString("WantedBy=multi-user.target\n")
	} else {
		b.WriteString("WantedBy=default.target\n")
	}
	return b.String()
}

// quote escribe un argumento para ExecStart: entre comillas si hace falta.
func quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'\\$%;") {
		return s
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `$$`, `%`, `%%`)
	return `"` + r.Replace(s) + `"`
}

// UnitPath es dónde va el archivo según el tipo de unidad. userHome se usa
// para la unidad de usuario si XDG_CONFIG_HOME no está definido.
func UnitPath(system bool, userHome string) string {
	if system {
		return filepath.Join("/etc/systemd/system", Name+".service")
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		base = filepath.Join(userHome, ".config")
	}
	return filepath.Join(base, "systemd", "user", Name+".service")
}

// Runner corre systemctl. Se reemplaza en los tests.
type Runner func(args ...string) ([]byte, error)

// Systemctl corre el systemctl de la máquina.
func Systemctl(args ...string) ([]byte, error) {
	path, err := exec.LookPath("systemctl")
	if err != nil {
		return nil, errors.New("no se encontró systemctl: esta máquina no usa systemd")
	}
	return exec.Command(path, args...).CombinedOutput()
}

// TargetUser es el usuario dueño de los datos: con sudo, el que lo invocó.
func TargetUser() (*user.User, error) {
	if os.Geteuid() == 0 {
		if name := os.Getenv("SUDO_USER"); name != "" && name != "root" {
			return user.Lookup(name)
		}
	}
	return user.Current()
}

// Manager instala, desinstala y consulta la unidad.
type Manager struct {
	System   bool
	UnitFile string
	Run      Runner
}

func (m *Manager) ctl(args ...string) ([]byte, error) {
	if !m.System {
		args = append([]string{"--user"}, args...)
	}
	return m.Run(args...)
}

// Install escribe la unidad y, si start, la habilita y arranca.
func (m *Manager) Install(unit string, start bool) error {
	if err := os.MkdirAll(filepath.Dir(m.UnitFile), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(m.UnitFile, []byte(unit), 0o644); err != nil {
		if m.System && errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("no se pudo escribir %s: para --system corré `sudo bgh service install --system`", m.UnitFile)
		}
		return err
	}
	if out, err := m.ctl("daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %v: %s", err, out)
	}
	if !start {
		return nil
	}
	if out, err := m.ctl("enable", "--now", Name+".service"); err != nil {
		return fmt.Errorf("systemctl enable --now: %v: %s", err, out)
	}
	return nil
}

// Uninstall frena y deshabilita el servicio y borra la unidad.
func (m *Manager) Uninstall() error {
	if _, err := os.Stat(m.UnitFile); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no está instalado (%s no existe)", m.UnitFile)
	}
	// Si ya estaba frenado o deshabilitado, systemctl puede fallar: no importa.
	_, _ = m.ctl("disable", "--now", Name+".service")
	if err := os.Remove(m.UnitFile); err != nil {
		if m.System && errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("no se pudo borrar %s: corré `sudo bgh service uninstall --system`", m.UnitFile)
		}
		return err
	}
	if out, err := m.ctl("daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload: %v: %s", err, out)
	}
	return nil
}

// Status devuelve la salida de systemctl status (que da error si no corre).
func (m *Manager) Status() (string, bool) {
	out, err := m.ctl("status", "--no-pager", "--lines=5", Name+".service")
	return string(out), err == nil
}
