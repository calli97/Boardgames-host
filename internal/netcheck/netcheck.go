package netcheck

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"time"
)

// Verdict resume la situación de IPv4 del host.
type Verdict string

const (
	VerdictPublicDirect Verdict = "ipv4-publica-directa" // la máquina tiene la IP pública (VPS)
	VerdictNATPublic    Verdict = "nat-con-ip-publica"   // router con IP pública: se puede abrir el puerto
	VerdictCGNAT        Verdict = "cgnat"                // WAN del router en 100.64.0.0/10
	VerdictDoubleNAT    Verdict = "doble-nat"            // WAN del router privada (otro router delante)
	VerdictNATMismatch  Verdict = "nat-ip-distinta"      // WAN pública pero distinta a la vista: NAT del proveedor
	VerdictNATUnknown   Verdict = "nat-sin-datos"        // detrás de NAT, el router no dijo su WAN
	VerdictOffline      Verdict = "sin-ipv4"             // no se pudo averiguar la IPv4 pública
	VerdictSkipped      Verdict = "modo-offline"         // --offline: no se consultó internet
)

// Options configura la corrida de netcheck.
type Options struct {
	Port       int    // puerto a probar (el del host)
	ProbeURL   string // URL de un `bgh probe`; vacío = no probar alcanzabilidad
	ProbeToken string // token del probe, si lo pide
	// ProbeNonce: si no está vacío, el puerto ya lo atiende otro servidor
	// (p. ej. `bgh start`) que responde este nonce en ProbePath; netcheck no
	// abre el puerto por su cuenta.
	ProbeNonce string
	Timeout    time.Duration // por consulta externa
	Offline    bool          // no consultar nada fuera de la LAN

	IPv4Services, IPv6Services, STUNServers []string // vacío = los de por defecto
}

// Report es el resultado completo.
type Report struct {
	Local []LocalAddr `json:"local"`

	Gateway      netip.Addr `json:"gateway,omitzero"`
	GatewayIface string     `json:"gatewayIface,omitempty"`

	RouterWAN       netip.Addr `json:"routerWan,omitzero"`
	RouterWANMethod string     `json:"routerWanMethod,omitempty"` // "NAT-PMP" o "UPnP"
	RouterWANErrors []string   `json:"routerWanErrors,omitempty"`
	// RouterUPnPNoControl: el router publica UPnP pero no responde el pedido de IP.
	RouterUPnPNoControl bool `json:"routerUpnpNoControl,omitempty"`

	UFWActive bool `json:"ufwActive,omitempty"`
	Offline   bool `json:"offline,omitempty"` // corrida con --offline

	SeenIPv4        netip.Addr     `json:"seenIpv4,omitzero"`
	SeenIPv4Agree   bool           `json:"seenIpv4Agree"`
	SeenIPv4Sources []SourceResult `json:"seenIpv4Sources,omitempty"`
	SeenIPv6        netip.Addr     `json:"seenIpv6,omitzero"`
	SeenIPv6Sources []SourceResult `json:"seenIpv6Sources,omitempty"`

	Verdict Verdict `json:"verdict"`

	Port       int          `json:"port"`
	Reach4     *ProbeResult `json:"reachIpv4,omitempty"`
	Reach6     *ProbeResult `json:"reachIpv6,omitempty"`
	ProbeError string       `json:"probeError,omitempty"`

	Suggestions []string `json:"suggestions,omitempty"`
}

// Run ejecuta todos los chequeos. Nunca falla: lo que no se pudo averiguar
// queda vacío en el reporte con su motivo.
func Run(ctx context.Context, o Options) Report {
	if o.Timeout == 0 {
		o.Timeout = 4 * time.Second
	}
	if o.IPv4Services == nil {
		o.IPv4Services = DefaultIPv4Services
	}
	if o.IPv6Services == nil {
		o.IPv6Services = DefaultIPv6Services
	}
	if o.STUNServers == nil {
		o.STUNServers = DefaultSTUNServers
	}
	r := Report{Port: o.Port, Offline: o.Offline}
	r.Local, _ = LocalAddrs()
	r.UFWActive = UFWActive()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // router: NAT-PMP y, si falla, UPnP
		defer wg.Done()
		gw, iface, err := DefaultGateway()
		if err != nil {
			r.RouterWANErrors = append(r.RouterWANErrors, err.Error())
			return
		}
		r.Gateway, r.GatewayIface = gw, iface
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		ip, err := NATPMPExternalAddr(c, gw)
		cancel()
		if err == nil {
			r.RouterWAN, r.RouterWANMethod = ip, "NAT-PMP"
			return
		}
		r.RouterWANErrors = append(r.RouterWANErrors, err.Error())
		c, cancel = context.WithTimeout(ctx, 8*time.Second)
		ip, err = UPnPExternalAddr(c, gw, lanIPOn(r.Local, iface))
		cancel()
		if err == nil {
			r.RouterWAN, r.RouterWANMethod = ip, "UPnP"
			return
		}
		r.RouterUPnPNoControl = errors.Is(err, ErrUPnPNoControl)
		r.RouterWANErrors = append(r.RouterWANErrors, err.Error())
	}()

	if !o.Offline {
		wg.Add(2)
		go func() {
			defer wg.Done()
			r.SeenIPv4Sources = SeenAddrs(ctx, "4", o.IPv4Services, o.STUNServers, o.Timeout)
			r.SeenIPv4, r.SeenIPv4Agree = consensus(r.SeenIPv4Sources, true)
		}()
		go func() {
			defer wg.Done()
			r.SeenIPv6Sources = SeenAddrs(ctx, "6", o.IPv6Services, nil, o.Timeout)
			r.SeenIPv6, _ = consensus(r.SeenIPv6Sources, false)
		}()
	}
	wg.Wait()

	r.Verdict = Decide(r.Local, r.SeenIPv4, r.RouterWAN)
	if o.Offline && r.Verdict == VerdictOffline {
		r.Verdict = VerdictSkipped
	}

	if !o.Offline && o.ProbeURL != "" && o.Port > 0 {
		runProbe(ctx, &r, o)
	}
	r.Suggestions = suggest(r)
	return r
}

func runProbe(ctx context.Context, r *Report, o Options) {
	nonce := o.ProbeNonce
	if nonce == "" {
		nonce = newNonce()
		stop, err := ListenForProbe(o.Port, nonce)
		if err != nil {
			r.ProbeError = err.Error()
			return
		}
		defer stop()
	}
	timeout := o.Timeout + 6*time.Second // el probe espera hasta 5 s la conexión de vuelta
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		p := AskProbe(ctx, o.ProbeURL, "4", o.Port, nonce, o.ProbeToken, timeout)
		r.Reach4 = &p
	}()
	if r.SeenIPv6.IsValid() || hasGlobal6(r.Local) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := AskProbe(ctx, o.ProbeURL, "6", o.Port, nonce, o.ProbeToken, timeout)
			r.Reach6 = &p
		}()
	}
	wg.Wait()
}

// lanIPOn devuelve la IPv4 de la interfaz iface (la de la ruta por defecto).
func lanIPOn(ls []LocalAddr, iface string) netip.Addr {
	for _, l := range ls {
		if l.Iface == iface && l.IP.Is4() {
			return l.IP
		}
	}
	return netip.Addr{}
}

func hasGlobal6(ls []LocalAddr) bool {
	for _, l := range ls {
		if l.Kind == KindGlobal6 {
			return true
		}
	}
	return false
}

// Decide clasifica la situación IPv4 a partir de las IPs locales, la IPv4
// vista desde afuera y la IP WAN que reportó el router (si la hay).
func Decide(local []LocalAddr, seen4, routerWAN netip.Addr) Verdict {
	for _, l := range local {
		if l.Kind == KindPublic {
			return VerdictPublicDirect
		}
	}
	if !seen4.IsValid() {
		if routerWAN.IsValid() && Classify(routerWAN) == KindCGNAT {
			return VerdictCGNAT
		}
		return VerdictOffline
	}
	if !routerWAN.IsValid() {
		return VerdictNATUnknown
	}
	switch Classify(routerWAN) {
	case KindCGNAT:
		return VerdictCGNAT
	case KindPrivate:
		return VerdictDoubleNAT
	}
	if routerWAN == seen4 {
		return VerdictNATPublic
	}
	return VerdictNATMismatch
}

func suggest(r Report) []string {
	var s []string
	reach4 := r.Reach4 != nil && r.Reach4.Reachable
	reach6 := r.Reach6 != nil && r.Reach6.Reachable
	if reach4 {
		s = append(s, "Todo listo: tus amigos pueden entrar por IPv4.")
		return s
	}
	switch r.Verdict {
	case VerdictPublicDirect:
		s = append(s, "La máquina tiene IP pública. Si el puerto no se alcanza, revisá el firewall (ufw, nftables o el panel de la VPS).")
	case VerdictNATPublic:
		s = append(s, "Tu router tiene IP pública: abrí (port forward) el puerto en el router hacia esta máquina, o activá UPnP.")
	case VerdictCGNAT, VerdictNATMismatch:
		s = append(s, "Estás detrás de CGNAT del proveedor: no se puede abrir el puerto desde tu router.",
			"Opciones: usar el modo relay con una VPS (bgh start --relay ...), o pedir IP pública al proveedor.")
	case VerdictDoubleNAT:
		s = append(s, "Hay doble NAT (otro router delante del tuyo). Poné el módem del proveedor en modo bridge o abrí el puerto en los dos.")
	case VerdictNATUnknown:
		if r.RouterUPnPNoControl {
			s = append(s, "El router publica UPnP pero no responde el pedido de IP: probá reiniciar el router. Mientras, entrá a su página: si la IP WAN empieza con 100.64 a 100.127 es CGNAT.")
		} else {
			s = append(s, "No se pudo saber la IP WAN del router (UPnP y NAT-PMP desactivados). Entrá a la página del router: si la IP WAN empieza con 100.64 a 100.127 es CGNAT.")
		}
	case VerdictOffline:
		s = append(s, "No se pudo averiguar la IPv4 pública. ¿Hay salida a internet?")
	}
	// VerdictSkipped no sugiere nada: con --offline no se consultó internet.
	if r.UFWActive && !reach6 { // con el puerto ya alcanzable no hace falta
		port := "<puerto>"
		if r.Port > 0 {
			port = fmt.Sprint(r.Port)
		}
		s = append(s, "ufw está activo: si todavía no permitiste el puerto, corré `sudo ufw allow "+port+"/tcp` (abre IPv4 e IPv6). ufw también puede descartar las respuestas UPnP del router.")
	}
	if r.SeenIPv6.IsValid() && !reach6 {
		s = append(s, "Tenés IPv6 global: si abrís el firewall IPv6 del router para este puerto, quienes tengan IPv6 pueden entrar directo.")
	}
	if reach6 {
		s = append(s, "Por IPv6 sí se puede entrar, pero solo amigos con IPv6 van a poder.")
	}
	if r.Reach4 == nil && r.ProbeError == "" && !r.Offline {
		s = append(s, "Para confirmar si el puerto se alcanza desde internet, usá --probe con la URL de un `bgh probe` (por ejemplo en tu VPS).")
	}
	return s
}
