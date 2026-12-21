package netcheck

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"time"
)

// STUN (RFC 5389): mínimo necesario para un Binding Request y leer la IP
// que ve el servidor (XOR-MAPPED-ADDRESS).

const (
	stunMagic          = 0x2112A442
	stunBindingRequest = 0x0001
	stunBindingSuccess = 0x0101
	stunAttrMapped     = 0x0001
	stunAttrXorMapped  = 0x0020
	stunHeaderLen      = 20
)

func stunRequest() (msg []byte, txid [12]byte) {
	_, _ = rand.Read(txid[:])
	msg = make([]byte, stunHeaderLen)
	binary.BigEndian.PutUint16(msg[0:], stunBindingRequest)
	binary.BigEndian.PutUint16(msg[2:], 0)
	binary.BigEndian.PutUint32(msg[4:], stunMagic)
	copy(msg[8:], txid[:])
	return msg, txid
}

func parseSTUNResponse(b []byte, txid [12]byte) (netip.AddrPort, error) {
	if len(b) < stunHeaderLen {
		return netip.AddrPort{}, errors.New("stun: respuesta corta")
	}
	if binary.BigEndian.Uint16(b[0:]) != stunBindingSuccess {
		return netip.AddrPort{}, errors.New("stun: no es Binding Success")
	}
	if binary.BigEndian.Uint32(b[4:]) != stunMagic || [12]byte(b[8:20]) != txid {
		return netip.AddrPort{}, errors.New("stun: transacción distinta")
	}
	n := int(binary.BigEndian.Uint16(b[2:]))
	if stunHeaderLen+n > len(b) {
		return netip.AddrPort{}, errors.New("stun: largo inválido")
	}
	attrs := b[stunHeaderLen : stunHeaderLen+n]
	var mapped netip.AddrPort
	for len(attrs) >= 4 {
		typ := binary.BigEndian.Uint16(attrs[0:])
		l := int(binary.BigEndian.Uint16(attrs[2:]))
		if 4+l > len(attrs) {
			break
		}
		val := attrs[4 : 4+l]
		switch typ {
		case stunAttrXorMapped:
			if ap, ok := decodeSTUNAddr(val, true, txid); ok {
				return ap, nil
			}
		case stunAttrMapped:
			if ap, ok := decodeSTUNAddr(val, false, txid); ok {
				mapped = ap
			}
		}
		pad := (4 - l%4) % 4
		if 4+l+pad > len(attrs) {
			break
		}
		attrs = attrs[4+l+pad:]
	}
	if mapped.IsValid() {
		return mapped, nil
	}
	return netip.AddrPort{}, errors.New("stun: sin dirección en la respuesta")
}

func decodeSTUNAddr(v []byte, xor bool, txid [12]byte) (netip.AddrPort, bool) {
	if len(v) < 8 {
		return netip.AddrPort{}, false
	}
	port := binary.BigEndian.Uint16(v[2:])
	if xor {
		port ^= stunMagic >> 16
	}
	var key [16]byte
	binary.BigEndian.PutUint32(key[:], stunMagic)
	copy(key[4:], txid[:])
	switch v[1] {
	case 0x01:
		var a [4]byte
		copy(a[:], v[4:8])
		if xor {
			for i := range a {
				a[i] ^= key[i]
			}
		}
		return netip.AddrPortFrom(netip.AddrFrom4(a), port), true
	case 0x02:
		if len(v) < 20 {
			return netip.AddrPort{}, false
		}
		var a [16]byte
		copy(a[:], v[4:20])
		if xor {
			for i := range a {
				a[i] ^= key[i]
			}
		}
		return netip.AddrPortFrom(netip.AddrFrom16(a), port), true
	}
	return netip.AddrPort{}, false
}

// STUNMappedAddr pregunta a un servidor STUN qué IP pública ve.
// network es "udp4" o "udp6".
func STUNMappedAddr(ctx context.Context, network, server string) (netip.Addr, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, network, server)
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()
	msg, txid := stunRequest()
	buf := make([]byte, 1024)
	for _, wait := range []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second} {
		if ctx.Err() != nil {
			return netip.Addr{}, ctx.Err()
		}
		if _, err := conn.Write(msg); err != nil {
			return netip.Addr{}, err
		}
		_ = conn.SetReadDeadline(time.Now().Add(wait))
		n, err := conn.Read(buf)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return netip.Addr{}, err
		}
		ap, err := parseSTUNResponse(buf[:n], txid)
		if err != nil {
			return netip.Addr{}, err
		}
		return ap.Addr().Unmap(), nil
	}
	return netip.Addr{}, errors.New("stun: sin respuesta")
}
