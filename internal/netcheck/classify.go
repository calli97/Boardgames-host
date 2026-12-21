// Package netcheck diagnostica la red del host (D-02): si hay IPv4 pública
// directa, NAT con IP pública, CGNAT o doble NAT, si hay IPv6 global y si el
// puerto del host se alcanza desde internet.
package netcheck

import "net/netip"

// Kind clasifica una dirección IP según para qué sirve al hostear.
type Kind string

const (
	KindLoopback  Kind = "loopback"
	KindLinkLocal Kind = "link-local"
	KindPrivate   Kind = "privada" // 10/8, 172.16/12, 192.168/16
	KindCGNAT     Kind = "cgnat"   // 100.64.0.0/10 (RFC 6598)
	KindPublic    Kind = "pública" // IPv4 enrutable en internet
	KindULA       Kind = "ula"     // fc00::/7, IPv6 privada
	KindGlobal6   Kind = "global"  // 2000::/3, IPv6 enrutable
	KindOther     Kind = "reservada"
)

var (
	cgnatPrefix   = netip.MustParsePrefix("100.64.0.0/10")
	reservedV4    = mustPrefixes("0.0.0.0/8", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4")
	global6Prefix = netip.MustParsePrefix("2000::/3")
	doc6Prefix    = netip.MustParsePrefix("2001:db8::/32")
)

func mustPrefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// Classify devuelve el tipo de una IP. Las IPv4 mapeadas en IPv6 se tratan como IPv4.
func Classify(ip netip.Addr) Kind {
	ip = ip.Unmap()
	switch {
	case !ip.IsValid():
		return KindOther
	case ip.IsLoopback():
		return KindLoopback
	case ip.IsLinkLocalUnicast():
		return KindLinkLocal
	}
	if ip.Is4() {
		if cgnatPrefix.Contains(ip) {
			return KindCGNAT
		}
		if ip.IsPrivate() {
			return KindPrivate
		}
		for _, p := range reservedV4 {
			if p.Contains(ip) {
				return KindOther
			}
		}
		return KindPublic
	}
	if ip.IsPrivate() { // fc00::/7
		return KindULA
	}
	if global6Prefix.Contains(ip) && !doc6Prefix.Contains(ip) {
		return KindGlobal6
	}
	return KindOther
}

// IsInternetRoutable dice si la IP sirve para que entren desde internet.
func IsInternetRoutable(ip netip.Addr) bool {
	k := Classify(ip)
	return k == KindPublic || k == KindGlobal6
}
