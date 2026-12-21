// Package pebble levanta una CA de ACME de prueba (Pebble, de Let's
// Encrypt) dentro del proceso, para los tests de HTTPS. Solo lo importan
// tests: no entra en el binario.
package pebble

import (
	"crypto/x509"
	"encoding/pem"
	"io"
	"log"
	"net/http/httptest"
	"testing"

	"github.com/letsencrypt/pebble/v2/ca"
	"github.com/letsencrypt/pebble/v2/db"
	"github.com/letsencrypt/pebble/v2/va"
	"github.com/letsencrypt/pebble/v2/wfe"
)

// CA es una Pebble corriendo.
type CA struct {
	// Directory es la URL del directorio ACME.
	Directory string
	// ACMERoots: confiar en esto para hablar con la CA (ACMERootPEM, en PEM).
	ACMERoots   *x509.CertPool
	ACMERootPEM []byte
	// IssuerRoots: confiar en esto para verificar los certificados emitidos.
	IssuerRoots *x509.CertPool
}

// Start levanta Pebble. httpPort y tlsPort son los puertos donde el
// validador busca los desafíos HTTP-01 y TLS-ALPN-01. Perfiles: "default"
// (90 días) y "shortlived" (160 h), como Let's Encrypt.
func Start(t testing.TB, httpPort, tlsPort int) *CA {
	t.Helper()
	t.Setenv("PEBBLE_VA_NOSLEEP", "1")
	t.Setenv("PEBBLE_WFE_NONCEREJECT", "0")
	t.Setenv("PEBBLE_AUTHZREUSE", "0")
	logger := log.New(io.Discard, "", 0)
	store := db.NewMemoryStore()
	c := ca.New(logger, store, "", "ecdsa", 0, 1, map[string]ca.Profile{
		"default":    {Description: "90 días", ValidityPeriod: 90 * 24 * 3600},
		"shortlived": {Description: "160 horas", ValidityPeriod: 160 * 3600},
	})
	v := va.New(logger, httpPort, tlsPort, false, "", store)
	w := wfe.New(logger, store, v, c, nil, false, false, 0, 0)
	srv := httptest.NewTLSServer(w.Handler())
	t.Cleanup(srv.Close)
	acme := x509.NewCertPool()
	acme.AddCert(srv.Certificate())
	issuer := x509.NewCertPool()
	issuer.AddCert(c.GetRootCert(0).Cert)
	rootPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	return &CA{Directory: srv.URL + "/dir", ACMERoots: acme, ACMERootPEM: rootPEM, IssuerRoots: issuer}
}
