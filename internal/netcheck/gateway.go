package netcheck

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

// errNoGateway se devuelve si no hay ruta por defecto IPv4.
var errNoGateway = errors.New("no se encontró la puerta de enlace IPv4")

// DefaultGateway devuelve el router IPv4 por defecto (Linux, vía /proc/net/route).
func DefaultGateway() (netip.Addr, string, error) {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return netip.Addr{}, "", err
	}
	defer f.Close()
	return parseProcRoute(f)
}

// parseProcRoute lee el formato de /proc/net/route: las direcciones están en
// hexadecimal, en el orden de bytes de la máquina (little-endian en x86/arm).
func parseProcRoute(r io.Reader) (netip.Addr, string, error) {
	const rtfGateway = 0x2
	sc := bufio.NewScanner(r)
	first := true
	for sc.Scan() {
		if first { // encabezado
			first = false
			continue
		}
		f := strings.Fields(sc.Text())
		if len(f) < 4 || f[1] != "00000000" {
			continue
		}
		flags, err := strconv.ParseUint(f[3], 16, 32)
		if err != nil || flags&rtfGateway == 0 {
			continue
		}
		raw, err := hex.DecodeString(f[2])
		if err != nil || len(raw) != 4 {
			continue
		}
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], binary.LittleEndian.Uint32(raw))
		return netip.AddrFrom4(b), f[0], nil
	}
	if err := sc.Err(); err != nil {
		return netip.Addr{}, "", err
	}
	return netip.Addr{}, "", errNoGateway
}
