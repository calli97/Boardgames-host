package netcheck

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

// NAT-PMP (RFC 6886): pedirle al router su IP externa (WAN).

func parseNATPMPResponse(b []byte) (netip.Addr, error) {
	if len(b) < 12 {
		return netip.Addr{}, errors.New("nat-pmp: respuesta corta")
	}
	if b[0] != 0 || b[1] != 128 {
		return netip.Addr{}, errors.New("nat-pmp: respuesta inesperada")
	}
	if code := binary.BigEndian.Uint16(b[2:]); code != 0 {
		return netip.Addr{}, fmt.Errorf("nat-pmp: el router respondió con código %d", code)
	}
	return netip.AddrFrom4([4]byte(b[8:12])), nil
}

// NATPMPExternalAddr consulta la IP WAN al router por NAT-PMP.
func NATPMPExternalAddr(ctx context.Context, gateway netip.Addr) (netip.Addr, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "udp4", netip.AddrPortFrom(gateway, 5351).String())
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()
	buf := make([]byte, 16)
	for _, wait := range []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second} {
		if ctx.Err() != nil {
			return netip.Addr{}, ctx.Err()
		}
		if _, err := conn.Write([]byte{0, 0}); err != nil {
			return netip.Addr{}, err
		}
		_ = conn.SetReadDeadline(time.Now().Add(wait))
		n, err := conn.Read(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return netip.Addr{}, err // p. ej. "connection refused": el router no tiene NAT-PMP
		}
		return parseNATPMPResponse(buf[:n])
	}
	return netip.Addr{}, errors.New("nat-pmp: sin respuesta")
}
