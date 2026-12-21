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
	"time"

	"github.com/calli97/Boardgames-host/internal/config"
	"github.com/calli97/Boardgames-host/internal/netcheck"
	"github.com/calli97/Boardgames-host/internal/netinfo"
	"github.com/calli97/Boardgames-host/internal/tlsauto"
)

// httpsFlags son las opciones de HTTPS automático comunes a start y relay.
type httpsFlags struct {
	on      *bool
	off     *bool
	addr    *string
	names   *string
	ca      *string
	email   *string
	staging *bool
}

func addHTTPSFlags(fs *flag.FlagSet, defAddr string) httpsFlags {
	return httpsFlags{
		on:      fs.Bool("https", false, "exigir HTTPS: avisar como error si no sale el certificado (HTTPS ya está activo por defecto)"),
		off:     fs.Bool("no-https", false, "no pedir certificado ni atender HTTPS"),
		addr:    fs.String("https-addr", "", "dónde atender HTTPS (default "+defAddr+"; desde internet tiene que llegar por el 443)"),
		names:   fs.String("https-name", "", "IPs o dominios del certificado, separados por coma (default: la IP pública alcanzable)"),
		ca:      fs.String("acme-ca", "", "directorio ACME (default Let's Encrypt)"),
		email:   fs.String("acme-email", "", "email para avisos de Let's Encrypt (opcional)"),
		staging: fs.Bool("acme-staging", false, "usar el entorno de prueba de Let's Encrypt (certificados no confiables)"),
	}
}

type httpsOpts struct {
	// Explicit: lo pidió el usuario (--https, https = true o nombres dados).
	// Si no, es el HTTPS por defecto: se activa solo si hay una IPv4
	// pública y no molesta si no.
	Explicit bool
	Addr     string
	Names    []string
	CA       string
	Email    string
}

func (f httpsFlags) resolve(cfg config.Config, defAddr string, byDefault bool) (*httpsOpts, error) {
	if *f.on && *f.off {
		return nil, errors.New("--https y --no-https no van juntos")
	}
	cfgOn := cfg.HTTPS != nil && *cfg.HTTPS
	cfgOff := cfg.HTTPS != nil && !*cfg.HTTPS
	if *f.off || (cfgOff && !*f.on) || (!byDefault && !*f.on && !cfgOn) {
		return nil, nil
	}
	o := &httpsOpts{
		Explicit: *f.on || cfgOn,
		Addr:     firstNonEmpty(*f.addr, cfg.HTTPSAddr, defAddr),
		CA:       firstNonEmpty(*f.ca, cfg.ACMECA),
		Email:    firstNonEmpty(*f.email, cfg.ACMEEmail),
		Names:    cfg.HTTPSNames,
	}
	if *f.names != "" {
		o.Names = nil
		for _, n := range strings.Split(*f.names, ",") {
			if n = strings.TrimSpace(n); n != "" {
				o.Names = append(o.Names, n)
			}
		}
	}
	if len(o.Names) > 0 {
		o.Explicit = true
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
	names    atomic.Pointer[[]string]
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

// Wrap atiende los desafíos HTTP-01 en el puerto HTTP del host y, con el
// certificado vigente, manda a HTTPS a quien entró por HTTP a la dirección
// pública (los de la red local siguen por HTTP).
func (h *lazyHTTPS) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := h.mgr.Load()
		if m == nil {
			next.ServeHTTP(w, r)
			return
		}
		if target := h.redirect(r); target != "" {
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		m.HTTPHandler(next).ServeHTTP(w, r)
	})
}

func (h *lazyHTTPS) redirect(r *http.Request) string {
	if r.TLS != nil || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		return ""
	}
	if st := h.status.Load(); st == nil || st.State != "ok" || time.Now().After(st.NotAfter) {
		return ""
	}
	p := r.URL.Path
	if strings.HasPrefix(p, "/.well-known/") || strings.HasPrefix(p, "/api/") || p == "/ws" || strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return ""
	}
	host := r.Host
	if hh, _, err := net.SplitHostPort(host); err == nil {
		host = hh
	}
	host = strings.Trim(host, "[]")
	names := h.names.Load()
	if names == nil {
		return ""
	}
	for _, n := range *names {
		if strings.EqualFold(n, host) {
			return tlsauto.URL(n, 443) + r.URL.RequestURI()
		}
	}
	return ""
}

// Start pide el certificado para names (si vacío, los de opts).
func (h *lazyHTTPS) Start(ctx context.Context, names []string) {
	if len(h.opts.Names) > 0 {
		names = h.opts.Names
	}
	if len(names) == 0 {
		if h.opts.Explicit {
			h.set(&netinfo.HTTPS{State: "error", Error: "no hay una IP pública alcanzable: pasá --https-name"})
		} else {
			h.set(&netinfo.HTTPS{State: "no-disponible", Error: "no se encontró una IPv4 pública (con --https-name se puede indicar)"})
		}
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
	h.names.Store(&names)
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

// autoNames elige la IPv4 pública para el certificado: si el diagnóstico
// la probó alcanzable, o si no se pudo probar y el router no está detrás de
// CGNAT ni de otro NAT (si no llega, Let's Encrypt falla y se sigue por
// HTTP). La IPv6 no se usa sola: el 443 de la IPv6 suele ser de otra cosa.
func autoNames(in netinfo.Info) []string {
	e := in.IPv4
	if e == nil {
		return nil
	}
	switch {
	case e.Status == netinfo.StatusReachable:
	case e.Status == netinfo.StatusUnknown &&
		(in.Verdict == netcheck.VerdictPublicDirect || in.Verdict == netcheck.VerdictNATPublic || in.Verdict == netcheck.VerdictNATUnknown):
	default:
		return nil
	}
	host := strings.TrimPrefix(e.URL, "http://")
	if hh, _, err := net.SplitHostPort(host); err == nil {
		host = hh
	}
	return []string{host}
}
