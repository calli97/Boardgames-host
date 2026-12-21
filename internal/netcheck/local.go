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

// readIfInet6Flags lee los flags de cada IPv6 local (solo Linux; en otro
// sistema devuelve un mapa vacío).
func readIfInet6Flags() map[netip.Addr]uint64 {
	f, err := os.Open("/proc/net/if_inet6")
	if err != nil {
		return nil
	}
	defer f.Close()
	return parseIfInet6(f)
}

// parseIfInet6 parsea /proc/net/if_inet6: "dirección ifindex prefijo scope flags nombre".
func parseIfInet6(r io.Reader) map[netip.Addr]uint64 {
	out := map[netip.Addr]uint64{}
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
		flags, err := strconv.ParseUint(f[4], 16, 32)
		if err != nil {
			continue
		}
		out[netip.AddrFrom16([16]byte(raw))] = flags
	}
	return out
}

// StableIPv6 elige la IPv6 global para pasar a los amigos: la que vio
// internet si es local y no temporaria; si no, la primera global no
// temporaria.
func StableIPv6(local []LocalAddr, seen netip.Addr) netip.Addr {
	var first netip.Addr
	for _, l := range local {
		if l.Kind != KindGlobal6 || l.Temporary {
			continue
		}
		if l.IP == seen {
			return l.IP
		}
		if !first.IsValid() {
			first = l.IP
		}
	}
	return first
}

// LocalAddr es una dirección asignada a una interfaz de esta máquina.
type LocalAddr struct {
	Iface string     `json:"iface"`
	IP    netip.Addr `json:"ip"`
	Kind  Kind       `json:"kind"`
	// Temporary: IPv6 temporaria de privacidad (RFC 4941) o deprecada; cambia
	// seguido, así que no sirve para pasarla a los amigos.
	Temporary bool `json:"temporary,omitempty"`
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
				la.Temporary = v6flags[ip]&(ifaFTemporary|ifaFDeprecated) != 0
			}
			out = append(out, la)
		}
	}
	return out, nil
}
