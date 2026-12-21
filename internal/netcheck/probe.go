package netcheck

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Prueba de alcanzabilidad (D-23).
//
// El host abre el puerto y le pide a un "probe" externo (el mismo binario
// corriendo `bgh probe` en una VPS, configurable por cada usuario) que se
// conecte de vuelta a la IP desde la que llegó el pedido:
//
//	host  ── POST /v1/probe {port, nonce} ─────────────▶ probe
//	host  ◀── GET http://<ip-del-host>:<port>/.well-known/bgh-probe ── probe
//	host  ── responde el nonce ─────────────────────────▶ probe
//	host  ◀── {ip, reachable} ──────────────────────────── probe
//
// El nonce garantiza que contestó este host y no otra cosa en ese puerto.
// El probe solo se conecta a la IP del que pregunta, así no sirve para
// escanear a terceros.

// ProbePath es la ruta que el host expone mientras dura la prueba.
const ProbePath = "/.well-known/bgh-probe"

// ProbeRequest es lo que el host le manda al probe.
type ProbeRequest struct {
	Port  int    `json:"port"`
	Nonce string `json:"nonce"`
}

// ProbeResponse es la respuesta del probe.
type ProbeResponse struct {
	IP        string `json:"ip"` // IP del host vista por el probe
	Reachable bool   `json:"reachable"`
	Error     string `json:"error,omitempty"`
}

// ProbeResult es el resultado para una familia (IPv4 o IPv6).
type ProbeResult struct {
	Family    string `json:"family"`
	IP        string `json:"ip,omitempty"`
	Reachable bool   `json:"reachable"`
	Error     string `json:"error,omitempty"`
}

// NewNonce genera un nonce aleatorio para la prueba de alcanzabilidad.
func NewNonce() string { return newNonce() }

// NonceHandler responde el nonce en GET ProbePath (para montarlo en un
// servidor ya corriendo, p. ej. `bgh start`).
func NonceHandler(nonce string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, nonce)
	}
}

func newNonce() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// nonceHandler responde el nonce en ProbePath.
func nonceHandler(nonce string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+ProbePath, NonceHandler(nonce))
	return mux
}

// ListenForProbe abre el puerto en todas las interfaces (IPv4 e IPv6) y
// responde el nonce. Devuelve una función para cerrarlo.
func ListenForProbe(port int, nonce string) (func(), error) {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, fmt.Errorf("no se pudo abrir el puerto %d (¿ya hay algo escuchando?): %w", port, err)
	}
	srv := &http.Server{Handler: nonceHandler(nonce), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	return func() { _ = srv.Close() }, nil
}

// AskProbe le pide al probe que pruebe el puerto, saliendo por la familia
// indicada ("4" o "6").
func AskProbe(ctx context.Context, probeURL, family string, port int, nonce, token string, timeout time.Duration) ProbeResult {
	out := ProbeResult{Family: "IPv" + family}
	body, _ := json.Marshal(ProbeRequest{Port: port, Nonce: nonce})
	u := strings.TrimRight(probeURL, "/") + "/v1/probe"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, strings.NewReader(string(body)))
	if err != nil {
		out.Error = err.Error()
		return out
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := familyClient("tcp"+family, timeout).Do(req)
	if err != nil {
		out.Error = err.Error()
		return out
	}
	defer res.Body.Close()
	var pr ProbeResponse
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&pr); err != nil {
		out.Error = fmt.Sprintf("respuesta inválida del probe (%s)", res.Status)
		return out
	}
	out.IP, out.Reachable, out.Error = pr.IP, pr.Reachable, pr.Error
	if res.StatusCode != http.StatusOK && out.Error == "" {
		out.Error = res.Status
	}
	return out
}

// ProbeServerConfig configura el modo `bgh probe`.
type ProbeServerConfig struct {
	Token        string        // si no está vacío, se exige "Authorization: Bearer <token>"
	TrustProxy   bool          // usar X-Forwarded-For / X-Real-IP (si el probe está detrás de un proxy)
	DialTimeout  time.Duration // cuánto esperar la conexión de vuelta
	MinInterval  time.Duration // pedidos mínimos entre consultas de una misma IP
	Logger       *slog.Logger
	dialOverride func(ip netip.Addr) netip.Addr // solo tests
}

// ProbeHandler implementa el lado del probe.
func ProbeHandler(cfg ProbeServerConfig) http.Handler {
	if cfg.DialTimeout == 0 {
		cfg.DialTimeout = 5 * time.Second
	}
	if cfg.MinInterval == 0 {
		cfg.MinInterval = 2 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	var mu sync.Mutex
	last := map[netip.Addr]time.Time{}
	client := &http.Client{
		Timeout:       cfg.DialTimeout,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("POST /v1/probe", func(w http.ResponseWriter, r *http.Request) {
		if cfg.Token != "" && r.Header.Get("Authorization") != "Bearer "+cfg.Token {
			writeProbe(w, http.StatusUnauthorized, ProbeResponse{Error: "token inválido"})
			return
		}
		ip, err := clientIP(r, cfg.TrustProxy)
		if err != nil {
			writeProbe(w, http.StatusBadRequest, ProbeResponse{Error: err.Error()})
			return
		}
		resp := ProbeResponse{IP: ip.String()}

		mu.Lock()
		if t, ok := last[ip]; ok && time.Since(t) < cfg.MinInterval {
			mu.Unlock()
			resp.Error = "demasiados pedidos, probá en unos segundos"
			writeProbe(w, http.StatusTooManyRequests, resp)
			return
		}
		last[ip] = time.Now()
		for k, t := range last { // limpieza simple
			if time.Since(t) > time.Minute {
				delete(last, k)
			}
		}
		mu.Unlock()

		var pr ProbeRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&pr); err != nil || pr.Port < 1 || pr.Port > 65535 || len(pr.Nonce) < 16 || len(pr.Nonce) > 128 {
			resp.Error = "pedido inválido"
			writeProbe(w, http.StatusBadRequest, resp)
			return
		}
		target := ip
		if cfg.dialOverride != nil {
			target = cfg.dialOverride(ip)
		}
		u := "http://" + netip.AddrPortFrom(target, uint16(pr.Port)).String() + ProbePath
		ok, err := fetchNonce(r.Context(), client, u, pr.Nonce)
		resp.Reachable = ok
		if err != nil {
			resp.Error = err.Error()
		}
		cfg.Logger.Info("probe", "ip", ip, "port", pr.Port, "reachable", ok)
		writeProbe(w, http.StatusOK, resp)
	})
	return mux
}

func fetchNonce(ctx context.Context, c *http.Client, u, nonce string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	res, err := c.Do(req)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return false, errors.New("sin respuesta (timeout): el puerto parece filtrado")
		}
		return false, errors.New("no se pudo conectar: " + shortNetErr(err))
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 256))
	if strings.TrimSpace(string(b)) != nonce {
		return false, errors.New("respondió otro servicio en ese puerto, no este host")
	}
	return true, nil
}

func shortNetErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 {
		return s[i+2:]
	}
	return s
}

func clientIP(r *http.Request, trustProxy bool) (netip.Addr, error) {
	if trustProxy {
		if v := r.Header.Get("X-Real-IP"); v != "" {
			if ip, err := netip.ParseAddr(strings.TrimSpace(v)); err == nil {
				return ip.Unmap(), nil
			}
		}
		if v := r.Header.Get("X-Forwarded-For"); v != "" {
			first := strings.TrimSpace(strings.Split(v, ",")[0])
			if ip, err := netip.ParseAddr(first); err == nil {
				return ip.Unmap(), nil
			}
		}
	}
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("no se pudo leer la IP de origen: %w", err)
	}
	return ap.Addr().Unmap(), nil
}

func writeProbe(w http.ResponseWriter, status int, v ProbeResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
