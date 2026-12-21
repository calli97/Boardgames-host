package relay

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/calli97/Boardgames-host/internal/testutil/pebble"
	"github.com/calli97/Boardgames-host/internal/tlsauto"
)

// El relay consigue un certificado para su IP (contra Pebble), termina TLS
// y pasa HTTP por el túnel; el host se entera de la URL https.
func TestRelayHTTPS(t *testing.T) {
	e := startRelay(t)
	h := startHost(t, e.tunnel, token)
	waitFor(t, "host conectado", e.srv.Connected)

	hl, _ := net.Listen("tcp", "127.0.0.1:0")
	port := hl.Addr().(*net.TCPAddr).Port
	ca := pebble.Start(t, 1, port)
	m, err := tlsauto.New(tlsauto.Options{
		Names: []string{"127.0.0.1"}, CA: ca.Directory, DataDir: t.TempDir(),
		HTTPSPort: port, ListenHost: "127.0.0.1", TrustedRoots: ca.ACMERoots,
		Logger: quiet(), NextProtos: []string{"http/1.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	m.OnChange(func(st tlsauto.Status) {
		if st.State == "ok" {
			e.srv.SetPublicURL(tlsauto.URL("127.0.0.1", port))
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go e.srv.ServePublicTLS(ctx, hl, m.TLSConfig())
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	want := tlsauto.URL("127.0.0.1", port)
	waitFor(t, "el host recibe la URL https", func() bool { return h.lastURL() == want })

	cl := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: ca.IssuerRoots}, ForceAttemptHTTP2: true}}
	res, err := cl.Get(want + "/ip")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != 200 || res.Proto != "HTTP/1.1" {
		t.Fatalf("%d %s %q", res.StatusCode, res.Proto, b)
	}
	if ip, _, _ := net.SplitHostPort(string(b)); ip != "127.0.0.1" {
		t.Errorf("el host vio %q", b)
	}
	// El HTTP en claro sigue andando.
	if code, _, _ := get(t, e.public, "/ip"); code != 200 {
		t.Errorf("http: %d", code)
	}
}
