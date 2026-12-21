package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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
