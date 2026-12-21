package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/calli97/Boardgames-host/internal/config"
	"github.com/calli97/Boardgames-host/internal/netcheck"
	"github.com/calli97/Boardgames-host/internal/netinfo"
	"github.com/calli97/Boardgames-host/internal/testutil/pebble"
)

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func freePort(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// bgh start --https contra Pebble: consigue el certificado para la IP,
// atiende HTTPS y lo muestra en el cartel; el HTTP sigue andando.
func TestStartHTTPSPebble(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	var out bytes.Buffer
	httpAddr := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	if err := cmdInit(context.Background(), []string{"--config", cfg, "--data", filepath.Join(dir, "data"), "--admin", "ana",
		"--password-stdin", "--addr", httpAddr}, strings.NewReader("clave-de-prueba\n"), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	httpsPort := freePort(t)
	ca := pebble.Start(t, 1, httpsPort)
	root := filepath.Join(dir, "acme-root.pem")
	os.WriteFile(root, ca.ACMERootPEM, 0o600)
	t.Setenv("BGH_ACME_CA_ROOT", root)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdout := &syncBuf{}
	done := make(chan error, 1)
	go func() {
		done <- cmdStart(ctx, []string{"--config", cfg, "--no-netcheck", "--https", "--https-name", "127.0.0.1",
			"--https-addr", fmt.Sprintf("127.0.0.1:%d", httpsPort), "--acme-ca", ca.Directory}, stdout, io.Discard)
	}()
	deadline := time.Now().Add(30 * time.Second)
	for !strings.Contains(stdout.String(), "✔ certificado hasta") {
		if time.Now().After(deadline) {
			t.Fatalf("no salió el certificado; cartel:\n%s", stdout.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	cl := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: ca.IssuerRoots}}}
	res, err := cl.Get(fmt.Sprintf("https://127.0.0.1:%d/api/health", httpsPort))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(b), `"status":"ok"`) {
		t.Fatalf("%d %s", res.StatusCode, b)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no terminó")
	}
}

func TestAutoNames(t *testing.T) {
	ep := func(st netinfo.Status) *netinfo.Endpoint {
		return &netinfo.Endpoint{URL: "http://198.51.100.236:8080", Status: st}
	}
	cases := []struct {
		in   netinfo.Info
		want string
	}{
		{netinfo.Info{IPv4: ep(netinfo.StatusReachable), Verdict: netcheck.VerdictCGNAT}, "198.51.100.236"},
		{netinfo.Info{IPv4: ep(netinfo.StatusUnknown), Verdict: netcheck.VerdictNATUnknown}, "198.51.100.236"},
		{netinfo.Info{IPv4: ep(netinfo.StatusUnknown), Verdict: netcheck.VerdictNATPublic}, "198.51.100.236"},
		{netinfo.Info{IPv4: ep(netinfo.StatusUnknown), Verdict: netcheck.VerdictCGNAT}, ""},
		{netinfo.Info{IPv4: ep(netinfo.StatusUnreachable), Verdict: netcheck.VerdictNATPublic}, ""},
		{netinfo.Info{IPv6: &netinfo.Endpoint{URL: "http://[2800::1]:8080", Status: netinfo.StatusReachable}}, ""},
	}
	for i, c := range cases {
		if got := strings.Join(autoNames(c.in), ","); got != c.want {
			t.Errorf("caso %d: %q, quería %q", i, got, c.want)
		}
	}
}

func TestHTTPSResolve(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		args     []string
		cfg      *bool
		on       bool
		explicit bool
	}{
		{nil, nil, true, false},
		{[]string{"--no-https"}, nil, false, false},
		{nil, &no, false, false},
		{[]string{"--https"}, &no, true, true},
		{nil, &yes, true, true},
		{[]string{"--https-name", "1.2.3.4"}, nil, true, true},
	}
	for i, c := range cases {
		fs := newFlags("x", io.Discard)
		hf := addHTTPSFlags(fs, ":8443")
		fs.Parse(c.args)
		o, err := hf.resolve(config.Config{HTTPS: c.cfg}, ":8443", true)
		if err != nil {
			t.Fatal(err)
		}
		if (o != nil) != c.on || (o != nil && o.Explicit != c.explicit) {
			t.Errorf("caso %d: %+v", i, o)
		}
	}
}

func TestRedirectToHTTPS(t *testing.T) {
	h := &lazyHTTPS{}
	names := []string{"198.51.100.236"}
	h.names.Store(&names)
	h.status.Store(&netinfo.HTTPS{State: "ok", NotAfter: time.Now().Add(time.Hour)})
	cases := []struct{ method, url, upgrade, want string }{
		{"GET", "http://198.51.100.236:8080/sala?x=1", "", "https://198.51.100.236/sala?x=1"},
		{"GET", "http://192.168.0.100:8080/", "", ""},
		{"POST", "http://198.51.100.236:8080/", "", ""},
		{"GET", "http://198.51.100.236:8080/api/health", "", ""},
		{"GET", "http://198.51.100.236:8080/.well-known/acme-challenge/x", "", ""},
		{"GET", "http://198.51.100.236:8080/ws", "websocket", ""},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, c.url, nil)
		if c.upgrade != "" {
			r.Header.Set("Upgrade", c.upgrade)
		}
		if got := h.redirect(r); got != c.want {
			t.Errorf("%s %s: %q, quería %q", c.method, c.url, got, c.want)
		}
	}
	h.status.Store(&netinfo.HTTPS{State: "error"})
	if got := h.redirect(httptest.NewRequest("GET", "http://198.51.100.236:8080/", nil)); got != "" {
		t.Errorf("sin certificado no redirige: %q", got)
	}
}
