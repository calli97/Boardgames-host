package service

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUnitUser(t *testing.T) {
	u := Unit(Options{Binary: "/home/ana/.local/bin/bgh", Config: "/home/ana/.config/boardgames-host/config.toml"})
	for _, want := range []string{
		"ExecStart=/home/ana/.local/bin/bgh start --config /home/ana/.config/boardgames-host/config.toml\n",
		"Restart=on-failure", "WantedBy=default.target",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("falta %q en:\n%s", want, u)
		}
	}
	if strings.Contains(u, "User=") || strings.Contains(u, "CAP_NET_BIND_SERVICE") {
		t.Errorf("la unidad de usuario no lleva User= ni capacidades:\n%s", u)
	}
}

func TestUnitSystemAndQuoting(t *testing.T) {
	u := Unit(Options{System: true, Binary: "/usr/local/bin/bgh", Config: "/home/ana/mis cosas/c.toml", Data: "/srv/bg$x", User: "ana", Group: "ana"})
	for _, want := range []string{
		`ExecStart=/usr/local/bin/bgh start --config "/home/ana/mis cosas/c.toml" --data "/srv/bg$$x"`,
		"User=ana\nGroup=ana\n", "AmbientCapabilities=CAP_NET_BIND_SERVICE", "WantedBy=multi-user.target",
	} {
		if !strings.Contains(u, want) {
			t.Errorf("falta %q en:\n%s", want, u)
		}
	}
}

func TestUnitPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	if got := UnitPath(false, "/home/ana"); got != "/home/ana/.config/systemd/user/boardgames-host.service" {
		t.Error(got)
	}
	t.Setenv("XDG_CONFIG_HOME", "/x")
	if got := UnitPath(false, "/home/ana"); got != "/x/systemd/user/boardgames-host.service" {
		t.Error(got)
	}
	if got := UnitPath(true, "/home/ana"); got != "/etc/systemd/system/boardgames-host.service" {
		t.Error(got)
	}
}

func TestManager(t *testing.T) {
	var calls []string
	run := func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return []byte("ok"), nil
	}
	f := filepath.Join(t.TempDir(), "systemd", "user", Name+".service")
	m := &Manager{UnitFile: f, Run: run}
	if err := m.Install("[Unit]\n", true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f); string(b) != "[Unit]\n" {
		t.Errorf("contenido %q", b)
	}
	if _, ok := m.Status(); !ok {
		t.Error("status")
	}
	if err := m.Uninstall(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Error("la unidad sigue ahí")
	}
	want := []string{
		"--user daemon-reload", "--user enable --now boardgames-host.service",
		"--user status --no-pager --lines=5 boardgames-host.service",
		"--user disable --now boardgames-host.service", "--user daemon-reload",
	}
	if strings.Join(calls, "|") != strings.Join(want, "|") {
		t.Errorf("llamadas:\n%v\nquería:\n%v", calls, want)
	}
	if err := m.Uninstall(); err == nil {
		t.Error("desinstalar dos veces debería fallar")
	}
}

func TestParseExecRoundTrip(t *testing.T) {
	for _, o := range []Options{
		{Binary: "/usr/local/bin/bgh", Config: "/home/a/c.toml"},
		{Binary: "/home/a b/bgh", Config: `/x/"50%" $HOME\c.toml`, Data: "/d/con espacio"},
	} {
		want := []string{o.Binary, "start", "--config", o.Config}
		if o.Data != "" {
			want = append(want, "--data", o.Data)
		}
		if got := ParseExec(Unit(o)); !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if ParseExec("[Unit]\n") != nil {
		t.Error("sin ExecStart")
	}
}
