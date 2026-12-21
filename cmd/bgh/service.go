package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/calli97/Boardgames-host/internal/config"
	"github.com/calli97/Boardgames-host/internal/service"
)

// serviceEnv es lo que cmdService toma de la máquina; los tests lo cambian.
type serviceEnv struct {
	run    service.Runner
	euid   int
	user   func() (*user.User, error)
	binary func() (string, error)
}

var defaultServiceEnv = serviceEnv{
	run:  service.Systemctl,
	euid: os.Geteuid(),
	user: service.TargetUser,
	binary: func() (string, error) {
		p, err := os.Executable()
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(p)
	},
}

const serviceUsage = `Uso:
  bgh service install   [--system] [--no-start] [--config ARCHIVO] [--data CARPETA]
  bgh service uninstall [--system]
  bgh service status    [--system]

Sin --system escribe una unidad de usuario en ~/.config/systemd/user (no hace
falta sudo). Con --system escribe /etc/systemd/system/boardgames-host.service
que corre como tu usuario: hay que invocarlo con sudo.
`

func cmdService(args []string, stdout, stderr io.Writer, env serviceEnv) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, serviceUsage)
		if len(args) == 0 {
			return errors.New("falta install, uninstall o status")
		}
		return nil
	}
	sub := args[0]
	fs := newFlags("service "+sub, stderr)
	system := fs.Bool("system", false, "unidad de sistema (con sudo) en lugar de unidad de usuario")
	var noStart *bool
	var pf paths
	if sub == "install" {
		noStart = fs.Bool("no-start", false, "solo escribir la unidad, sin habilitarla ni arrancarla")
		pf = addPathFlags(fs)
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("argumento de más: %q", fs.Arg(0))
	}
	if !*system && env.euid == 0 {
		return errors.New("la unidad de usuario se instala sin sudo; para una unidad de sistema agregá --system")
	}
	u, err := env.user()
	if err != nil {
		return fmt.Errorf("no se pudo saber el usuario: %w", err)
	}
	m := &service.Manager{System: *system, UnitFile: service.UnitPath(*system, u.HomeDir), Run: env.run}
	scope := "--user "
	if *system {
		scope = ""
	}

	switch sub {
	case "install":
		if *system && env.euid != 0 {
			return errors.New("para --system corré `sudo bgh service install --system`")
		}
		bin, err := env.binary()
		if err != nil {
			return fmt.Errorf("no se encontró el ejecutable de bgh: %w", err)
		}
		if strings.HasPrefix(bin, os.TempDir()) || strings.Contains(bin, "go-build") {
			fmt.Fprintf(stderr, "ojo: bgh está en %s, que parece temporal; instalalo primero (install.sh)\n", bin)
		}
		cfgPath := *pf.configFlag
		if cfgPath == "" {
			cfgPath = os.Getenv("BGH_CONFIG")
		}
		if cfgPath == "" {
			cfgPath = configPathFor(u)
		}
		cfgPath, err = filepath.Abs(cfgPath)
		if err != nil {
			return err
		}
		if _, err := os.Stat(cfgPath); err != nil {
			return fmt.Errorf("no existe %s: corré `bgh init` primero (como %s, sin sudo)", cfgPath, u.Username)
		}
		data := *pf.dataFlag
		if data != "" {
			if data, err = filepath.Abs(data); err != nil {
				return err
			}
		}
		o := service.Options{System: *system, Binary: bin, Config: cfgPath, Data: data, User: u.Username}
		if *system {
			if g, err := user.LookupGroupId(u.Gid); err == nil {
				o.Group = g.Name
			}
		}
		if err := m.Install(service.Unit(o), !*noStart); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Unidad escrita en %s\n", m.UnitFile)
		if *noStart {
			fmt.Fprintf(stdout, "Para arrancarlo: systemctl %senable --now %s\n", scope, service.Name)
		} else {
			fmt.Fprintf(stdout, "Servicio habilitado y arrancado. Logs: journalctl %s-u %s -f\n", scope, service.Name)
		}
		if !*system {
			fmt.Fprintf(stdout, "Para que siga corriendo sin tu sesión abierta: sudo loginctl enable-linger %s\n", u.Username)
		}
		return nil
	case "uninstall":
		if *system && env.euid != 0 {
			return errors.New("para --system corré `sudo bgh service uninstall --system`")
		}
		if err := m.Uninstall(); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "Servicio frenado y unidad borrada (%s). Tus datos quedan como estaban.\n", m.UnitFile)
		return nil
	case "status":
		if _, err := os.Stat(m.UnitFile); errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(stdout, "No instalado (%s no existe). Instalalo con `bgh service install`.\n", m.UnitFile)
			return nil
		}
		out, running := m.Status()
		fmt.Fprintf(stdout, "Unidad: %s\n%s", m.UnitFile, out)
		if !running {
			return errors.New("el servicio no está corriendo")
		}
		return nil
	default:
		fmt.Fprint(stderr, serviceUsage)
		return fmt.Errorf("subcomando desconocido %q", sub)
	}
}

// configPathFor es el config por defecto del usuario u (con sudo, el que lo
// invocó, no root).
func configPathFor(u *user.User) string {
	if cur, err := user.Current(); err == nil && cur.Uid == u.Uid {
		return config.DefaultPath()
	}
	return filepath.Join(u.HomeDir, ".config", "boardgames-host", "config.toml")
}
