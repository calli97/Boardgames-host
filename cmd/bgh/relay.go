package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"

	"github.com/calli97/Boardgames-host/internal/relay"
)

// cmdRelay corre el relay en una máquina con IP pública (D-17).
func cmdRelay(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("relay", stderr)
	listen := fs.String("listen", ":8080", "dónde atienden a los jugadores (p. ej. :80)")
	tunnel := fs.String("tunnel", ":7000", "dónde se conecta el host")
	token := fs.String("token", "", "token compartido con el host (default $BGH_RELAY_TOKEN)")
	publicURL := fs.String("public-url", "", "URL para los jugadores, si hay un dominio (p. ej. http://juegos.ejemplo.com)")
	debug := fs.Bool("debug", false, "logs detallados")
	if err := fs.Parse(args); err != nil {
		return err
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

	errc := make(chan error, 2)
	go func() { errc <- s.ServeTunnel(ctx, tun, pubPort) }()
	go func() { errc <- s.ServePublic(ctx, pub) }()
	err = <-errc
	if ctx.Err() == nil && err != nil {
		return err
	}
	return nil
}
