// Package tlsauto consigue y renueva certificados de Let's Encrypt (D-10)
// con certmagic, incluidos certificados para direcciones IP (perfil
// "shortlived", de ~6 días, disponible en Let's Encrypt desde enero de 2026).
//
// Lo usa quien tiene la IP pública: el host si se llega directo, o el relay.
// Si el certificado no sale, quien lo usa sigue por HTTP y lo avisa.
package tlsauto

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/caddyserver/certmagic"
	"go.uber.org/zap"
)

// CAs conocidas.
const (
	LetsEncrypt        = certmagic.LetsEncryptProductionCA
	LetsEncryptStaging = certmagic.LetsEncryptStagingCA
	// ProfileShortlived es el perfil de ACME para certificados de IP.
	ProfileShortlived = "shortlived"
)

// Options configura un Manager.
type Options struct {
	Names   []string // IPs o nombres de dominio
	CA      string   // URL del directorio ACME (default Let's Encrypt)
	Email   string   // opcional
	DataDir string   // los certificados van en DataDir/certs
	// HTTPSPort y HTTPPort son los puertos locales donde quien llama atiende
	// TLS y HTTP; ahí se resuelven los desafíos TLS-ALPN-01 y HTTP-01.
	// HTTPPort 0 deshabilita HTTP-01.
	HTTPSPort, HTTPPort int
	// ListenHost: la IP local de esos listeners, si no es "todas".
	ListenHost string
	// TrustedRoots para hablar con la CA (solo tests, p. ej. Pebble).
	TrustedRoots *x509.CertPool
	Logger       *slog.Logger
	// NextProtos se ofrecen además de acme-tls/1 (default h2 y http/1.1).
	NextProtos []string
}

// Status es el estado para el cartel y /api/netinfo.
type Status struct {
	Names    []string  `json:"names"`
	State    string    `json:"state"` // "obteniendo", "ok", "error"
	NotAfter time.Time `json:"notAfter,omitzero"`
	Error    string    `json:"error,omitempty"`
}

// Manager envuelve una config de certmagic.
type Manager struct {
	opts   Options
	cfg    *certmagic.Config
	cache  *certmagic.Cache
	issuer *certmagic.ACMEIssuer

	mu       sync.Mutex
	status   Status
	onChange func(Status)
}

// New arma el Manager; todavía no pide nada.
func New(o Options) (*Manager, error) {
	if len(o.Names) == 0 {
		return nil, errors.New("falta al menos una IP o dominio para el certificado")
	}
	if o.HTTPSPort <= 0 {
		return nil, errors.New("falta el puerto HTTPS")
	}
	if o.CA == "" {
		o.CA = LetsEncrypt
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if len(o.NextProtos) == 0 {
		o.NextProtos = []string{"h2", "http/1.1"}
	}
	m := &Manager{opts: o, status: Status{Names: o.Names, State: "obteniendo"}}
	var cfg *certmagic.Config
	m.cache = certmagic.NewCache(certmagic.CacheOptions{
		GetConfigForCert: func(certmagic.Certificate) (*certmagic.Config, error) { return cfg, nil },
		Logger:           zap.NewNop(),
	})
	cfg = certmagic.New(m.cache, certmagic.Config{
		// Detrás de NAT la conexión llega a la IP local (192.168...), no a
		// la pública, y los clientes no mandan SNI para una IP: sin esto,
		// certmagic busca un certificado para la IP local y no lo encuentra.
		DefaultServerName:  o.Names[0],
		FallbackServerName: o.Names[0],
		Storage:            &certmagic.FileStorage{Path: filepath.Join(o.DataDir, "certs")},
		Logger:             zap.NewNop(),
		OnEvent:            m.onEvent,
	})
	profile := ""
	for _, n := range o.Names {
		if net.ParseIP(n) != nil {
			profile = ProfileShortlived // Let's Encrypt lo exige para IPs
		}
	}
	m.issuer = certmagic.NewACMEIssuer(cfg, certmagic.ACMEIssuer{
		CA:                   o.CA,
		Email:                o.Email,
		Agreed:               true,
		Profile:              profile,
		DisableHTTPChallenge: o.HTTPPort == 0,
		AltHTTPPort:          o.HTTPPort,
		AltTLSALPNPort:       o.HTTPSPort,
		ListenHost:           o.ListenHost,
		TrustedRoots:         o.TrustedRoots,
		Logger:               zap.NewNop(),
	})
	cfg.Issuers = []certmagic.Issuer{m.issuer}
	m.cfg = cfg
	return m, nil
}

// OnChange registra una función que se llama cuando cambia el estado.
func (m *Manager) OnChange(f func(Status)) {
	m.mu.Lock()
	m.onChange = f
	m.mu.Unlock()
}

// Status devuelve el estado actual.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

func (m *Manager) set(f func(*Status)) {
	m.mu.Lock()
	f(&m.status)
	st, cb := m.status, m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(st)
	}
}

func (m *Manager) onEvent(ctx context.Context, event string, data map[string]any) error {
	switch event {
	case "cert_obtaining":
		m.opts.Logger.Info("https: pidiendo certificado", "nombre", data["identifier"], "renovación", data["renewal"] == true)
	case "cert_obtained":
		na := m.notAfter(ctx, data)
		m.opts.Logger.Info("https: certificado listo", "nombre", data["identifier"], "vence", na.Format(time.RFC3339))
		m.set(func(s *Status) { s.State, s.Error, s.NotAfter = "ok", "", na })
	case "cert_failed":
		err := fmt.Sprint(data["error"])
		m.opts.Logger.Warn("https: no se pudo conseguir el certificado (se reintenta solo)", "nombre", data["identifier"], "err", err)
		renewal, _ := data["renewal"].(bool)
		m.set(func(s *Status) {
			if !renewal || s.State != "ok" || time.Now().After(s.NotAfter) {
				s.State = "error"
			}
			s.Error = err
		})
	case "cached_managed_cert":
		// Certificado de una corrida anterior, todavía vigente.
		if names, ok := data["sans"].([]string); ok && len(names) > 0 {
			p := certmagic.StorageKeys.SiteCert(m.issuer.IssuerKey(), names[0])
			if na := m.notAfter(ctx, map[string]any{"certificate_path": p}); na.After(time.Now()) {
				m.set(func(s *Status) { s.State, s.Error, s.NotAfter = "ok", "", na })
			}
		}
	}
	return nil
}

func (m *Manager) notAfter(ctx context.Context, data map[string]any) time.Time {
	p, _ := data["certificate_path"].(string)
	if p == "" {
		return time.Time{}
	}
	b, err := m.cfg.Storage.Load(ctx, p)
	if err != nil {
		return time.Time{}
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return time.Time{}
	}
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return time.Time{}
	}
	return c.NotAfter
}

// Start pide el certificado (si no hay uno vigente guardado) y lo renueva
// en segundo plano. No bloquea.
func (m *Manager) Start(ctx context.Context) error {
	if err := m.cfg.ManageAsync(ctx, m.opts.Names); err != nil {
		m.set(func(s *Status) { s.State, s.Error = "error", err.Error() })
		return err
	}
	context.AfterFunc(ctx, m.cache.Stop)
	return nil
}

// TLSConfig es la config para el listener HTTPS (resuelve TLS-ALPN-01).
func (m *Manager) TLSConfig() *tls.Config {
	tc := m.cfg.TLSConfig()
	tc.MinVersion = tls.VersionTLS12
	tc.NextProtos = append(append([]string{}, m.opts.NextProtos...), "acme-tls/1")
	return tc
}

// HTTPHandler responde los desafíos HTTP-01 y pasa el resto a next.
func (m *Manager) HTTPHandler(next http.Handler) http.Handler {
	return m.issuer.HTTPChallengeHandler(next)
}

// IsChallenge dice si una conexión TLS ya negociada era un desafío de ACME
// (TLS-ALPN-01) y no un cliente de verdad.
func IsChallenge(c *tls.Conn) bool {
	return c.ConnectionState().NegotiatedProtocol == "acme-tls/1"
}

// URL arma la URL https para un nombre y puerto.
func URL(name string, port int) string {
	host := name
	if ip := net.ParseIP(name); ip != nil && ip.To4() == nil {
		host = "[" + name + "]"
	}
	if port == 443 {
		return "https://" + host
	}
	return "https://" + host + ":" + strconv.Itoa(port)
}
