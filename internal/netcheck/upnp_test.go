package netcheck

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// linuxIGDDesc imita la descripción de un "Linux Internet Gateway Device"
// (libupnp) con WANIPConnection:2 y WANPPPConnection:1, como el de Telecentro.
const linuxIGDDesc = `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
 <device>
  <deviceType>urn:schemas-upnp-org:device:InternetGatewayDevice:2</deviceType>
  <friendlyName>Linux Internet Gateway Device</friendlyName>
  <serviceList><service>
   <serviceType>urn:schemas-upnp-org:service:Layer3Forwarding:1</serviceType>
   <controlURL>/upnp/control/L3F</controlURL>
  </service></serviceList>
  <deviceList><device>
   <deviceType>urn:schemas-upnp-org:device:WANDevice:2</deviceType>
   <serviceList><service>
    <serviceType>urn:schemas-upnp-org:service:WANCommonInterfaceConfig:1</serviceType>
    <controlURL>/upnp/control/WANCommonIFC1</controlURL>
   </service></serviceList>
   <deviceList><device>
    <deviceType>urn:schemas-upnp-org:device:WANConnectionDevice:2</deviceType>
    <serviceList>
     <service>
      <serviceType>urn:schemas-upnp-org:service:WANPPPConnection:1</serviceType>
      <controlURL>/upnp/control/WANPPPConn1</controlURL>
     </service>
     <service>
      <serviceType>urn:schemas-upnp-org:service:WANIPConnection:2</serviceType>
      <controlURL>/upnp/control/WANIPConn1</controlURL>
     </service>
    </serviceList>
   </device></deviceList>
  </device></deviceList>
 </device>
</root>`

func TestFindWANServicesOrder(t *testing.T) {
	svcs, err := findWANServices([]byte(linuxIGDDesc), "http://192.168.0.1:49152/gatedesc.xml")
	if err != nil {
		t.Fatal(err)
	}
	want := []wanService{
		{"urn:schemas-upnp-org:service:WANIPConnection:2", "http://192.168.0.1:49152/upnp/control/WANIPConn1"},
		{"urn:schemas-upnp-org:service:WANPPPConnection:1", "http://192.168.0.1:49152/upnp/control/WANPPPConn1"},
	}
	if !slices.Equal(svcs, want) {
		t.Fatalf("got %+v", svcs)
	}
	att := soapAttempts(svcs)
	wantTypes := []string{
		"urn:schemas-upnp-org:service:WANIPConnection:2",
		"urn:schemas-upnp-org:service:WANIPConnection:1",
		"urn:schemas-upnp-org:service:WANPPPConnection:1",
	}
	if len(att) != len(wantTypes) {
		t.Fatalf("attempts %+v", att)
	}
	for i, a := range att {
		if a.ServiceType != wantTypes[i] {
			t.Errorf("attempt %d = %s, quiero %s", i, a.ServiceType, wantTypes[i])
		}
	}
	if _, err := findWANServices([]byte(`<root><device></device></root>`), "http://x/"); err == nil {
		t.Error("sin servicio WAN debería fallar")
	}
}

func TestDescCandidates(t *testing.T) {
	gw := netip.MustParseAddr("192.168.0.1")
	got := descCandidates([]string{"http://192.168.0.1:5000/rootDesc.xml", "http://192.168.0.1:7777/x.xml"}, gw)
	want := []string{
		"http://192.168.0.1:5000/rootDesc.xml", // SSDP primero
		"http://192.168.0.1:7777/x.xml",
		"http://192.168.0.1:49152/gatedesc.xml",
		"http://192.168.0.1:1900/rootDesc.xml",
		"http://192.168.0.1:1900/gatedesc.xml",
		"http://192.168.0.1:49000/igddesc.xml",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got\n%s", strings.Join(got, "\n"))
	}
	if c := descCandidates(nil, netip.Addr{}); len(c) != 0 {
		t.Fatalf("sin gateway no hay candidatos: %v", c)
	}
}

// fakeIGD levanta un router UPnP falso en 127.0.0.1:port.
func fakeIGD(t *testing.T, port int, control http.HandlerFunc) {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", itoa(port)))
	if err != nil {
		t.Skipf("no se pudo usar el puerto %d: %v", port, err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/gatedesc.xml", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(linuxIGDDesc)) })
	mux.HandleFunc("/upnp/control/", control)
	srv := httptest.NewUnstartedServer(mux)
	srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	t.Cleanup(srv.Close)
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestUPnPFallbackNoControl(t *testing.T) {
	fakeIGD(t, 49152, func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	_, err := UPnPExternalAddr(context.Background(), netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("127.0.0.1"))
	if !errors.Is(err, ErrUPnPNoControl) {
		t.Fatalf("esperaba ErrUPnPNoControl, got %v", err)
	}
}

func TestUPnPFallbackV1Accepted(t *testing.T) {
	// El router solo acepta la acción con el tipo WANIPConnection:1.
	fakeIGD(t, 49152, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("SOAPAction"), "WANIPConnection:1#") {
			http.Error(w, "no", 500)
			return
		}
		_, _ = w.Write([]byte(`<Envelope><Body><R><NewExternalIPAddress>186.22.1.2</NewExternalIPAddress></R></Body></Envelope>`))
	})
	got, err := UPnPExternalAddr(context.Background(), netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("127.0.0.1"))
	if err != nil || got != netip.MustParseAddr("186.22.1.2") {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestParseUFWConf(t *testing.T) {
	cases := map[string]bool{
		"# comentario\nENABLED=yes\nLOGLEVEL=low\n": true,
		"ENABLED=\"yes\"\n":                         true,
		"ENABLED=no\n":                              false,
		"#ENABLED=yes\n":                            false,
		"":                                          false,
	}
	for in, want := range cases {
		if got := parseUFWConf(strings.NewReader(in)); got != want {
			t.Errorf("%q: got %v", in, got)
		}
	}
	dir := t.TempDir()
	old := ufwConfPath
	t.Cleanup(func() { ufwConfPath = old })
	ufwConfPath = filepath.Join(dir, "ufw.conf")
	if UFWActive() {
		t.Error("sin archivo debería ser false")
	}
	if err := os.WriteFile(ufwConfPath, []byte("ENABLED=yes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !UFWActive() {
		t.Error("con ENABLED=yes debería ser true")
	}
}

func TestIsVirtualIface(t *testing.T) {
	for name, want := range map[string]bool{
		"docker0": true, "br-3f2a9c1d": true, "veth12ab": true, "virbr0": true,
		"cni0": true, "flannel.1": true,
		"eth0": false, "wlan0": false, "enp3s0": false, "tailscale0": false, "wg0": false,
	} {
		if got := isVirtualIface(name); got != want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestSuggestUFWAndNoControl(t *testing.T) {
	r := Report{
		Local:   []LocalAddr{{Iface: "eth0", IP: ip("192.168.0.100"), Kind: KindPrivate}},
		Gateway: ip("192.168.0.1"), GatewayIface: "eth0",
		SeenIPv4: ip("198.51.100.236"), SeenIPv4Agree: true,
		RouterUPnPNoControl: true, UFWActive: true, Port: 8080,
	}
	r.Verdict = Decide(r.Local, r.SeenIPv4, r.RouterWAN)
	r.Suggestions = suggest(r)
	var sb strings.Builder
	r.WriteText(&sb, false)
	out := sb.String()
	for _, want := range []string{"publica UPnP pero no responde", "si todavía no permitiste el puerto", "sudo ufw allow 8080/tcp", "reiniciar el router"} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en:\n%s", want, out)
		}
	}
	if strings.Contains(out, "sin UPnP/NAT-PMP") {
		t.Errorf("no debería decir 'sin UPnP/NAT-PMP':\n%s", out)
	}
	if got := lanIPOn(r.Local, "eth0"); got != ip("192.168.0.100") {
		t.Errorf("lanIPOn = %v", got)
	}
}

func TestOfflineReport(t *testing.T) {
	r := Report{
		Local:   []LocalAddr{{Iface: "eth0", IP: ip("192.168.0.100"), Kind: KindPrivate}, {Iface: "eth0", IP: ip("2001:db8:abc:def::1"), Kind: KindGlobal6}},
		Gateway: ip("192.168.0.1"), Offline: true, Port: 8080,
	}
	r.Verdict = Decide(r.Local, r.SeenIPv4, r.RouterWAN)
	if r.Verdict != VerdictOffline {
		t.Fatalf("Decide = %s", r.Verdict)
	}
	r.Verdict = VerdictSkipped // lo que hace Run con --offline
	r.Suggestions = suggest(r)
	var sb strings.Builder
	r.WriteText(&sb, false)
	out := sb.String()
	for _, want := range []string{"modo offline: no se consultó internet", "sin probar (modo offline)"} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en:\n%s", want, out)
		}
	}
	for _, bad := range []string{"¿Hay salida a internet?", "sin IPv4 pública detectable", "falta --probe", "usá --probe"} {
		if strings.Contains(out, bad) {
			t.Errorf("no debería decir %q:\n%s", bad, out)
		}
	}
}

func TestUFWSuggestionHiddenWhenReachable(t *testing.T) {
	base := Report{
		Local:    []LocalAddr{{Iface: "eth0", IP: ip("192.168.0.100"), Kind: KindPrivate}},
		SeenIPv4: ip("198.51.100.236"), SeenIPv4Agree: true, SeenIPv6: ip("2001:db8:abc:def::1"),
		UFWActive: true, Port: 8080,
	}
	base.Verdict = Decide(base.Local, base.SeenIPv4, base.RouterWAN)
	for name, tc := range map[string]struct {
		r4, r6 *ProbeResult
		want   bool
	}{
		"sin probe":          {nil, nil, true},
		"v4 cerrado":         {&ProbeResult{Family: "IPv4"}, &ProbeResult{Family: "IPv6"}, true},
		"v4 alcanzable":      {&ProbeResult{Family: "IPv4", Reachable: true}, nil, false},
		"solo v6 alcanzable": {&ProbeResult{Family: "IPv4"}, &ProbeResult{Family: "IPv6", Reachable: true}, false},
	} {
		r := base
		r.Reach4, r.Reach6 = tc.r4, tc.r6
		got := strings.Contains(strings.Join(suggest(r), "\n"), "ufw está activo")
		if got != tc.want {
			t.Errorf("%s: aviso de ufw = %v, quiero %v", name, got, tc.want)
		}
	}
}

func TestParseIfInet6AndStable(t *testing.T) {
	in := `20010db80abc0defa8bbccfffe001122 02 40 00 00     eth0
20010db80abc0def000000000000aaaa 02 40 00 01     eth0
fe80000000000000a8bbccfffe001122 02 40 20 80     eth0
`
	m := parseIfInet6(strings.NewReader(in))
	if m[netip.MustParseAddr("2001:db8:abc:def::aaaa")].Flags&ifaFTemporary == 0 {
		t.Errorf("la ::aaaa es temporaria: %v", m)
	}
	if e := m[netip.MustParseAddr("2001:db8:abc:def:a8bb:ccff:fe00:1122")]; e.Flags != 0 || e.PrefixLen != 64 {
		t.Errorf("la estable: %+v", e)
	}
	local := []LocalAddr{
		{IP: netip.MustParseAddr("2001:db8:abc:def::aaaa"), Kind: KindGlobal6, Temporary: true, PrefixLen: 64},
		{IP: netip.MustParseAddr("2001:db8:abc:def::1"), Kind: KindGlobal6, PrefixLen: 64},
		{IP: netip.MustParseAddr("2001:db8:abc:def::2"), Kind: KindGlobal6, PrefixLen: 64},
	}
	if got := StableIPv6(local, netip.MustParseAddr("2001:db8:abc:def::aaaa")); got != netip.MustParseAddr("2001:db8:abc:def::1") {
		t.Errorf("vista temporaria → primera estable, got %v", got)
	}
	if got := StableIPv6(local, netip.MustParseAddr("2001:db8:abc:def::2")); got != netip.MustParseAddr("2001:db8:abc:def::2") {
		t.Errorf("vista estable → esa, got %v", got)
	}
}

func TestRunProbeExternalNonce(t *testing.T) {
	// El puerto ya lo atiende "bgh start" (acá un httptest con el nonce):
	// netcheck no debe intentar abrirlo y la prueba tiene que dar OK.
	nonce := NewNonce()
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+ProbePath, NonceHandler(nonce))
	host := httptest.NewServer(mux)
	defer host.Close()
	port := host.Listener.Addr().(*net.TCPAddr).Port

	probe := httptest.NewServer(ProbeHandler(ProbeServerConfig{MinInterval: time.Nanosecond, DialTimeout: 2 * time.Second}))
	defer probe.Close()

	var r Report
	runProbe(context.Background(), &r, Options{Port: port, ProbeURL: probe.URL, ProbeNonce: nonce, Timeout: time.Second})
	if r.ProbeError != "" || r.Reach4 == nil || !r.Reach4.Reachable {
		t.Fatalf("esperaba alcanzable con nonce externo: err=%q reach=%+v", r.ProbeError, r.Reach4)
	}
	// Sin nonce externo, netcheck intenta abrir el puerto ocupado y falla.
	var r2 Report
	runProbe(context.Background(), &r2, Options{Port: port, ProbeURL: probe.URL, Timeout: time.Second})
	if r2.ProbeError == "" {
		t.Fatalf("con el puerto ocupado debería fallar: %+v", r2)
	}
}

// Caso real de la PC de Nahuel: una /128 de DHCPv6 (lease de ~35 min, la que
// usa para salir y la que ven los servicios externos) y la SLAAC /64 EUI-64.
const nahuelIfInet6 = `20010db80abc0defa8bbccfffe001122 02 40 00 00     eth0
fe80000000000000a8bbccfffe001122 02 40 20 80     eth0
00000000000000000000000000000001 01 80 10 80       lo
20010db80abc0def1c2d3e4f05167a8b 02 80 00 00     eth0
20010db80abc0defaaaabbbbccccdddd 02 40 00 01     eth0
`

func TestStableIPv6PrefersSLAACOverSeenDHCPv6(t *testing.T) {
	path := filepath.Join(t.TempDir(), "if_inet6")
	if err := os.WriteFile(path, []byte(nahuelIfInet6), 0o644); err != nil {
		t.Fatal(err)
	}
	old := ifInet6Path
	t.Cleanup(func() { ifInet6Path = old })
	ifInet6Path = path
	flags := readIfInet6Flags()

	var local []LocalAddr
	for _, s := range []string{"2001:db8:abc:def:1c2d:3e4f:516:7a8b", "2001:db8:abc:def:aaaa:bbbb:cccc:dddd", "2001:db8:abc:def:a8bb:ccff:fe00:1122"} {
		a := netip.MustParseAddr(s)
		e := flags[a]
		local = append(local, LocalAddr{Iface: "eth0", IP: a, Kind: KindGlobal6, Temporary: e.Flags&ifaFTemporary != 0, PrefixLen: e.PrefixLen})
	}
	seen := netip.MustParseAddr("2001:db8:abc:def:1c2d:3e4f:516:7a8b")
	if got := StableIPv6(local, seen); got != netip.MustParseAddr("2001:db8:abc:def:a8bb:ccff:fe00:1122") {
		t.Fatalf("esperaba la SLAAC EUI-64, got %v", got)
	}
	// Solo la /128 de DHCPv6 y la temporaria: queda la de DHCPv6.
	if got := StableIPv6(local[:2], seen); got != seen {
		t.Fatalf("sin SLAAC: got %v", got)
	}
}
