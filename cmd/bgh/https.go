package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"

	"github.com/calli97/Boardgames-host/internal/config"
	"github.com/calli97/Boardgames-host/internal/netinfo"
	"github.com/calli97/Boardgames-host/internal/tlsauto"
)

// httpsFlags son las opciones de HTTPS automático comunes a start y relay.
type httpsFlags struct {
	on      *bool
	addr    *string
	names   *string
	ca      *string
	email   *string
	staging *bool
}

func addHTTPSFlags(fs *flag.FlagSet, defAddr string) httpsFlags {
	return httpsFlags{
		on:      fs.Bool("https", false, "pedir un certificado de Let's Encrypt y atender HTTPS (opcional, D-10)"),
		addr:    fs.String("https-addr", "", "dónde atender HTTPS (default "+defAddr+"; desde internet tiene que llegar por el 443)"),
		names:   fs.String("https-name", "", "IPs o dominios del certificado, separados por coma (default: la IP pública alcanzable)"),
		ca:      fs.String("acme-ca", "", "directorio ACME (default Let's Encrypt)"),
		email:   fs.String("acme-email", "", "email para avisos de Let's Encrypt (opcional)"),
		staging: fs.Bool("acme-staging", false, "usar el entorno de prueba de Let's Encrypt (certificados no confiables)"),
	}
}

type httpsOpts struct {
	Addr  string
	Names []string
	CA    string
	Email string
}

func (f httpsFlags) resolve(cfg config.Config, defAddr string) (*httpsOpts, error) {
	if !*f.on && !cfg.HTTPS {
		return nil, nil
	}
	o := &httpsOpts{
		Addr:  firstNonEmpty(*f.addr, cfg.HTTPSAddr, defAddr),
		CA:    firstNonEmpty(*f.ca, cfg.ACMECA),
		Email: firstNonEmpty(*f.email, cfg.ACMEEmail),
		Names: cfg.HTTPSNames,
	}
	if *f.names != "" {
		o.Names = nil
		for _, n := range strings.Split(*f.names, ",") {
			if n = strings.TrimSpace(n); n != "" {
				o.Names = append(o.Names, n)
			}
		}
	}
	if *f.staging {
		if *f.ca != "" {
			return nil, errors.New("--acme-staging y --acme-ca no van juntos")
		}
		o.CA = tlsauto.LetsEncryptStaging
	}
	return o, nil
}

// lazyHTTPS es el HTTPS del host: el listener se abre al arrancar, pero el
// certificado se pide cuando se saben los nombres (con la IP automática,
// después del diagnóstico de red).
type lazyHTTPS struct {
	opts     *httpsOpts
	ln       net.Listener
	port     int
	httpPort int
	bindHost string
	dataDir  string
	logger   *slog.Logger
	mgr      atomic.Pointer[tlsauto.Manager]
	status   atomic.Pointer[netinfo.HTTPS]
	onChange func()
}

func openHTTPS(o *httpsOpts, dataDir string, logger *slog.Logger) (*lazyHTTPS, error) {
	ln, err := net.Listen("tcp", o.Addr)
	if err != nil {
		return nil, fmt.Errorf("no se pudo escuchar HTTPS en %s: %w", o.Addr, err)
	}
	host, _, _ := net.SplitHostPort(o.Addr)
	h := &lazyHTTPS{opts: o, ln: ln, port: ln.Addr().(*net.TCPAddr).Port, bindHost: host, dataDir: dataDir, logger: logger}
	h.status.Store(&netinfo.HTTPS{State: "esperando"})
	return h, nil
}

// Listener devuelve el listener TLS; antes de tener certificado, los
// handshakes fallan (y el host sigue por HTTP).
func (h *lazyHTTPS) Listener() net.Listener {
	return tls.NewListener(h.ln, &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			if m := h.mgr.Load(); m != nil {
				return m.TLSConfig(), nil
			}
			return nil, errors.New("todavía no hay certificado")
		},
	})
}

// Wrap atiende los desafíos HTTP-01 en el puerto HTTP del host.
func (h *lazyHTTPS) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if m := h.mgr.Load(); m != nil {
			m.HTTPHandler(next).ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// Start pide el certificado para names (si vacío, los de opts).
func (h *lazyHTTPS) Start(ctx context.Context, names []string) {
	if len(h.opts.Names) > 0 {
		names = h.opts.Names
	}
	if len(names) == 0 {
		h.set(&netinfo.HTTPS{State: "error", Error: "no hay una IP pública alcanzable: pasá --https-name"})
		return
	}
	url := tlsauto.URL(names[0], 443)
	roots, err := acmeRoots()
	if err != nil {
		h.set(&netinfo.HTTPS{URL: url, State: "error", Error: err.Error()})
		return
	}
	m, err := tlsauto.New(tlsauto.Options{
		Names: names, CA: h.opts.CA, Email: h.opts.Email, DataDir: h.dataDir,
		HTTPSPort: h.port, HTTPPort: h.httpPort, ListenHost: h.bindHost, Logger: h.logger,
		TrustedRoots: roots,
	})
	if err != nil {
		h.set(&netinfo.HTTPS{URL: url, State: "error", Error: err.Error()})
		return
	}
	m.OnChange(func(st tlsauto.Status) {
		h.set(&netinfo.HTTPS{URL: url, State: st.State, NotAfter: st.NotAfter, Error: st.Error})
	})
	h.set(&netinfo.HTTPS{URL: url, State: "obteniendo"})
	h.mgr.Store(m)
	_ = m.Start(ctx) // un error queda en el estado
}

func (h *lazyHTTPS) set(st *netinfo.HTTPS) {
	old := h.status.Swap(st)
	if h.onChange != nil && (old == nil || old.State != st.State) {
		h.onChange()
	}
}

// acmeRoots lee $BGH_ACME_CA_ROOT (PEM), para probar contra una CA de
// prueba como Pebble. Sin la variable se usan las raíces del sistema.
func acmeRoots() (*x509.CertPool, error) {
	p := os.Getenv("BGH_ACME_CA_ROOT")
	if p == "" {
		return nil, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("BGH_ACME_CA_ROOT: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(b) {
		return nil, errors.New("BGH_ACME_CA_ROOT no tiene certificados PEM")
	}
	return pool, nil
}

// autoNames son las IPs públicas que el diagnóstico encontró alcanzables.
func autoNames(in netinfo.Info) []string {
	var out []string
	for _, e := range []*netinfo.Endpoint{in.IPv4, in.IPv6} {
		if e == nil || e.Status != netinfo.StatusReachable {
			continue
		}
		host := strings.TrimPrefix(e.URL, "http://")
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		out = append(out, strings.Trim(host, "[]"))
	}
	return out
}
