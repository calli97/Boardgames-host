// Package relay implementa el modo relay (D-17): un `bgh relay` en una
// máquina con IP pública recibe las conexiones de los jugadores y las pasa
// por un túnel al host, que está detrás de NAT/CGNAT y se conecta hacia
// afuera.
//
// Túnel: TCP + TLS 1.3 con un certificado autofirmado del relay. No se
// verifica el certificado: la autenticación es mutua y sale del token
// compartido, atado a la sesión TLS (channel binding con
// ExportKeyingMaterial). Cada lado manda HMAC-SHA256(token, rol || ekm);
// un intermediario tendría dos sesiones TLS distintas, con otro ekm, y no
// puede calcular el HMAC sin el token. El token nunca viaja.
//
// Encima del TLS va yamux: cada conexión de un jugador es un stream que el
// relay abre hacia el host. El relay reenvía bytes TCP sin mirar HTTP, así
// que andan HTTP y WebSocket por igual. Al principio de cada stream va la
// dirección real del jugador; el host la usa como RemoteAddr de la conexión
// (no es un header HTTP, así que un jugador no la puede falsear).
package relay

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/hashicorp/yamux"
)

const (
	magic         = "BGHR"
	protoVersion  = 1
	exporterLabel = "EXPORTER-bgh-relay-v1"
	// MinTokenLen es el largo mínimo del token compartido.
	MinTokenLen = 16

	statusOK         = 0
	statusBadToken   = 1
	statusBadVersion = 2

	handshakeTimeout = 10 * time.Second
	// helloMarker en lugar de una dirección: el stream trae un Hello nuevo.
	helloMarker = "!hello"
	keepAlive   = 15 * time.Second
)

// Hello es lo que el relay le cuenta al host al conectarse.
type Hello struct {
	// PublicURL es la URL para los jugadores, si el relay la conoce
	// (--public-url). Si no, el host la arma con el nombre del relay.
	PublicURL string `json:"publicURL,omitempty"`
	// Port es el puerto público del relay.
	Port int `json:"port"`
}

var (
	// ErrBadToken: el otro lado no tiene el mismo token.
	ErrBadToken = errors.New("el token del relay no coincide")
	// ErrBadVersion: versiones del protocolo distintas.
	ErrBadVersion = errors.New("el relay usa otra versión del protocolo: actualizá bgh en los dos lados")
)

func proof(token, role string, ekm []byte) []byte {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte(role))
	m.Write(ekm)
	return m.Sum(nil)
}

func exporter(c *tls.Conn) ([]byte, error) {
	st := c.ConnectionState()
	return st.ExportKeyingMaterial(exporterLabel, nil, 32)
}

func yamuxConfig() *yamux.Config {
	c := yamux.DefaultConfig()
	c.EnableKeepAlive = true
	c.KeepAliveInterval = keepAlive
	c.ConnectionWriteTimeout = 10 * time.Second
	c.StreamOpenTimeout = 15 * time.Second
	c.AcceptBacklog = 256
	c.LogOutput = io.Discard
	return c
}

// hostHandshake corre del lado del host sobre un TLS ya conectado.
func hostHandshake(c *tls.Conn, token string) (Hello, error) {
	var h Hello
	_ = c.SetDeadline(time.Now().Add(handshakeTimeout))
	defer c.SetDeadline(time.Time{})
	if err := c.Handshake(); err != nil {
		return h, err
	}
	ekm, err := exporter(c)
	if err != nil {
		return h, err
	}
	msg := append([]byte(magic), protoVersion)
	msg = append(msg, proof(token, "host", ekm)...)
	if _, err := c.Write(msg); err != nil {
		return h, err
	}
	var st [1]byte
	if _, err := io.ReadFull(c, st[:]); err != nil {
		return h, fmt.Errorf("el relay cortó durante el saludo: %w", err)
	}
	switch st[0] {
	case statusOK:
	case statusBadToken:
		return h, ErrBadToken
	case statusBadVersion:
		return h, ErrBadVersion
	default:
		return h, fmt.Errorf("respuesta desconocida del relay (%d)", st[0])
	}
	var rest [32 + 2]byte
	if _, err := io.ReadFull(c, rest[:]); err != nil {
		return h, err
	}
	if !hmac.Equal(rest[:32], proof(token, "relay", ekm)) {
		return h, errors.New("el relay no demostró tener el token (¿alguien en el medio?)")
	}
	n := binary.BigEndian.Uint16(rest[32:])
	body := make([]byte, n)
	if _, err := io.ReadFull(c, body); err != nil {
		return h, err
	}
	if err := json.Unmarshal(body, &h); err != nil {
		return h, fmt.Errorf("saludo del relay inválido: %w", err)
	}
	return h, nil
}

// relayHandshake corre del lado del relay sobre un TLS recién aceptado.
func relayHandshake(c *tls.Conn, token string, hello Hello) error {
	_ = c.SetDeadline(time.Now().Add(handshakeTimeout))
	defer c.SetDeadline(time.Time{})
	if err := c.Handshake(); err != nil {
		return err
	}
	ekm, err := exporter(c)
	if err != nil {
		return err
	}
	var msg [len(magic) + 1 + 32]byte
	if _, err := io.ReadFull(c, msg[:]); err != nil {
		return err
	}
	if string(msg[:len(magic)]) != magic {
		return errors.New("no es un host de bgh")
	}
	if msg[len(magic)] != protoVersion {
		_, _ = c.Write([]byte{statusBadVersion})
		return ErrBadVersion
	}
	if !hmac.Equal(msg[len(magic)+1:], proof(token, "host", ekm)) {
		time.Sleep(time.Second) // frena un poco a quien prueba tokens
		_, _ = c.Write([]byte{statusBadToken})
		return ErrBadToken
	}
	body, _ := json.Marshal(hello)
	var out bytes.Buffer
	out.WriteByte(statusOK)
	out.Write(proof(token, "relay", ekm))
	_ = binary.Write(&out, binary.BigEndian, uint16(len(body)))
	out.Write(body)
	_, err = c.Write(out.Bytes())
	return err
}

// writeAddr y readAddr: la dirección del jugador al principio de cada stream.
func writeAddr(w io.Writer, addr string) error {
	if len(addr) > 255 {
		return errors.New("dirección demasiado larga")
	}
	_, err := w.Write(append([]byte{byte(len(addr))}, addr...))
	return err
}

func readAddr(r io.Reader) (string, error) {
	var n [1]byte
	if _, err := io.ReadFull(r, n[:]); err != nil {
		return "", err
	}
	b := make([]byte, n[0])
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return string(b), nil
}

// pipe copia en los dos sentidos hasta que ambos terminan. Cuando un
// sentido termina, el otro tiene 30 s para cerrar antes de cortar todo.
func pipe(a, b net.Conn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		closeWrite(dst)
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
	t := time.NewTimer(30 * time.Second)
	defer t.Stop()
	select {
	case <-done:
		a.Close()
		b.Close()
	case <-t.C:
		a.Close()
		b.Close()
		<-done
	}
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		return
	}
	if s, ok := c.(*yamux.Stream); ok {
		_ = s.Close() // en yamux, Close es medio cierre: manda FIN y sigue leyendo
		return
	}
	_ = c.Close()
}
