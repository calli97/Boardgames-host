package netinfo

import (
	"net/netip"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/calli97/Boardgames-host/internal/netcheck"
)

var ip = netip.MustParseAddr

func sampleReport() netcheck.Report {
	return netcheck.Report{
		Local: []netcheck.LocalAddr{
			{Iface: "eth0", IP: ip("192.168.0.100"), Kind: netcheck.KindPrivate},
			{Iface: "eth0", IP: ip("2001:db8:abc:def::aaaa"), Kind: netcheck.KindGlobal6, Temporary: true},
			{Iface: "eth0", IP: ip("2001:db8:abc:def::1"), Kind: netcheck.KindGlobal6},
		},
		SeenIPv4: ip("198.51.100.236"), SeenIPv6: ip("2001:db8:abc:def::aaaa"),
		Verdict:     netcheck.VerdictNATPublic,
		Suggestions: []string{"Abrí el puerto en el router."},
	}
}

func checkBox(t *testing.T, out string) {
	t.Helper()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	w := utf8.RuneCountInString(lines[0])
	for _, l := range lines {
		if utf8.RuneCountInString(l) != w {
			t.Errorf("línea desalineada (%d vs %d): %q", utf8.RuneCountInString(l), w, l)
		}
	}
	if !strings.HasPrefix(lines[0], "┌") || !strings.HasPrefix(lines[len(lines)-1], "└") {
		t.Errorf("falta el recuadro:\n%s", out)
	}
}

func TestBannerReachable(t *testing.T) {
	rep := sampleReport()
	rep.Reach4 = &netcheck.ProbeResult{Family: "IPv4", Reachable: true}
	rep.Reach6 = &netcheck.ProbeResult{Family: "IPv6", Reachable: false, Error: "timeout"}
	in := FromReport(rep, "", 8080)
	out := in.Banner("v0.1", "nahuel")
	checkBox(t, out)
	for _, want := range []string{
		"BoardGames Host v0.1 corriendo",
		"Local:    http://192.168.0.100:8080",
		"Internet: http://198.51.100.236:8080  ✔ alcanzable",
		"IPv6:     http://[2001:db8:abc:def::1]:8080  ✘ no alcanzable",
		"Admin:    nahuel",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en:\n%s", want, out)
		}
	}
	if strings.Contains(out, "⚠") {
		t.Errorf("alcanzable no lleva sugerencia:\n%s", out)
	}
	if strings.Contains(out, "::aaaa") {
		t.Errorf("no debería mostrar la IPv6 temporaria:\n%s", out)
	}
}

func TestBannerNotReachableOrUnknown(t *testing.T) {
	rep := sampleReport()
	rep.Reach4 = &netcheck.ProbeResult{Family: "IPv4", Reachable: false}
	out := FromReport(rep, "", 8080).Banner("dev", "")
	checkBox(t, out)
	for _, want := range []string{"IPv4:     http://198.51.100.236:8080  ✘ no alcanzable", "⚠ Abrí el puerto en el router."} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Internet:") || strings.Contains(out, "Admin:") {
		t.Errorf("sin prueba OK no se llama Internet; sin admin no hay línea:\n%s", out)
	}

	rep.Reach4 = nil
	out = FromReport(rep, "", 8080).Banner("dev", "")
	if !strings.Contains(out, "? sin probar") {
		t.Errorf("falta sin probar:\n%s", out)
	}

	out = Info{Port: 8080, Local: []string{"http://192.168.0.100:8080"}, Disabled: true}.Banner("dev", "")
	checkBox(t, out)
	if !strings.Contains(out, "--no-netcheck") {
		t.Errorf("falta aviso de --no-netcheck:\n%s", out)
	}
}

func TestLocalURLs(t *testing.T) {
	local := []netcheck.LocalAddr{
		{Iface: "eth0", IP: ip("192.168.0.100"), Kind: netcheck.KindPrivate},
		{Iface: "wlan0", IP: ip("10.0.0.5"), Kind: netcheck.KindPrivate},
		{Iface: "eth0", IP: ip("2800::1"), Kind: netcheck.KindGlobal6},
	}
	got := LocalURLs("", 8080, local)
	if strings.Join(got, ",") != "http://192.168.0.100:8080,http://10.0.0.5:8080" {
		t.Errorf("todas: %v", got)
	}
	if got := LocalURLs("127.0.0.1", 9000, local); len(got) != 1 || got[0] != "http://127.0.0.1:9000" {
		t.Errorf("bind fijo: %v", got)
	}
	if got := LocalURLs("::", 8080, nil); got[0] != "http://127.0.0.1:8080" {
		t.Errorf("sin LAN: %v", got)
	}
}

func TestBannerRelay(t *testing.T) {
	in := Info{Port: 8080, Local: []string{"http://192.168.0.10:8080"}, Disabled: true,
		Relay: &Relay{Addr: "vps.ejemplo.com:7000", URL: "http://vps.ejemplo.com:8080", Connected: true}}
	b := in.Banner("v1", "ana")
	if !strings.Contains(b, "Relay:    http://vps.ejemplo.com:8080  ✔ por el relay") {
		t.Errorf("cartel:\n%s", b)
	}
	in.Relay = &Relay{Addr: "vps.ejemplo.com:7000", Error: "el token del relay no coincide"}
	if b := in.Banner("v1", "ana"); !strings.Contains(b, "✘ el token del relay no coincide") {
		t.Errorf("cartel:\n%s", b)
	}
}
