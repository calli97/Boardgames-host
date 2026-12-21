// bgh es el binario único del host de BoardGames: servidor, diagnóstico de
// red y modo probe, todo en el mismo ejecutable.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/calli97/Boardgames-host/internal/netcheck"
	"github.com/calli97/Boardgames-host/internal/netinfo"
	"github.com/calli97/Boardgames-host/internal/server"
	"github.com/calli97/Boardgames-host/internal/version"
	"github.com/calli97/Boardgames-host/web"
)

const usage = `bgh — BoardGames Host

Uso:
  bgh start     [--addr :8080] [--probe URL] [--token X] [--no-netcheck]
                                        levanta el host (front + API en un puerto)
                                        y muestra el cartel con las URLs para entrar
  bgh netcheck  [--port 8080] [--probe URL] [--json] [-v]
                                        diagnostica IPv4 pública / CGNAT / IPv6 y el puerto
  bgh probe     [--listen :7070] [--token X]
                                        corre el servicio de prueba de puerto (en una VPS)
  bgh version                           muestra la versión

Variables de entorno:
  BGH_PROBE_URL, BGH_PROBE_TOKEN        valores por defecto de --probe y --token
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return errors.New("falta el subcomando")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "start":
		return cmdStart(ctx, args[1:], stdout, stderr)
	case "netcheck":
		return cmdNetcheck(ctx, args[1:], stdout, stderr)
	case "probe":
		return cmdProbe(ctx, args[1:], stderr)
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "bgh %s (hostApi %s)\n", version.Version, version.HostAPI)
		return nil
	case "help", "--help", "-h":
		fmt.Fprint(stdout, usage)
		return nil
	default:
		fmt.Fprint(stderr, usage)
		return fmt.Errorf("subcomando desconocido %q", args[0])
	}
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("bgh "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}

func cmdStart(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("start", stderr)
	addr := fs.String("addr", ":8080", "dirección y puerto donde escuchar")
	debug := fs.Bool("debug", false, "logs detallados")
	probe := fs.String("probe", os.Getenv("BGH_PROBE_URL"), "URL de un `bgh probe` para probar si se llega desde internet")
	token := fs.String("token", os.Getenv("BGH_PROBE_TOKEN"), "token del probe, si lo pide")
	noNetcheck := fs.Bool("no-netcheck", false, "no diagnosticar la red al arrancar")
	if err := fs.Parse(args); err != nil {
		return err
	}
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))
	logger.Info("BoardGames Host arrancando", "version", version.Version, "addr", *addr)

	nonce := netcheck.NewNonce()
	var info atomic.Pointer[netinfo.Info]
	info.Store(&netinfo.Info{Pending: !*noNetcheck, Disabled: *noNetcheck})

	onListen := func(a net.Addr) {
		bindHost, _, _ := net.SplitHostPort(*addr)
		port := a.(*net.TCPAddr).Port
		local, _ := netcheck.LocalAddrs()
		first := &netinfo.Info{Port: port, Local: netinfo.LocalURLs(bindHost, port, local), Pending: !*noNetcheck, Disabled: *noNetcheck}
		info.Store(first)
		if *noNetcheck {
			fmt.Fprint(stdout, first.Banner(version.Version, ""))
			return
		}
		go func() { // D-15: el diagnóstico no frena el arranque
			rep := netcheck.Run(ctx, netcheck.Options{Port: port, ProbeURL: *probe, ProbeToken: *token, ProbeNonce: nonce})
			if ctx.Err() != nil {
				return
			}
			in := netinfo.FromReport(rep, bindHost, port)
			info.Store(&in)
			fmt.Fprint(stdout, in.Banner(version.Version, ""))
		}()
	}
	return server.Run(ctx, server.Config{
		Addr: *addr, Static: web.Dist(), Logger: logger,
		ProbeNonce: nonce,
		NetInfo:    func() any { return info.Load() },
		OnListen:   onListen,
	})
}

func cmdNetcheck(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("netcheck", stderr)
	port := fs.Int("port", 8080, "puerto del host a probar")
	probe := fs.String("probe", os.Getenv("BGH_PROBE_URL"), "URL de un `bgh probe` para la prueba de alcanzabilidad")
	token := fs.String("token", os.Getenv("BGH_PROBE_TOKEN"), "token del probe, si lo pide")
	asJSON := fs.Bool("json", false, "salida en JSON")
	verbose := fs.Bool("v", false, "mostrar el detalle de cada consulta")
	offline := fs.Bool("offline", false, "no consultar servicios externos (solo LAN y router)")
	timeout := fs.Duration("timeout", 4*time.Second, "tiempo máximo por consulta externa")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !*asJSON {
		fmt.Fprintln(stderr, "Diagnosticando la red… (unos segundos)")
	}
	rep := netcheck.Run(ctx, netcheck.Options{
		Port: *port, ProbeURL: *probe, ProbeToken: *token,
		Timeout: *timeout, Offline: *offline,
	})
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	rep.WriteText(stdout, *verbose)
	return nil
}

func cmdProbe(ctx context.Context, args []string, stderr io.Writer) error {
	fs := newFlags("probe", stderr)
	listen := fs.String("listen", ":7070", "dirección donde escuchar")
	token := fs.String("token", os.Getenv("BGH_PROBE_TOKEN"), "exigir este token (recomendado)")
	trustProxy := fs.Bool("trust-proxy", false, "tomar la IP de X-Real-IP / X-Forwarded-For (solo detrás de un proxy propio)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	if *token == "" {
		logger.Warn("probe sin token: cualquiera puede usarlo para probar su propio puerto")
	}
	srv := &http.Server{
		Addr:              *listen,
		Handler:           netcheck.ProbeHandler(netcheck.ProbeServerConfig{Token: *token, TrustProxy: *trustProxy, Logger: logger}),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		<-ctx.Done()
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	logger.Info("probe escuchando", "addr", *listen)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
