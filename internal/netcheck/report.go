package netcheck

import (
	"fmt"
	"io"
	"net/netip"
	"strings"
)

var verdictText = map[Verdict]string{
	VerdictPublicDirect: "IPv4 pública directa en la máquina",
	VerdictNATPublic:    "NAT con IP pública (se puede abrir el puerto)",
	VerdictCGNAT:        "CGNAT detectado",
	VerdictDoubleNAT:    "doble NAT",
	VerdictNATMismatch:  "NAT del proveedor (la IP del router no es la que ve internet)",
	VerdictNATUnknown:   "detrás de NAT, sin datos del router",
	VerdictOffline:      "sin IPv4 pública detectable",
	VerdictSkipped:      "modo offline: no se consultó internet",
}

// WriteText imprime el reporte en el formato de `bgh netcheck`.
func (r Report) WriteText(w io.Writer, verbose bool) {
	p := func(label, format string, a ...any) {
		fmt.Fprintf(w, "%-11s %s\n", label+":", fmt.Sprintf(format, a...))
	}

	var lan, pub, v6 []string
	for _, l := range r.Local {
		s := l.IP.String() + " (" + l.Iface + ")"
		switch l.Kind {
		case KindPrivate, KindCGNAT, KindULA:
			if l.IP.Is4() {
				lan = append(lan, s)
			}
		case KindPublic:
			pub = append(pub, s)
		case KindGlobal6:
			v6 = append(v6, s)
		}
	}
	p("LAN", "%s", orDash(lan))
	if len(pub) > 0 {
		p("IPv4 local", "%s  → pública, sin NAT", strings.Join(pub, ", "))
	}

	if r.SeenIPv4.IsValid() {
		extra := ""
		if !r.SeenIPv4Agree {
			extra = "  (los servicios no coinciden)"
		}
		p("IPv4 vista", "%s%s", r.SeenIPv4, extra)
	} else if r.Offline {
		p("IPv4 vista", "— (modo offline)")
	} else {
		p("IPv4 vista", "—")
	}

	if r.RouterWAN.IsValid() {
		p("Router WAN", "%s  (%s, %s)", r.RouterWAN, r.RouterWANMethod, Classify(r.RouterWAN))
	} else if r.Gateway.IsValid() && r.RouterUPnPNoControl {
		p("Router WAN", "no disponible (router %s publica UPnP pero no responde al pedido de IP; probá reiniciarlo)", r.Gateway)
	} else if r.Gateway.IsValid() {
		p("Router WAN", "no disponible (router %s sin UPnP/NAT-PMP)", r.Gateway)
	} else {
		p("Router WAN", "no disponible")
	}
	p("Resultado", "%s", verdictText[r.Verdict])

	switch {
	case r.SeenIPv6.IsValid():
		p("IPv6", "%s%s", r.SeenIPv6, reachSuffix(r.Reach6))
	case len(v6) > 0 && r.Offline:
		p("IPv6", "%s (modo offline: sin verificar)", strings.Join(v6, ", "))
	case len(v6) > 0:
		p("IPv6", "%s (sin salida a internet verificada)", strings.Join(v6, ", "))
	default:
		p("IPv6", "no hay IPv6 global")
	}

	switch {
	case r.ProbeError != "":
		p(fmt.Sprintf("Puerto %d", r.Port), "no se pudo probar: %s", r.ProbeError)
	case r.Reach4 != nil:
		fmt.Fprintf(w, "Puerto %d alcanzable desde internet (IPv4): %s\n", r.Port, yesNo(r.Reach4))
	case r.Offline:
		fmt.Fprintf(w, "Puerto %d alcanzable desde internet: sin probar (modo offline)\n", r.Port)
	default:
		fmt.Fprintf(w, "Puerto %d alcanzable desde internet: sin probar (falta --probe)\n", r.Port)
	}

	for i, s := range r.Suggestions {
		label := ""
		if i == 0 {
			label = "Sugerencia:"
		}
		fmt.Fprintf(w, "%-11s %s\n", label, s)
	}

	if verbose {
		fmt.Fprintln(w, "\nDetalle:")
		for _, l := range r.Local {
			fmt.Fprintf(w, "  local   %-8s %-40s %s\n", l.Iface, l.IP, l.Kind)
		}
		for _, s := range append(append([]SourceResult{}, r.SeenIPv4Sources...), r.SeenIPv6Sources...) {
			fmt.Fprintf(w, "  externo %-36s %s\n", s.Source, ipOrErr(s.IP, s.Err))
		}
		for _, e := range r.RouterWANErrors {
			fmt.Fprintf(w, "  router  %s\n", e)
		}
		for _, pr := range []*ProbeResult{r.Reach4, r.Reach6} {
			if pr != nil {
				fmt.Fprintf(w, "  probe   %s ip=%s alcanzable=%v %s\n", pr.Family, pr.IP, pr.Reachable, pr.Error)
			}
		}
	}
}

func reachSuffix(p *ProbeResult) string {
	if p == nil {
		return ""
	}
	return "  → alcanzable desde afuera: " + yesNo(p)
}

func yesNo(p *ProbeResult) string {
	if p.Reachable {
		return "SÍ"
	}
	if p.Error != "" {
		return "NO (" + p.Error + ")"
	}
	return "NO"
}

func ipOrErr(ip netip.Addr, err string) string {
	if ip.IsValid() {
		return ip.String()
	}
	return "error: " + err
}

func orDash(s []string) string {
	if len(s) == 0 {
		return "—"
	}
	return strings.Join(s, ", ")
}
