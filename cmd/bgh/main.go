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

	"github.com/calli97/Boardgames-host/internal/auth"
	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/gameengine"
	"github.com/calli97/Boardgames-host/internal/installer"
	"github.com/calli97/Boardgames-host/internal/netcheck"
	"github.com/calli97/Boardgames-host/internal/netinfo"
	"github.com/calli97/Boardgames-host/internal/relay"
	"github.com/calli97/Boardgames-host/internal/room"
	"github.com/calli97/Boardgames-host/internal/server"
	"github.com/calli97/Boardgames-host/internal/version"
	"github.com/calli97/Boardgames-host/web"
)

const usage = `bgh — BoardGames Host

Uso:
  bgh init      [--admin U --password-stdin] [--addr :8080] [--force]
                                        configuración inicial: admin, contraseña, puerto
  bgh start     [--addr :8080] [--probe URL] [--token X] [--no-netcheck]
                [--relay host:7000 --relay-token X]
                                        levanta el host (front + API en un puerto)
                                        y muestra el cartel con las URLs para entrar
  bgh admin reset-password <usuario> [--password-stdin]
                                        cambia la contraseña de un usuario
  bgh netcheck  [--port 8080] [--probe URL] [--json] [-v]
                                        diagnostica IPv4 pública / CGNAT / IPv6 y el puerto
  bgh probe     [--listen :7070] [--token X]
                                        corre el servicio de prueba de puerto (en una VPS)
  bgh relay     [--listen :8080] [--tunnel :7000] --token X [--public-url URL]
                                        corre el relay en una máquina con IP pública,
                                        para hostear detrás de CGNAT
  bgh validate  <carpeta o .zip>        revisa un juego como al instalarlo y carga su
                                        logic.js en goja (para autores de juegos)
  bgh service install|uninstall|status [--system]
                                        corre bgh como servicio de systemd (de usuario,
                                        o de sistema con --system y sudo)
  bgh update    [--check] [--version vX.Y.Z] [--yes]
                                        actualiza bgh: hace un backup, reinicia el
                                        servicio y vuelve atrás solo si algo falla
  bgh update --rollback                 vuelve a la versión (y la base) del último backup
  bgh version                           muestra la versión

Opciones comunes de init, start y admin:
  --config ARCHIVO   default $BGH_CONFIG o ~/.config/boardgames-host/config.toml
  --data CARPETA     default $BGH_DATA, la del config o ~/.local/share/boardgames-host

Variables de entorno:
  BGH_CONFIG, BGH_DATA                  rutas de config y datos
  BGH_PROBE_URL, BGH_PROBE_TOKEN        valores por defecto de --probe y --token
  BGH_RELAY, BGH_RELAY_TOKEN            valores por defecto de --relay y --relay-token
`

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return errors.New("falta el subcomando")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "init":
		return cmdInit(ctx, args[1:], stdin, stdout, stderr)
	case "start":
		return cmdStart(ctx, args[1:], stdout, stderr)
	case "admin":
		return cmdAdmin(ctx, args[1:], stdin, stdout, stderr)
	case "netcheck":
		return cmdNetcheck(ctx, args[1:], stdout, stderr)
	case "probe":
		return cmdProbe(ctx, args[1:], stderr)
	case "validate":
		return cmdValidate(args[1:], stdout, stderr)
	case "relay":
		return cmdRelay(ctx, args[1:], stdout, stderr)
	case "service":
		return cmdService(args[1:], stdout, stderr, defaultServiceEnv)
	case "update":
		return cmdUpdate(ctx, args[1:], stdin, stdout, stderr, defaultUpdateEnv())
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
	pf := addPathFlags(fs)
	addrFlag := fs.String("addr", "", "dirección y puerto donde escuchar (default: el del config, o :8080)")
	debug := fs.Bool("debug", false, "logs detallados")
	probeFlag := fs.String("probe", "", "URL de un `bgh probe` para probar si se llega desde internet (default $BGH_PROBE_URL o el del config)")
	tokenFlag := fs.String("token", "", "token del probe, si lo pide (default $BGH_PROBE_TOKEN o el del config)")
	noNetcheck := fs.Bool("no-netcheck", false, "no diagnosticar la red al arrancar")
	relayFlag := fs.String("relay", "", "host:puerto del túnel de un `bgh relay`, para jugar detrás de CGNAT (default $BGH_RELAY o el del config)")
	relayTokenFlag := fs.String("relay-token", "", "token compartido con el relay (default $BGH_RELAY_TOKEN o el del config)")
	hf := addHTTPSFlags(fs, ":8443")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, cfg, _, err := pf.load()
	if err != nil {
		return err
	}
	httpsOpt, err := hf.resolve(cfg, ":8443", true)
	if err != nil {
		return err
	}
	relayAddr := firstNonEmpty(*relayFlag, os.Getenv("BGH_RELAY"), cfg.Relay)
	relayToken := firstNonEmpty(*relayTokenFlag, os.Getenv("BGH_RELAY_TOKEN"), cfg.RelayToken)
	if relayAddr != "" {
		if _, _, err := net.SplitHostPort(relayAddr); err != nil {
			return fmt.Errorf("--relay tiene que ser host:puerto (p. ej. mi-vps.com:7000): %w", err)
		}
		if len(relayToken) < relay.MinTokenLen {
			return fmt.Errorf("con --relay hace falta --relay-token (el mismo del relay, mínimo %d caracteres)", relay.MinTokenLen)
		}
	}
	addr := firstNonEmpty(*addrFlag, cfg.Addr, ":8080")
	probe := firstNonEmpty(*probeFlag, os.Getenv("BGH_PROBE_URL"), cfg.ProbeURL)
	token := firstNonEmpty(*tokenFlag, os.Getenv("BGH_PROBE_TOKEN"), cfg.ProbeToken)

	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))

	g, err := openExisting(ctx, cfg.DataDir)
	if err != nil {
		return err
	}
	defer db.Close(g)
	store := auth.NewStore(g)
	admin, err := store.FirstAdmin(ctx)
	if errors.Is(err, auth.ErrNotFound) {
		return fmt.Errorf("no hay ningún usuario admin en %s: corré `bgh init` primero", cfg.DataDir)
	}
	if err != nil {
		return err
	}
	_ = store.PurgeExpired(ctx)
	logger.Info("BoardGames Host arrancando", "version", version.Version, "addr", addr, "data", cfg.DataDir)

	// Instalador de juegos desde GitHub (D-12, D-13) y motor de partidas (D-11).
	inst := &installer.Installer{DB: g, DataDir: cfg.DataDir, HostAPI: version.HostAPI, Logger: logger,
		Token: os.Getenv("GITHUB_TOKEN"), APIBase: os.Getenv("BGH_GITHUB_API")}
	engine := &gameengine.Engine{DB: g, Logger: logger, Packages: inst}
	rm := room.New(room.Config{Installer: inst, Engine: engine.ForRoom(), ServerVersion: version.Version, Logger: logger})
	if err := engine.RestoreInto(ctx, rm); err != nil && !errors.Is(err, gameengine.ErrNoActive) {
		logger.Warn("no se pudo preparar la partida que estaba en curso", "err", err)
	}

	nonce := netcheck.NewNonce()
	var info atomic.Pointer[netinfo.Info]
	info.Store(&netinfo.Info{Pending: !*noNetcheck, Disabled: *noNetcheck})
	var relayInfo atomic.Pointer[netinfo.Relay]
	var hs *lazyHTTPS
	snapshot := func() netinfo.Info {
		in := *info.Load()
		in.Relay = relayInfo.Load()
		if hs != nil {
			in.HTTPS = hs.status.Load()
		}
		return in
	}
	banner := func() { in := snapshot(); fmt.Fprint(stdout, in.Banner(version.Version, admin.Username)) }
	var extra []net.Listener

	// HTTPS automático (D-10), opcional: listener propio con certificado de
	// Let's Encrypt; el HTTP sigue andando (red local y si falla el certificado).
	if httpsOpt != nil {
		if hs, err = openHTTPS(httpsOpt, cfg.DataDir, logger); err != nil {
			if httpsOpt.Explicit {
				return err
			}
			// HTTPS por defecto: si el puerto está ocupado, se sigue sin HTTPS.
			logger.Warn("https: no se pudo abrir el puerto; se sigue solo por HTTP (usá --https-addr o --no-https)", "err", err)
			hs = nil
		} else {
			extra = append(extra, hs.Listener())
		}
	}

	// Modo relay (D-17): conexión saliente al relay; los jugadores llegan
	// por el túnel al mismo servidor HTTP.
	var rc *relay.Client
	if relayAddr != "" {
		relayInfo.Store(&netinfo.Relay{Addr: relayAddr})
		var lastURL atomic.Value
		rc = &relay.Client{Addr: relayAddr, Token: relayToken, Logger: logger,
			OnState: func(url string, err error) {
				r := &netinfo.Relay{Addr: relayAddr, URL: url, Connected: url != ""}
				if err != nil {
					r.Error = err.Error()
				}
				relayInfo.Store(r)
				if url != "" && lastURL.Swap(url) != url {
					banner() // primera conexión (o URL nueva): el cartel con la URL del relay
				}
			}}
		extra = append(extra, rc.Listener())
	}

	var startHTTPS func([]string)
	onListen := func(a net.Addr) {
		bindHost, _, _ := net.SplitHostPort(addr)
		port := a.(*net.TCPAddr).Port
		local, _ := netcheck.LocalAddrs()
		info.Store(&netinfo.Info{Port: port, Local: netinfo.LocalURLs(bindHost, port, local), Pending: !*noNetcheck, Disabled: *noNetcheck})
		if rc != nil {
			go func() {
				if err := rc.Run(ctx); err != nil {
					logger.Error("relay: no se pudo conectar; el host sigue andando solo en la red local", "err", err)
				}
			}()
		}
		if hs != nil {
			hs.httpPort = port
			var quiet atomic.Bool // durante Start, el cartel lo imprime quien llamó
			hs.onChange = func() {
				if st := hs.status.Load(); !quiet.Load() && (st.State == "ok" || st.State == "error" || st.State == "no-disponible") {
					banner()
				}
			}
			start := func(names []string) {
				quiet.Store(true)
				hs.Start(ctx, names) // no bloquea: el certificado se pide en segundo plano
				quiet.Store(false)
			}
			if len(httpsOpt.Names) > 0 || *noNetcheck {
				start(nil)
			} else {
				startHTTPS = start
			}
		}
		if *noNetcheck {
			banner()
			return
		}
		go func() { // D-15: el diagnóstico no frena el arranque
			rep := netcheck.Run(ctx, netcheck.Options{Port: port, ProbeURL: probe, ProbeToken: token, ProbeNonce: nonce})
			if ctx.Err() != nil {
				return
			}
			in := netinfo.FromReport(rep, bindHost, port)
			info.Store(&in)
			if startHTTPS != nil {
				startHTTPS(autoNames(in))
			}
			banner()
		}()
	}
	cfgSrv := server.Config{
		Addr: addr, Static: web.Dist(), Logger: logger,
		Auth:       auth.NewService(store, logger),
		Room:       rm,
		Games:      inst,
		LatestHost: func(ctx context.Context) (string, error) { return inst.LatestTag(ctx, hostOwner, hostRepo) },
		ProbeNonce: nonce,
		NetInfo:    func() any { in := snapshot(); return &in },
		OnListen:   onListen,
		Extra:      extra,
	}
	if hs != nil {
		cfgSrv.Wrap = hs.Wrap
	}
	return server.Run(ctx, cfgSrv)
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
