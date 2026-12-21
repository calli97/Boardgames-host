package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const token = "un-token-bastante-largo"

type env struct {
	srv       *Server
	public    string
	tunnel    string
	cancelRel context.CancelFunc
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func startRelay(t *testing.T) *env {
	t.Helper()
	pub, _ := net.Listen("tcp", "127.0.0.1:0")
	tun, _ := net.Listen("tcp", "127.0.0.1:0")
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{Token: token, Logger: quiet(), WaitHost: 300 * time.Millisecond}
	go s.ServeTunnel(ctx, tun, pub.Addr().(*net.TCPAddr).Port)
	go s.ServePublic(ctx, pub)
	t.Cleanup(cancel)
	return &env{srv: s, public: pub.Addr().String(), tunnel: tun.Addr().String(), cancelRel: cancel}
}

type hostSide struct {
	client *Client
	mu     sync.Mutex
	urls   []string
	errc   chan error
}

func (h *hostSide) lastURL() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.urls) == 0 {
		return ""
	}
	return h.urls[len(h.urls)-1]
}

func startHost(t *testing.T, tunnel, tok string) *hostSide {
	t.Helper()
	h := &hostSide{errc: make(chan error, 1)}
	h.client = &Client{Addr: tunnel, Token: tok, Logger: quiet(), MinBackoff: 20 * time.Millisecond, MaxBackoff: 100 * time.Millisecond,
		OnState: func(url string, err error) {
			h.mu.Lock()
			h.urls = append(h.urls, url)
			h.mu.Unlock()
		}}
	mux := http.NewServeMux()
	mux.HandleFunc("/ip", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, r.RemoteAddr) })
	mux.HandleFunc("/big", func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte("0123456789abcdef"), 1<<18)) // 4 MiB
	})
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			typ, b, err := c.Read(r.Context())
			if err != nil {
				return
			}
			if err := c.Write(r.Context(), typ, append([]byte("eco: "), b...)); err != nil {
				return
			}
		}
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(h.client.Listener())
	ctx, cancel := context.WithCancel(context.Background())
	go func() { h.errc <- h.client.Run(ctx) }()
	t.Cleanup(func() { cancel(); srv.Close() })
	return h
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if f() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no pasó: %s", what)
}

// get hace un GET por el relay y devuelve el cuerpo y la dirección local
// de la conexión del "jugador".
func get(t *testing.T, base, path string) (int, string, string) {
	t.Helper()
	var local string
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, n, a)
		if err == nil {
			local = c.LocalAddr().String()
		}
		return c, err
	}}
	res, err := (&http.Client{Transport: tr, Timeout: 10 * time.Second}).Get("http://" + base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), local
}

func TestHTTPAndClientIP(t *testing.T) {
	e := startRelay(t)
	h := startHost(t, e.tunnel, token)
	waitFor(t, "host conectado", e.srv.Connected)
	code, body, local := get(t, e.public, "/ip")
	if code != 200 || body != local {
		t.Fatalf("el host vio %q (%d); el jugador era %q", body, code, local)
	}
	_, port, _ := net.SplitHostPort(e.public)
	if want := "http://127.0.0.1:" + port; h.lastURL() != want {
		t.Errorf("url %q, quería %q", h.lastURL(), want)
	}
	code, big, _ := get(t, e.public, "/big")
	if code != 200 || len(big) != 4<<20 {
		t.Errorf("descarga grande: %d bytes, código %d", len(big), code)
	}
}

func TestWebSocketThroughTunnel(t *testing.T) {
	e := startRelay(t)
	startHost(t, e.tunnel, token)
	waitFor(t, "host conectado", e.srv.Connected)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws://"+e.public+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	for i := 0; i < 20; i++ {
		msg := fmt.Sprintf("hola %d", i)
		if err := c.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
		_, b, err := c.Read(ctx)
		if err != nil || string(b) != "eco: "+msg {
			t.Fatalf("%q %v", b, err)
		}
	}
	c.Close(websocket.StatusNormalClosure, "")
}

func TestNoHost503(t *testing.T) {
	e := startRelay(t)
	code, body, _ := get(t, e.public, "/")
	if code != 503 || !strings.Contains(body, "no está conectado") {
		t.Fatalf("%d %q", code, body)
	}
}

func TestBadToken(t *testing.T) {
	e := startRelay(t)
	h := startHost(t, e.tunnel, "otro-token-tambien-largo")
	select {
	case err := <-h.errc:
		if !errors.Is(err, ErrBadToken) {
			t.Fatalf("err %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("el host con token malo debería rendirse")
	}
	if e.srv.Connected() {
		t.Error("el relay no debería aceptar el host")
	}
}

func TestShortToken(t *testing.T) {
	c := &Client{Addr: "127.0.0.1:1", Token: "corto"}
	if err := c.Run(context.Background()); err == nil {
		t.Fatal("debería exigir un token largo")
	}
}

func TestReconnect(t *testing.T) {
	e := startRelay(t)
	startHost(t, e.tunnel, token)
	waitFor(t, "host conectado", e.srv.Connected)
	// Se corta el túnel (p. ej. se cayó internet un momento).
	e.srv.session().Close()
	waitFor(t, "host reconectado", e.srv.Connected)
	if code, _, _ := get(t, e.public, "/ip"); code != 200 {
		t.Fatalf("después de reconectar: %d", code)
	}
}

func TestRelayRestart(t *testing.T) {
	pub, _ := net.Listen("tcp", "127.0.0.1:0")
	tun, _ := net.Listen("tcp", "127.0.0.1:0")
	pubAddr, tunAddr := pub.Addr().String(), tun.Addr().String()
	ctx1, cancel1 := context.WithCancel(context.Background())
	s1 := &Server{Token: token, Logger: quiet()}
	go s1.ServeTunnel(ctx1, tun, 0)
	go s1.ServePublic(ctx1, pub)
	h := startHost(t, tunAddr, token)
	waitFor(t, "conectado al primero", s1.Connected)
	cancel1() // se reinicia el relay
	waitFor(t, "el host nota el corte", func() bool { return h.lastURL() == "" })
	var pub2, tun2 net.Listener
	waitFor(t, "puertos libres", func() bool {
		var err1, err2 error
		pub2, err1 = net.Listen("tcp", pubAddr)
		tun2, err2 = net.Listen("tcp", tunAddr)
		if err1 != nil || err2 != nil {
			if pub2 != nil {
				pub2.Close()
			}
			if tun2 != nil {
				tun2.Close()
			}
			return false
		}
		return true
	})
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	s2 := &Server{Token: token, Logger: quiet()}
	go s2.ServeTunnel(ctx2, tun2, 0)
	go s2.ServePublic(ctx2, pub2)
	waitFor(t, "reconectado al nuevo", s2.Connected)
	if code, _, _ := get(t, pubAddr, "/ip"); code != 200 {
		t.Fatalf("después del reinicio: %d", code)
	}
}

func TestPublicURL(t *testing.T) {
	cases := []struct {
		addr string
		h    Hello
		want string
	}{
		{"relay.ejemplo.com:7000", Hello{Port: 8080}, "http://relay.ejemplo.com:8080"},
		{"1.2.3.4:7000", Hello{Port: 80}, "http://1.2.3.4"},
		{"[2001:db8::1]:7000", Hello{Port: 80}, "http://[2001:db8::1]"},
		{"x:7000", Hello{PublicURL: "https://juegos.ejemplo.com", Port: 443}, "https://juegos.ejemplo.com"},
	}
	for _, c := range cases {
		if got := PublicURL(c.addr, c.h); got != c.want {
			t.Errorf("%s %+v: %q, quería %q", c.addr, c.h, got, c.want)
		}
	}
}

// Un intermediario que corta el TLS de los dos lados y reenvía el saludo del
// host tal cual no pasa: la prueba del host está atada a su sesión TLS.
func TestManInTheMiddleRejected(t *testing.T) {
	e := startRelay(t)
	mitm, _ := net.Listen("tcp", "127.0.0.1:0")
	defer mitm.Close()
	tc, _ := TunnelTLS()
	go func() {
		c, err := mitm.Accept()
		if err != nil {
			return
		}
		hostSide := tls.Server(c, tc)
		defer hostSide.Close()
		raw, err := net.Dial("tcp", e.tunnel)
		if err != nil {
			return
		}
		relaySide := tls.Client(raw, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13})
		defer relaySide.Close()
		go io.Copy(relaySide, hostSide)
		io.Copy(hostSide, relaySide)
	}()
	h := startHost(t, mitm.Addr().String(), token)
	select {
	case err := <-h.errc:
		if !errors.Is(err, ErrBadToken) {
			t.Fatalf("err %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("el host debería rendirse")
	}
	if e.srv.Connected() {
		t.Fatal("el relay aceptó un saludo reenviado por un intermediario")
	}
}
