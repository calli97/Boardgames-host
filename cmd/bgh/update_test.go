package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/calli97/Boardgames-host/internal/auth"
	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/service"
)

func script(ver string) []byte { return []byte("#!/bin/sh\necho 'bgh " + ver + " (hostApi 1)'\n") }

// rig es una máquina de mentira: un "bgh" instalado, un GitHub, un systemctl
// que al arrancar contesta /api/health con la versión del binario instalado.
type rig struct {
	t       *testing.T
	env     updateEnv
	bin     string
	data    string
	unit    string
	addr    string
	srv     *http.Server
	calls   []string
	broken  string // versión que no arranca
	badSum  bool
	onStart func(ver string)
}

func newRig(t *testing.T) *rig {
	cfgPath, dataDir := tmpEnv(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, data: dataDir, addr: l.Addr().String()}
	l.Close()
	if _, _, err := runCmd("clave-secreta\n", "init", "--admin", "nahuel", "--password-stdin", "--addr", r.addr); err != nil {
		t.Fatal(err)
	}
	home := os.Getenv("HOME")
	r.bin = filepath.Join(home, "bin", "bgh")
	os.MkdirAll(filepath.Dir(r.bin), 0o755)
	os.WriteFile(r.bin, script("v0.1.0"), 0o755)

	gh := http.NewServeMux()
	gh.HandleFunc("GET /repos/calli97/Boardgames-host/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"tag_name":"v0.2.0"}`)
	})
	gh.HandleFunc("GET /dl/v0.2.0/SHA256SUMS", func(w http.ResponseWriter, _ *http.Request) {
		s := sha256.Sum256(script("v0.2.0"))
		if r.badSum {
			s[0]++
		}
		fmt.Fprintf(w, "%x  bgh-linux-%s\n", s, runtime.GOARCH)
	})
	gh.HandleFunc("GET /dl/v0.2.0/bgh-linux-"+runtime.GOARCH, func(w http.ResponseWriter, _ *http.Request) { w.Write(script("v0.2.0")) })
	ghs := httptest.NewServer(gh)
	t.Cleanup(ghs.Close)
	t.Cleanup(r.stop)

	clock := time.Date(2026, 12, 21, 20, 0, 0, 0, time.UTC)
	r.env = updateEnv{
		serviceEnv: serviceEnv{
			run: r.systemctl, euid: 1000,
			user: func() (*user.User, error) {
				return &user.User{Username: "ana", HomeDir: home, Uid: fmt.Sprint(os.Getuid()), Gid: "-1"}, nil
			},
			binary: func() (string, error) { return filepath.EvalSymlinks(r.bin) },
		},
		current: "v0.1.0", api: ghs.URL, download: ghs.URL + "/dl", healthWait: time.Second,
		now: func() time.Time { clock = clock.Add(time.Minute); return clock },
	}
	r.unit = service.UnitPath(false, home)
	os.MkdirAll(filepath.Dir(r.unit), 0o755)
	os.WriteFile(r.unit, []byte(service.Unit(service.Options{Binary: r.bin, Config: cfgPath})), 0o644)
	return r
}

func (r *rig) stop() {
	if r.srv != nil {
		r.srv.Close()
		r.srv = nil
	}
}

func (r *rig) systemctl(args ...string) ([]byte, error) {
	verb := args[1]
	if verb != "is-active" {
		r.calls = append(r.calls, verb)
	}
	switch verb {
	case "is-active":
		if r.srv == nil {
			return nil, errors.New("inactive")
		}
	case "stop":
		r.stop()
	case "start":
		ver, err := binVersion(context.Background(), r.bin)
		if err != nil {
			return nil, err
		}
		if r.onStart != nil {
			r.onStart(ver)
		}
		if ver == r.broken {
			return nil, nil // systemd dice que arrancó, pero se cae
		}
		r.serve(ver)
	}
	return nil, nil
}

func (r *rig) serve(ver string) {
	l, err := net.Listen("tcp", r.addr)
	if err != nil {
		r.t.Error(err)
		return
	}
	r.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"status":"ok","version":%q}`, ver)
	})}
	go r.srv.Serve(l)
}

func (r *rig) update(stdin string, args ...string) (string, error) {
	r.calls = nil
	var out bytes.Buffer
	err := cmdUpdate(context.Background(), args, strings.NewReader(stdin), &out, &out, r.env)
	return out.String(), err
}

func (r *rig) wantVersion(v string) {
	r.t.Helper()
	if got, err := binVersion(context.Background(), r.bin); err != nil || got != v {
		r.t.Errorf("instalado %q (%v), quería %s", got, err, v)
	}
	if es, _ := filepath.Glob(filepath.Join(filepath.Dir(r.bin), ".bgh-*")); len(es) > 0 {
		r.t.Errorf("quedaron temporales: %v", es)
	}
}

func (r *rig) addUser(name string) {
	r.t.Helper()
	g, err := db.Open(context.Background(), r.data)
	if err != nil {
		r.t.Fatal(err)
	}
	defer db.Close(g)
	if _, err := auth.NewStore(g).CreateUser(context.Background(), name, "clave-larga", db.RolePlayer); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) hasUser(name string) bool {
	r.t.Helper()
	g, err := db.Open(context.Background(), r.data)
	if err != nil {
		r.t.Fatal(err)
	}
	defer db.Close(g)
	_, err = auth.NewStore(g).FindUser(context.Background(), name)
	return err == nil
}

func (r *rig) backups() int {
	return len((&updater{dataDir: r.data}).backups())
}

func TestUpdateAndRollback(t *testing.T) {
	r := newRig(t)
	r.serve("v0.1.0")
	if out, err := r.update("", "--check"); err != nil || !strings.Contains(out, "v0.2.0") || len(r.calls) != 0 {
		t.Fatalf("check: %q %v", out, err)
	}
	if out, err := r.update("n\n"); err != nil || !strings.Contains(out, "No se cambió nada") {
		t.Fatalf("decir que no: %q %v", out, err)
	}
	r.wantVersion("v0.1.0")
	if _, err := r.update(""); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("sin terminal: %v", err)
	}
	out, err := r.update("s\n")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Join(r.calls, " ") != "stop start" {
		t.Errorf("systemctl: %v", r.calls)
	}
	r.wantVersion("v0.2.0")
	if r.backups() != 1 {
		t.Errorf("backups: %d", r.backups())
	}

	// Volver atrás recupera el binario y la base; repetirlo lo deshace.
	r.env.current = "v0.2.0"
	if out, err := r.update(""); err != nil || !strings.Contains(out, "Ya tenés") {
		t.Fatalf("al día: %q %v", out, err)
	}
	r.addUser("nueva")
	if out, err := r.update("", "--rollback", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	r.wantVersion("v0.1.0")
	if r.hasUser("nueva") || !r.hasUser("nahuel") {
		t.Error("la base tenía que volver al backup")
	}
	if _, err := r.update("", "--rollback", "--yes"); err != nil {
		t.Fatal(err)
	}
	r.wantVersion("v0.2.0")
	if !r.hasUser("nueva") {
		t.Error("deshacer la vuelta atrás tenía que recuperar la base")
	}
}

func TestUpdateFailureRestores(t *testing.T) {
	r := newRig(t)
	r.serve("v0.1.0")
	r.broken = "v0.2.0"
	r.onStart = func(ver string) {
		if ver == "v0.2.0" {
			r.addUser("intruso") // la versión rota llegó a tocar la base
		}
	}
	_, err := r.update("", "--yes")
	if err == nil || !strings.Contains(err.Error(), "Se volvió a v0.1.0") {
		t.Fatalf("esperaba volver atrás: %v", err)
	}
	r.wantVersion("v0.1.0")
	if r.srv == nil {
		t.Error("el host viejo tiene que quedar corriendo")
	}
	if r.hasUser("intruso") {
		t.Error("la base tenía que quedar como antes")
	}
	if r.backups() != 0 {
		t.Error("el backup de un intento fallido no sirve para --rollback")
	}

	r.badSum = true
	if _, err := r.update("", "--yes"); err == nil || !strings.Contains(err.Error(), "SHA-256") || len(r.calls) != 0 {
		t.Fatalf("suma mala: %v %v", err, r.calls)
	}
	r.wantVersion("v0.1.0")
}

func TestUpdateWithoutService(t *testing.T) {
	r := newRig(t)
	os.Remove(r.unit)
	r.serve("v0.1.0") // `bgh start` en otra terminal
	if _, err := r.update("", "--yes"); err == nil || !strings.Contains(err.Error(), "no maneja el servicio") {
		t.Fatalf("host suelto corriendo: %v", err)
	}
	r.stop()
	out, err := r.update("", "--yes")
	if err != nil || !strings.Contains(out, "no estaba corriendo") || len(r.calls) != 0 {
		t.Fatalf("%q %v %v", out, err, r.calls)
	}
	r.wantVersion("v0.2.0")
	if r.backups() != 1 {
		t.Error("falta el backup")
	}
}

func TestUpdateRefusals(t *testing.T) {
	r := newRig(t)
	r.env.current = "v0.3.0"
	if _, err := r.update("", "--version", "v0.2.0"); err == nil || !strings.Contains(err.Error(), "--rollback") {
		t.Errorf("más vieja: %v", err)
	}
	if _, err := r.update("", "--version", "../../x"); err == nil || !strings.Contains(err.Error(), "inválida") {
		t.Errorf("versión rara: %v", err)
	}
	r.env.current = "v0.1.0"
	if _, err := r.update("", "--rollback", "--yes"); err == nil || !strings.Contains(err.Error(), "no hay backups") {
		t.Errorf("sin backups: %v", err)
	}
	os.WriteFile(r.unit, []byte(service.Unit(service.Options{Binary: "/otro/bgh", Config: "/x"})), 0o644)
	if _, err := r.update("", "--yes"); err == nil || !strings.Contains(err.Error(), "/otro/bgh update") {
		t.Errorf("otro binario: %v", err)
	}
	r.env.inContainer = true
	if _, err := r.update("", "--yes"); err == nil || !strings.Contains(err.Error(), "docker compose pull") {
		t.Errorf("docker: %v", err)
	}
}
