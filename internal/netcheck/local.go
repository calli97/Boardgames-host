package netcheck

import (
	"bufio"
	"encoding/hex"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// Flags de /proc/net/if_inet6 (linux/if_addr.h).
const (
	ifaFTemporary  = 0x01
	ifaFDeprecated = 0x20
)

// ifInet6 es una línea de /proc/net/if_inet6.
type ifInet6 struct {
	PrefixLen int
	Flags     uint64
}

// ifInet6Path se puede cambiar en tests.
var ifInet6Path = "/proc/net/if_inet6"

// readIfInet6Flags lee prefijo y flags de cada IPv6 local (solo Linux; en
// otro sistema devuelve un mapa vacío).
func readIfInet6Flags() map[netip.Addr]ifInet6 {
	f, err := os.Open(ifInet6Path)
	if err != nil {
		return nil
	}
	defer f.Close()
	return parseIfInet6(f)
}

// parseIfInet6 parsea /proc/net/if_inet6: "dirección ifindex prefijo scope flags nombre".
func parseIfInet6(r io.Reader) map[netip.Addr]ifInet6 {
	out := map[netip.Addr]ifInet6{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 6 || len(f[0]) != 32 {
			continue
		}
		raw, err := hex.DecodeString(f[0])
		if err != nil {
			continue
		}
		plen, err := strconv.ParseUint(f[2], 16, 8)
		if err != nil {
			continue
		}
		flags, err := strconv.ParseUint(f[4], 16, 32)
		if err != nil {
			continue
		}
		out[netip.AddrFrom16([16]byte(raw))] = ifInet6{PrefixLen: int(plen), Flags: flags}
	}
	return out
}

// StableIPv6 elige la IPv6 global para pasar a los amigos. La que vio
// internet no sirve de guía: el sistema sale por la temporaria o por la de
// DHCPv6, que cambian. Se descartan temporarias y deprecadas y se prefiere:
//  1. SLAAC /64 con EUI-64 (deriva de la MAC: no cambia),
//  2. otra /64 (SLAAC con "stable privacy", tampoco cambia),
//  3. el resto (p. ej. /128 de DHCPv6, depende del lease).
//
// A igualdad gana la vista desde afuera, y si no, la primera.
func StableIPv6(local []LocalAddr, seen netip.Addr) netip.Addr {
	best, bestRank := netip.Addr{}, 99
	for _, l := range local {
		if l.Kind != KindGlobal6 || l.Temporary {
			continue
		}
		r := v6Rank(l)
		if r < bestRank || (r == bestRank && l.IP == seen) {
			best, bestRank = l.IP, r
		}
	}
	return best
}

func v6Rank(l LocalAddr) int {
	if l.PrefixLen != 64 {
		return 2
	}
	b := l.IP.As16()
	if b[11] == 0xff && b[12] == 0xfe { // EUI-64: ...xx:xxff:fexx:...
		return 0
	}
	return 1
}

// LocalAddr es una dirección asignada a una interfaz de esta máquina.
type LocalAddr struct {
	Iface string     `json:"iface"`
	IP    netip.Addr `json:"ip"`
	Kind  Kind       `json:"kind"`
	// Temporary: IPv6 temporaria de privacidad (RFC 4941) o deprecada; cambia
	// seguido, así que no sirve para pasarla a los amigos.
	Temporary bool `json:"temporary,omitempty"`
	// PrefixLen de la IPv6 (64 = SLAAC; 128 suele ser DHCPv6, que cambia
	// con el lease). 0 si no se sabe.
	PrefixLen int `json:"prefixLen,omitempty"`
}

// virtualIfacePrefixes son puentes e interfaces virtuales de contenedores y
// máquinas virtuales: no son la LAN de la que entran los amigos.
var virtualIfacePrefixes = []string{"docker", "br-", "veth", "virbr", "cni", "flannel", "podman", "lxcbr", "lxdbr", "vmnet", "vboxnet"}

// isVirtualIface dice si la interfaz es un puente o par virtual (docker0,
// br-xxxx, vethxxxx, virbr0, cni0, flannel.1...). Tailscale y VPNs se quedan.
func isVirtualIface(name string) bool {
	for _, p := range virtualIfacePrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// LocalAddrs lista las IPs de las interfaces activas, sin loopback ni
// interfaces virtuales.
func LocalAddrs() ([]LocalAddr, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	v6flags := readIfInet6Flags()
	var out []LocalAddr
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 || isVirtualIface(ifc.Name) {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			pfx, err := netip.ParsePrefix(a.String())
			if err != nil {
				continue
			}
			ip := pfx.Addr().Unmap()
			k := Classify(ip)
			if k == KindLoopback || k == KindLinkLocal {
				continue
			}
			la := LocalAddr{Iface: ifc.Name, IP: ip, Kind: k}
			if ip.Is6() {
				if e, ok := v6flags[ip]; ok {
					la.Temporary = e.Flags&(ifaFTemporary|ifaFDeprecated) != 0
					la.PrefixLen = e.PrefixLen
				} else {
					la.PrefixLen = pfx.Bits()
				}
			}
			out = append(out, la)
		}
	}
	return out, nil
}
