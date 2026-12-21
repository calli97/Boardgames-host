package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync/atomic"

	"github.com/calli97/Boardgames-host/internal/config"
	"github.com/calli97/Boardgames-host/internal/relay"
	"github.com/calli97/Boardgames-host/internal/tlsauto"
)

// cmdRelay corre el relay en una máquina con IP pública (D-17).
func cmdRelay(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("relay", stderr)
	listen := fs.String("listen", ":8080", "dónde atienden a los jugadores (p. ej. :80)")
	tunnel := fs.String("tunnel", ":7000", "dónde se conecta el host")
	token := fs.String("token", "", "token compartido con el host (default $BGH_RELAY_TOKEN)")
	publicURL := fs.String("public-url", "", "URL para los jugadores, si hay un dominio (p. ej. http://juegos.ejemplo.com)")
	debug := fs.Bool("debug", false, "logs detallados")
	dataFlag := fs.String("data", "", "carpeta para los certificados (default $BGH_DATA o ~/.local/share/boardgames-host)")
	hf := addHTTPSFlags(fs, ":443")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ho, err := hf.resolve(config.Config{}, ":443", false)
	if err != nil {
		return err
	}
	if ho != nil && len(ho.Names) == 0 {
		return errors.New("con --https en el relay hace falta --https-name: la IP pública o el dominio de esta máquina")
	}
	tok := firstNonEmpty(*token, os.Getenv("BGH_RELAY_TOKEN"))
	if len(tok) < relay.MinTokenLen {
		b := make([]byte, 24)
		_, _ = rand.Read(b)
		return fmt.Errorf("falta --token (mínimo %d caracteres). Por ejemplo: --token %s",
			relay.MinTokenLen, base64.RawURLEncoding.EncodeToString(b))
	}
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))

	pub, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("no se pudo escuchar en %s: %w", *listen, err)
	}
	tun, err := net.Listen("tcp", *tunnel)
	if err != nil {
		pub.Close()
		return fmt.Errorf("no se pudo escuchar en %s: %w", *tunnel, err)
	}
	s := &relay.Server{Token: tok, PublicURL: *publicURL, Logger: logger}
	pubPort := pub.Addr().(*net.TCPAddr).Port
	tunPort := tun.Addr().(*net.TCPAddr).Port
	fmt.Fprintf(stdout, "Relay de BoardGames escuchando.\n  Jugadores: puerto %d\n  Túnel:     puerto %d\n"+
		"En el host, detrás del NAT:\n  bgh start --relay <IP-o-nombre-de-esta-máquina>:%d --relay-token <el mismo token>\n",
		pubPort, tunPort, tunPort)

	errc := make(chan error, 3)
	go func() { errc <- s.ServeTunnel(ctx, tun, pubPort) }()
	go func() { errc <- s.ServePublic(ctx, pub) }()

	// HTTPS (D-10): el relay tiene la IP pública, así que el certificado es
	// suyo. Termina TLS acá y manda HTTP por el túnel (que ya va cifrado).
	// El puerto HTTP sigue andando si el certificado no sale.
	if ho != nil {
		hl, err := net.Listen("tcp", ho.Addr)
		if err != nil {
			return fmt.Errorf("no se pudo escuchar HTTPS en %s: %w", ho.Addr, err)
		}
		hostOnly, _, _ := net.SplitHostPort(ho.Addr)
		roots, err := acmeRoots()
		if err != nil {
			hl.Close()
			return err
		}
		m, err := tlsauto.New(tlsauto.Options{
			TrustedRoots: roots,
			Names:        ho.Names, CA: ho.CA, Email: ho.Email,
			DataDir:   firstNonEmpty(*dataFlag, os.Getenv("BGH_DATA"), config.DefaultDataDir()),
			HTTPSPort: hl.Addr().(*net.TCPAddr).Port, ListenHost: hostOnly,
			Logger: logger, NextProtos: []string{"http/1.1"},
		})
		if err != nil {
			hl.Close()
			return err
		}
		url := tlsauto.URL(ho.Names[0], 443)
		var last atomic.Value
		m.OnChange(func(st tlsauto.Status) {
			if last.Swap(st.State) == st.State {
				return
			}
			switch st.State {
			case "ok":
				fmt.Fprintf(stdout, "HTTPS listo: %s (certificado hasta %s)\n", url, st.NotAfter.Local().Format("02/01 15:04"))
				if *publicURL == "" {
					s.SetPublicURL(url)
				}
			case "error":
				fmt.Fprintf(stdout, "⚠ HTTPS: no salió el certificado (%s). Los jugadores siguen entrando por HTTP; se reintenta solo.\n", st.Error)
			}
		})
		go func() { errc <- s.ServePublicTLS(ctx, hl, m.TLSConfig()) }()
		fmt.Fprintf(stdout, "HTTPS: pidiendo certificado para %s…\n", strings.Join(ho.Names, ", "))
		_ = m.Start(ctx)
	}
	err = <-errc
	if ctx.Err() == nil && err != nil {
		return err
	}
	return nil
}
