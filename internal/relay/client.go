package relay

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

// Client es el lado del host (`bgh start --relay`). Mantiene la conexión
// saliente al relay y entrega las conexiones de los jugadores por Listener.
type Client struct {
	Addr   string // host:puerto del túnel del relay
	Token  string
	Logger *slog.Logger
	// OnState se llama al conectar (url != "") y al perder la conexión
	// (url == "", err con el motivo).
	OnState func(url string, err error)
	// Dial permite cambiar cómo se abre la conexión TCP (tests).
	Dial func(ctx context.Context, addr string) (net.Conn, error)
	// MinBackoff y MaxBackoff: espera entre reintentos (default 1 s y 30 s).
	MinBackoff, MaxBackoff time.Duration

	once sync.Once
	ln   *Listener
}

func (c *Client) init() {
	c.once.Do(func() {
		c.ln = newListener(c.Addr)
		if c.Logger == nil {
			c.Logger = slog.Default()
		}
		if c.MinBackoff <= 0 {
			c.MinBackoff = time.Second
		}
		if c.MaxBackoff <= 0 {
			c.MaxBackoff = 30 * time.Second
		}
		if c.Dial == nil {
			d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
			c.Dial = func(ctx context.Context, addr string) (net.Conn, error) { return d.DialContext(ctx, "tcp", addr) }
		}
	})
}

// Listener devuelve el net.Listener por donde llegan los jugadores.
func (c *Client) Listener() *Listener {
	c.init()
	return c.ln
}

// PublicURL arma la URL para los jugadores a partir del saludo del relay.
func PublicURL(relayAddr string, h Hello) string {
	if h.PublicURL != "" {
		return h.PublicURL
	}
	host, _, err := net.SplitHostPort(relayAddr)
	if err != nil {
		host = relayAddr
	}
	if h.Port == 80 {
		return "http://" + bracket(host)
	}
	return "http://" + net.JoinHostPort(host, strconv.Itoa(h.Port))
}

func bracket(h string) string {
	if a, err := netip.ParseAddr(h); err == nil && a.Is6() {
		return "[" + h + "]"
	}
	return h
}

// Run se conecta y reconecta con backoff hasta que ctx se cancela. Solo
// vuelve antes si el token es incorrecto o las versiones no coinciden
// (reintentar no lo arreglaría).
func (c *Client) Run(ctx context.Context) error {
	c.init()
	if len(c.Token) < MinTokenLen {
		return errors.New("falta el token del relay (mínimo 16 caracteres)")
	}
	backoff := c.MinBackoff
	for {
		started := time.Now()
		err := c.session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, ErrBadToken) || errors.Is(err, ErrBadVersion) {
			c.state("", err)
			return err
		}
		if time.Since(started) > time.Minute {
			backoff = c.MinBackoff // la sesión anduvo un rato: empezar de nuevo
		}
		wait := backoff/2 + rand.N(backoff/2+1)
		c.Logger.Warn("relay: sin conexión, reintentando", "relay", c.Addr, "err", err, "en", wait.Round(100*time.Millisecond))
		c.state("", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		backoff = min(backoff*2, c.MaxBackoff)
	}
}

func (c *Client) state(url string, err error) {
	if c.OnState != nil {
		c.OnState(url, err)
	}
}

func (c *Client) session(ctx context.Context) error {
	raw, err := c.Dial(ctx, c.Addr)
	if err != nil {
		return err
	}
	// El certificado del relay es autofirmado y no se verifica: la
	// autenticación mutua es el HMAC con el token atado a esta sesión TLS
	// (ver el comentario del paquete).
	tc := tls.Client(raw, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}) //nolint:gosec
	hello, err := hostHandshake(tc, c.Token)
	if err != nil {
		tc.Close()
		return err
	}
	sess, err := yamux.Server(tc, yamuxConfig())
	if err != nil {
		tc.Close()
		return err
	}
	defer sess.Close()
	stop := context.AfterFunc(ctx, func() { sess.Close() })
	defer stop()
	url := PublicURL(c.Addr, hello)
	c.Logger.Info("relay: conectado", "relay", c.Addr, "url", url)
	c.state(url, nil)
	for {
		st, err := sess.AcceptStream()
		if err != nil {
			if sess.IsClosed() {
				return errors.New("se cortó la conexión con el relay")
			}
			return err
		}
		go c.ln.deliver(st, func(h Hello) {
			url := PublicURL(c.Addr, h)
			c.Logger.Info("relay: URL nueva", "url", url)
			c.state(url, nil)
		})
	}
}

// Listener entrega como net.Conn los streams que llegan por el túnel, con
// la dirección real del jugador como RemoteAddr.
type Listener struct {
	addr   relayAddr
	conns  chan net.Conn
	done   chan struct{}
	closed sync.Once
}

type relayAddr string

func (a relayAddr) Network() string { return "relay" }
func (a relayAddr) String() string  { return string(a) }

func newListener(addr string) *Listener {
	return &Listener{addr: relayAddr(addr), conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *Listener) deliver(st *yamux.Stream, onHello func(Hello)) {
	_ = st.SetReadDeadline(time.Now().Add(10 * time.Second))
	a, err := readAddr(st)
	if err != nil {
		st.Close()
		return
	}
	if a == helloMarker {
		var h Hello
		if json.NewDecoder(io.LimitReader(st, 4096)).Decode(&h) == nil {
			onHello(h)
		}
		st.Close()
		return
	}
	_ = st.SetReadDeadline(time.Time{})
	var remote net.Addr = relayAddr(a)
	if ap, err := netip.ParseAddrPort(a); err == nil {
		remote = net.TCPAddrFromAddrPort(ap)
	}
	select {
	case l.conns <- &conn{Stream: st, remote: remote}:
	case <-l.done:
		st.Close()
	}
}

// Accept espera la próxima conexión.
func (l *Listener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// Close deja de aceptar conexiones (no corta el túnel).
func (l *Listener) Close() error {
	l.closed.Do(func() { close(l.done) })
	return nil
}

// Addr devuelve la dirección del relay.
func (l *Listener) Addr() net.Addr { return l.addr }

type conn struct {
	*yamux.Stream
	remote net.Addr
}

func (c *conn) RemoteAddr() net.Addr { return c.remote }
