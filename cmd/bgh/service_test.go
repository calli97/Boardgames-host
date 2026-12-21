package main

import (
	"bytes"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

func testServiceEnv(t *testing.T, euid int) (serviceEnv, *[]string, string) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	var calls []string
	env := serviceEnv{
		run: func(args ...string) ([]byte, error) {
			calls = append(calls, strings.Join(args, " "))
			return nil, nil
		},
		euid: euid,
		user: func() (*user.User, error) {
			return &user.User{Username: "ana", HomeDir: home, Uid: "-1", Gid: "-1"}, nil
		},
		binary: func() (string, error) { return "/opt/bgh/bgh", nil },
	}
	return env, &calls, home
}

func TestServiceInstallUser(t *testing.T) {
	env, calls, home := testServiceEnv(t, 1000)
	var out, errb bytes.Buffer
	// Sin config: pide bgh init.
	if err := cmdService([]string{"install"}, &out, &errb, env); err == nil || !strings.Contains(err.Error(), "bgh init") {
		t.Fatalf("esperaba error de init, fue %v", err)
	}
	cfg := filepath.Join(home, "c.toml")
	os.WriteFile(cfg, []byte(""), 0o600)
	if err := cmdService([]string{"install", "--config", cfg}, &out, &errb, env); err != nil {
		t.Fatal(err)
	}
	unit, err := os.ReadFile(filepath.Join(home, ".config", "systemd", "user", "boardgames-host.service"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(unit), "ExecStart=/opt/bgh/bgh start --config "+cfg+"\n") {
		t.Errorf("unidad:\n%s", unit)
	}
	if strings.Join(*calls, "|") != "--user daemon-reload|--user enable --now boardgames-host.service" {
		t.Errorf("llamadas %v", *calls)
	}
	if !strings.Contains(out.String(), "enable-linger ana") {
		t.Errorf("salida:\n%s", out.String())
	}
	out.Reset()
	if err := cmdService([]string{"status"}, &out, &errb, env); err != nil {
		t.Fatal(err)
	}
	if err := cmdService([]string{"uninstall"}, &out, &errb, env); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	cmdService([]string{"status"}, &out, &errb, env)
	if !strings.Contains(out.String(), "No instalado") {
		t.Errorf("status después de desinstalar:\n%s", out.String())
	}
}

func TestServiceSudoRules(t *testing.T) {
	var out, errb bytes.Buffer
	env, calls, _ := testServiceEnv(t, 1000)
	if err := cmdService([]string{"install", "--system"}, &out, &errb, env); err == nil || !strings.Contains(err.Error(), "sudo bgh service install --system") {
		t.Errorf("sin root, --system debería pedir sudo: %v", err)
	}
	root, _, _ := testServiceEnv(t, 0)
	if err := cmdService([]string{"install"}, &out, &errb, root); err == nil || !strings.Contains(err.Error(), "sin sudo") {
		t.Errorf("con root y sin --system debería negarse: %v", err)
	}
	if len(*calls) != 0 {
		t.Errorf("no debería llamar a systemctl: %v", *calls)
	}
}
