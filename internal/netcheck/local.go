package netcheck

import (
	"net"
	"net/netip"
)

// LocalAddr es una dirección asignada a una interfaz de esta máquina.
type LocalAddr struct {
	Iface string     `json:"iface"`
	IP    netip.Addr `json:"ip"`
	Kind  Kind       `json:"kind"`
}

// LocalAddrs lista las IPs de las interfaces activas, sin loopback.
func LocalAddrs() ([]LocalAddr, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []LocalAddr
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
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
