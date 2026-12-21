package relay

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

// Server es el lado público (`bgh relay`). Atiende un solo host: si se
// conecta otro con el token correcto, reemplaza al anterior (así una
// reconexión no queda trabada detrás de una sesión vieja medio muerta).
type Server struct {
	Token     string
	PublicURL string
	Logger    *slog.Logger
	// MaxConns limita las conexiones de jugadores simultáneas (default 1024).
	MaxConns int
	// WaitHost: cuánto espera un jugador a que el host (re)conecte antes de
	// recibir un 503 (default 5 s).
	WaitHost time.Duration

	mu     sync.Mutex
	port   int
	sess   *yamux.Session
	notify chan struct{} // se cierra y renueva en cada cambio de sesión
	conns  chan struct{}
	once   sync.Once
}

func (s *Server) init() {
	s.once.Do(func() {
		if s.Logger == nil {
			s.Logger = slog.Default()
		}
		if s.WaitHost <= 0 {
			s.WaitHost = 5 * time.Second
		}
		if s.MaxConns <= 0 {
			s.MaxConns = 1024
		}
		s.conns = make(chan struct{}, s.MaxConns)
		s.notify = make(chan struct{})
	})
}

// Connected dice si hay un host conectado.
func (s *Server) Connected() bool {
	s.init()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sess != nil && !s.sess.IsClosed()
}

// changed devuelve un canal que se cierra la próxima vez que cambia la sesión.
func (s *Server) changed() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notify
}

func (s *Server) setSession(n *yamux.Session) (old *yamux.Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, s.sess = s.sess, n
	close(s.notify)
	s.notify = make(chan struct{})
	return old
}

func (s *Server) clearSession(sess *yamux.Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sess == sess {
		s.sess = nil
		close(s.notify)
		s.notify = make(chan struct{})
	}
}

func (s *Server) session() *yamux.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sess == nil || s.sess.IsClosed() {
		return nil
	}
	return s.sess
}

// TunnelTLS arma la config TLS del túnel con un certificado autofirmado nuevo.
func TunnelTLS() (*tls.Config, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "bgh relay"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
	}, nil
}

// ServeTunnel acepta hosts en ln (TCP crudo; el TLS lo pone ServeTunnel).
func (s *Server) ServeTunnel(ctx context.Context, ln net.Listener, publicPort int) error {
	s.init()
	if len(s.Token) < MinTokenLen {
		return fmt.Errorf("el token tiene que tener al menos %d caracteres", MinTokenLen)
	}
	tc, err := TunnelTLS()
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	s.mu.Lock()
	s.port = publicPort
	s.mu.Unlock()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				if sess := s.session(); sess != nil {
					sess.Close()
				}
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			return err
		}
		go s.handleHost(tls.Server(c, tc))
	}
}

func (s *Server) hello() Hello {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Hello{PublicURL: s.PublicURL, Port: s.port}
}

// SetPublicURL cambia la URL para los jugadores (p. ej. cuando sale el
// certificado HTTPS) y se la avisa al host conectado.
func (s *Server) SetPublicURL(url string) {
	s.init()
	s.mu.Lock()
	s.PublicURL = url
	s.mu.Unlock()
	if sess := s.session(); sess != nil {
		go sendHello(sess, s.hello())
	}
}

func sendHello(sess *yamux.Session, h Hello) {
	st, err := sess.OpenStream()
	if err != nil {
		return
	}
	defer st.Close()
	b, _ := json.Marshal(h)
	if writeAddr(st, helloMarker) == nil {
		_, _ = st.Write(b)
	}
}

func (s *Server) handleHost(c *tls.Conn) {
	remote := c.RemoteAddr().String()
	hello := s.hello()
	if err := relayHandshake(c, s.Token, hello); err != nil {
		s.Logger.Warn("relay: host rechazado", "remote", remote, "err", err)
		c.Close()
		return
	}
	sess, err := yamux.Client(c, yamuxConfig())
	if err != nil {
		c.Close()
		return
	}
	if old := s.setSession(sess); old != nil {
		s.Logger.Info("relay: un host nuevo reemplaza al anterior")
		old.Close()
	}
	s.Logger.Info("relay: host conectado", "remote", remote)
	<-sess.CloseChan()
	s.clearSession(sess)
	s.Logger.Info("relay: host desconectado", "remote", remote)
}

// ServePublic atiende a los jugadores en ln y los pasa por el túnel.
func (s *Server) ServePublic(ctx context.Context, ln net.Listener) error {
	return s.servePublic(ctx, ln, nil)
}

// ServePublicTLS es como ServePublic pero termina TLS en el relay (HTTPS
// para los jugadores). tc tiene que ofrecer solo http/1.1 (y acme-tls/1):
// el host recibe HTTP/1.1 en claro por el túnel, que ya va cifrado.
func (s *Server) ServePublicTLS(ctx context.Context, ln net.Listener, tc *tls.Config) error {
	return s.servePublic(ctx, ln, tc)
}

func (s *Server) servePublic(ctx context.Context, ln net.Listener, tc *tls.Config) error {
	s.init()
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	for {
		c, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			return err
		}
		select {
		case s.conns <- struct{}{}:
			go func() {
				defer func() { <-s.conns }()
				if tc != nil {
					t := tls.Server(c, tc)
					_ = t.SetDeadline(time.Now().Add(10 * time.Second))
					if err := t.Handshake(); err != nil || t.ConnectionState().NegotiatedProtocol == "acme-tls/1" {
						t.Close() // handshake fallido o desafío TLS-ALPN-01 ya respondido
						return
					}
					_ = t.SetDeadline(time.Time{})
					c = t
				}
				s.forward(ctx, c)
			}()
		default:
			c.Close() // demasiadas conexiones
		}
	}
}

// forward manda la conexión de un jugador al host. Si el host está
// reconectando, espera unos segundos antes de rendirse.
func (s *Server) forward(ctx context.Context, c net.Conn) {
	sess := s.session()
	if sess == nil {
		t := time.NewTimer(s.WaitHost)
		defer t.Stop()
	wait:
		for {
			ch := s.changed() // antes de mirar la sesión, para no perder un cambio
			if sess = s.session(); sess != nil {
				break
			}
			select {
			case <-ch:
			case <-t.C:
				break wait
			case <-ctx.Done():
				break wait
			}
		}
	}
	if sess == nil {
		unavailable(c)
		return
	}
	st, err := sess.OpenStream()
	if err != nil {
		unavailable(c)
		return
	}
	if err := writeAddr(st, c.RemoteAddr().String()); err != nil {
		st.Close()
		c.Close()
		return
	}
	pipe(c, st)
}

const unavailableBody = `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width">` +
	`<title>Host no conectado</title><body style="font-family:sans-serif;padding:2rem">` +
	`<h1>El host no está conectado</h1><p>La máquina que hostea la sala no está conectada a este relay. ` +
	`Probá de nuevo en un rato.</p></body>`

func unavailable(c net.Conn) {
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(c, "HTTP/1.1 503 Service Unavailable\r\nContent-Type: text/html; charset=utf-8\r\n"+
		"Content-Length: %d\r\nRetry-After: 10\r\nCache-Control: no-store\r\nConnection: close\r\n\r\n%s",
		len(unavailableBody), unavailableBody)
	c.Close()
}
