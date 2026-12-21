package tlsauto

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/calli97/Boardgames-host/internal/testutil/pebble"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func listen(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln, ln.Addr().(*net.TCPAddr).Port
}

func waitState(t *testing.T, m *Manager, want string) Status {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if st := m.Status(); st.State == want {
			return st
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("estado %+v, esperaba %q", m.Status(), want)
	return Status{}
}

// Certificado para una IP con TLS-ALPN-01 (y HTTP-01 si httpOn), contra
// Pebble: tiene que salir con el perfil shortlived y servir HTTPS.
func testIPCert(t *testing.T, httpOn bool) {
	tlsLn, tlsPort := listen(t)
	httpPort := 0
	var httpLn net.Listener
	if httpOn {
		httpLn, httpPort = listen(t)
	}
	ca := pebble.Start(t, max(httpPort, 1), tlsPort)
	m, err := New(Options{
		Names: []string{"127.0.0.1"}, CA: ca.Directory, DataDir: t.TempDir(),
		HTTPSPort: tlsPort, HTTPPort: httpPort, ListenHost: "127.0.0.1",
		TrustedRoots: ca.ACMERoots, Logger: quiet(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "hola por https") })
	srv := &http.Server{Handler: h}
	go srv.Serve(tls.NewListener(tlsLn, m.TLSConfig()))
	t.Cleanup(func() { srv.Close() })
	if httpOn {
		hs := &http.Server{Handler: m.HTTPHandler(h)}
		go hs.Serve(httpLn)
		t.Cleanup(func() { hs.Close() })
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	st := waitState(t, m, "ok")
	if d := time.Until(st.NotAfter); d <= 0 || d > 7*24*time.Hour {
		t.Errorf("vence en %v: debería ser un certificado shortlived (~6 días)", d)
	}
	cl := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: ca.IssuerRoots}}}
	res, err := cl.Get(fmt.Sprintf("https://127.0.0.1:%d/", tlsPort))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if string(b) != "hola por https" {
		t.Errorf("respuesta %q", b)
	}
	leaf := res.TLS.PeerCertificates[0]
	if len(leaf.IPAddresses) != 1 || !leaf.IPAddresses[0].Equal(net.ParseIP("127.0.0.1")) {
		t.Errorf("IPs del certificado: %v", leaf.IPAddresses)
	}
}

func TestIPCertTLSALPN(t *testing.T)        { testIPCert(t, false) }
func TestIPCertTLSALPNAndHTTP(t *testing.T) { testIPCert(t, true) }

func TestCAUnreachableFallsBack(t *testing.T) {
	_, tlsPort := listen(t)
	dead, deadPort := listen(t)
	dead.Close()
	m, err := New(Options{Names: []string{"127.0.0.1"}, CA: fmt.Sprintf("https://127.0.0.1:%d/dir", deadPort),
		DataDir: t.TempDir(), HTTPSPort: tlsPort, Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	var changes []Status
	m.OnChange(func(s Status) { changes = append(changes, s) })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	st := waitState(t, m, "error")
	if st.Error == "" {
		t.Error("falta el motivo del error")
	}
}

func TestURL(t *testing.T) {
	for _, c := range []struct {
		name string
		port int
		want string
	}{
		{"1.2.3.4", 443, "https://1.2.3.4"},
		{"1.2.3.4", 8443, "https://1.2.3.4:8443"},
		{"2001:db8::1", 443, "https://[2001:db8::1]"},
		{"juegos.ejemplo.com", 443, "https://juegos.ejemplo.com"},
	} {
		if got := URL(c.name, c.port); got != c.want {
			t.Errorf("%s:%d → %q, quería %q", c.name, c.port, got, c.want)
		}
	}
}

// Detrás de NAT: el certificado es para la IP "pública" (127.0.0.2), pero
// las conexiones llegan al listener por otra IP local (127.0.0.1) a través
// de un reenvío de puerto, y el cliente no manda SNI.
func TestBehindNAT(t *testing.T) {
	tlsLn, tlsPort := listen(t) // el host, en 127.0.0.1
	pub, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skip("no hay 127.0.0.2:", err)
	}
	defer pub.Close()
	pubPort := pub.Addr().(*net.TCPAddr).Port
	go func() { // el "router": 127.0.0.2:pubPort → 127.0.0.1:tlsPort
		for {
			c, err := pub.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				d, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", tlsPort))
				if err != nil {
					return
				}
				defer d.Close()
				go io.Copy(d, c)
				io.Copy(c, d)
			}()
		}
	}()
	ca := pebble.Start(t, 1, pubPort)
	m, err := New(Options{Names: []string{"127.0.0.2"}, CA: ca.Directory, DataDir: t.TempDir(),
		HTTPSPort: tlsPort, ListenHost: "127.0.0.1", TrustedRoots: ca.ACMERoots, Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })}
	go srv.Serve(tls.NewListener(tlsLn, m.TLSConfig()))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.Start(ctx)
	waitState(t, m, "ok")
	for _, addr := range []string{fmt.Sprintf("127.0.0.2:%d", pubPort), fmt.Sprintf("127.0.0.1:%d", tlsPort)} {
		c, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: ca.IssuerRoots, ServerName: "127.0.0.2"})
		if err != nil {
			t.Fatalf("%s: %v", addr, err)
		}
		c.Close()
	}
}
