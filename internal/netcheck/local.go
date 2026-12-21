package netcheck

import (
	"net"
	"net/netip"
	"strings"
)

// LocalAddr es una dirección asignada a una interfaz de esta máquina.
type LocalAddr struct {
	Iface string     `json:"iface"`
	IP    netip.Addr `json:"ip"`
	Kind  Kind       `json:"kind"`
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
			out = append(out, LocalAddr{Iface: ifc.Name, IP: ip, Kind: k})
		}
	}
	return out, nil
}
