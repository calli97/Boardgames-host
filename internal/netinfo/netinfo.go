// Package netinfo arma el "cartel de IP" del host (D-15): las URLs para
// entrar desde la LAN, desde internet por IPv4 y por IPv6, con el resultado
// de la prueba de alcanzabilidad. Lo mismo sirve para la consola y para
// /api/netinfo.
package netinfo

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/calli97/Boardgames-host/internal/netcheck"
)

// Status es el resultado de la prueba de alcanzabilidad de una URL.
type Status string

const (
	StatusReachable   Status = "alcanzable"
	StatusUnreachable Status = "no-alcanzable"
	StatusUnknown     Status = "sin-probar"
)

// Mark es el texto corto que acompaña a la URL en el cartel.
func (s Status) Mark() string {
	switch s {
	case StatusReachable:
		return "✔ alcanzable"
	case StatusUnreachable:
		return "✘ no alcanzable"
	}
	return "? sin probar"
}

// Endpoint es una URL pública con su estado.
type Endpoint struct {
	URL    string `json:"url"`
	Status Status `json:"status"`
	Error  string `json:"error,omitempty"`
}

// Info es lo que muestran el cartel y /api/netinfo.
type Info struct {
	Port       int              `json:"port"`
	Local      []string         `json:"local"`
	IPv4       *Endpoint        `json:"ipv4,omitempty"`
	IPv6       *Endpoint        `json:"ipv6,omitempty"`
	Verdict    netcheck.Verdict `json:"verdict,omitempty"`
	Suggestion string           `json:"suggestion,omitempty"`
	CheckedAt  time.Time        `json:"checkedAt,omitzero"`
	Pending    bool             `json:"pending,omitempty"`  // netcheck todavía corriendo
	Disabled   bool             `json:"disabled,omitempty"` // --no-netcheck
	Relay      *Relay           `json:"relay,omitempty"`    // modo relay (D-17)
	HTTPS      *HTTPS           `json:"https,omitempty"`    // certificado automático (D-10)
}

// HTTPS es el estado del certificado automático.
type HTTPS struct {
	URL      string    `json:"url,omitempty"`
	State    string    `json:"state"` // "esperando", "obteniendo", "ok", "error", "no-disponible"
	NotAfter time.Time `json:"notAfter,omitzero"`
	Error    string    `json:"error,omitempty"`
}

// Relay es el estado de la conexión con un `bgh relay`.
type Relay struct {
	Addr      string `json:"addr"`          // host:puerto del túnel
	URL       string `json:"url,omitempty"` // URL pública para los jugadores
	Connected bool   `json:"connected"`
	Error     string `json:"error,omitempty"`
}

// HostURL arma http://host:port, con corchetes para IPv6.
func HostURL(ip netip.Addr, port int) string {
	return "http://" + net.JoinHostPort(ip.String(), strconv.Itoa(port))
}

// LocalURLs devuelve las URLs de LAN para el host escuchando en bindHost
// (vacío, 0.0.0.0 o :: = todas las interfaces).
func LocalURLs(bindHost string, port int, local []netcheck.LocalAddr) []string {
	if h, err := netip.ParseAddr(bindHost); err == nil && !h.IsUnspecified() {
		return []string{HostURL(h, port)}
	}
	if bindHost != "" && bindHost != "0.0.0.0" && bindHost != "::" {
		return []string{"http://" + net.JoinHostPort(bindHost, strconv.Itoa(port))}
	}
	var out []string
	for _, l := range local {
		if !l.IP.Is4() {
			continue
		}
		switch l.Kind {
		case netcheck.KindPrivate, netcheck.KindCGNAT, netcheck.KindPublic:
			out = append(out, HostURL(l.IP, port))
		}
	}
	if len(out) == 0 {
		out = append(out, HostURL(netip.MustParseAddr("127.0.0.1"), port))
	}
	return out
}

func status(p *netcheck.ProbeResult) (Status, string) {
	switch {
	case p == nil:
		return StatusUnknown, ""
	case p.Reachable:
		return StatusReachable, ""
	}
	return StatusUnreachable, p.Error
}

// FromReport arma el Info a partir de un reporte de netcheck.
func FromReport(rep netcheck.Report, bindHost string, port int) Info {
	in := Info{
		Port:      port,
		Local:     LocalURLs(bindHost, port, rep.Local),
		Verdict:   rep.Verdict,
		CheckedAt: time.Now(),
	}
	if rep.SeenIPv4.IsValid() {
		st, e := status(rep.Reach4)
		in.IPv4 = &Endpoint{URL: HostURL(rep.SeenIPv4, port), Status: st, Error: e}
	}
	if v6 := netcheck.StableIPv6(rep.Local, rep.SeenIPv6); v6.IsValid() {
		st, e := status(rep.Reach6)
		// El probe prueba la IPv6 con la que salimos; si el cartel muestra
		// otra (la estable), el resultado es indicativo.
		in.IPv6 = &Endpoint{URL: HostURL(v6, port), Status: st, Error: e}
	}
	if (in.IPv4 == nil || in.IPv4.Status != StatusReachable) && len(rep.Suggestions) > 0 {
		in.Suggestion = rep.Suggestions[0]
	}
	return in
}

// Banner dibuja el cartel en un recuadro. admin puede ir vacío.
func (in Info) Banner(version, admin string) string {
	var lines []string
	lines = append(lines, "BoardGames Host "+version+" corriendo")
	for i, u := range in.Local {
		label := "Local:"
		if i > 0 {
			label = ""
		}
		lines = append(lines, fmt.Sprintf("%-9s %s", label, u))
	}
	switch {
	case in.Disabled:
		lines = append(lines, "Internet: sin diagnosticar (--no-netcheck)")
	case in.Pending:
		lines = append(lines, "Internet: diagnosticando…")
	default:
		if in.IPv4 != nil {
			label := "Internet:"
			if in.IPv4.Status != StatusReachable {
				label = "IPv4:" // solo se llama "Internet" lo que pasó la prueba
			}
			lines = append(lines, fmt.Sprintf("%-9s %s  %s", label, in.IPv4.URL, in.IPv4.Status.Mark()))
		} else {
			lines = append(lines, "Internet: no se encontró IPv4 pública")
		}
		if in.IPv6 != nil {
			lines = append(lines, fmt.Sprintf("%-9s %s  %s", "IPv6:", in.IPv6.URL, in.IPv6.Status.Mark()))
		}
	}
	if r := in.Relay; r != nil {
		switch {
		case r.Connected:
			lines = append(lines, fmt.Sprintf("%-9s %s  ✔ por el relay", "Relay:", r.URL))
		case r.Error != "":
			lines = append(lines, fmt.Sprintf("%-9s %s  ✘ %s", "Relay:", r.Addr, r.Error))
		default:
			lines = append(lines, fmt.Sprintf("%-9s %s  conectando…", "Relay:", r.Addr))
		}
	}
	if h := in.HTTPS; h != nil {
		switch h.State {
		case "ok":
			lines = append(lines, fmt.Sprintf("%-9s %s  ✔ certificado hasta %s", "HTTPS:", h.URL, h.NotAfter.Local().Format("02/01 15:04")))
		case "error":
			if h.URL == "" {
				lines = append(lines, fmt.Sprintf("%-9s ✘ %s; se sigue por HTTP", "HTTPS:", h.Error))
			} else {
				lines = append(lines, fmt.Sprintf("%-9s %s  ✘ sin certificado: se sigue por HTTP", "HTTPS:", h.URL))
			}
		case "no-disponible":
			lines = append(lines, fmt.Sprintf("%-9s no disponible: %s", "HTTPS:", h.Error))
		case "esperando":
			lines = append(lines, fmt.Sprintf("%-9s esperando el diagnóstico de red para elegir la IP…", "HTTPS:"))
		default:
			lines = append(lines, fmt.Sprintf("%-9s %s  obteniendo certificado…", "HTTPS:", h.URL))
		}
	}
	if admin != "" {
		lines = append(lines, fmt.Sprintf("%-9s %s", "Admin:", admin))
	}
	if in.Suggestion != "" {
		lines = append(lines, "")
		lines = append(lines, wrap("⚠ "+in.Suggestion, 64)...)
	}
	return box(lines)
}

func box(lines []string) string {
	w := 0
	for _, l := range lines {
		w = max(w, utf8.RuneCountInString(l))
	}
	var b strings.Builder
	b.WriteString("┌" + strings.Repeat("─", w+2) + "┐\n")
	for _, l := range lines {
		b.WriteString("│ " + l + strings.Repeat(" ", w-utf8.RuneCountInString(l)) + " │\n")
	}
	b.WriteString("└" + strings.Repeat("─", w+2) + "┘\n")
	return b.String()
}

func wrap(s string, width int) []string {
	var out []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > width {
			out = append(out, line)
			line = "  " + word
			continue
		}
		if line == "" {
			line = word
		} else {
			line += " " + word
		}
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}
