package netcheck

import (
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

var ip = netip.MustParseAddr

func TestClassify(t *testing.T) {
	cases := map[string]Kind{
		"192.168.0.23":      KindPrivate,
		"10.1.2.3":          KindPrivate,
		"172.20.0.1":        KindPrivate,
		"100.72.14.9":       KindCGNAT,
		"100.127.255.255":   KindCGNAT,
		"100.128.0.1":       KindPublic,
		"181.45.10.20":      KindPublic,
		"127.0.0.1":         KindLoopback,
		"169.254.1.1":       KindLinkLocal,
		"203.0.113.5":       KindOther,
		"2800:810:1234::1":  KindGlobal6,
		"fd00::1":           KindULA,
		"fe80::1":           KindLinkLocal,
		"2001:db8::1":       KindOther,
		"::ffff:100.64.0.1": KindCGNAT,
	}
	for s, want := range cases {
		if got := Classify(ip(s)); got != want {
			t.Errorf("Classify(%s) = %s, quiero %s", s, got, want)
		}
	}
}

func TestDecide(t *testing.T) {
	lan := []LocalAddr{{Iface: "eth0", IP: ip("192.168.0.23"), Kind: KindPrivate}}
	vps := []LocalAddr{{Iface: "eth0", IP: ip("181.45.10.20"), Kind: KindPublic}}
	var none netip.Addr
	cases := []struct {
		name  string
		local []LocalAddr
		seen  netip.Addr
		wan   netip.Addr
		want  Verdict
	}{
		{"vps", vps, ip("181.45.10.20"), none, VerdictPublicDirect},
		{"router con ip publica", lan, ip("181.45.10.20"), ip("181.45.10.20"), VerdictNATPublic},
		{"cgnat", lan, ip("181.45.10.20"), ip("100.72.14.9"), VerdictCGNAT},
		{"doble nat", lan, ip("181.45.10.20"), ip("192.168.1.2"), VerdictDoubleNAT},
		{"wan publica distinta", lan, ip("181.45.10.20"), ip("190.1.1.1"), VerdictNATMismatch},
		{"router mudo", lan, ip("181.45.10.20"), none, VerdictNATUnknown},
		{"sin internet", lan, none, none, VerdictOffline},
		{"sin internet pero cgnat", lan, none, ip("100.72.14.9"), VerdictCGNAT},
	}
	for _, c := range cases {
		if got := Decide(c.local, c.seen, c.wan); got != c.want {
			t.Errorf("%s: %s, quiero %s", c.name, got, c.want)
		}
	}
}

func TestParseProcRoute(t *testing.T) {
	const route = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"wlan0\t0000A8C0\t00000000\t0001\t0\t0\t600\t00FFFFFF\t0\t0\t0\n" +
		"wlan0\t00000000\t0100A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n"
	gw, iface, err := parseProcRoute(strings.NewReader(route))
	if err != nil {
		t.Fatal(err)
	}
	if gw != ip("192.168.0.1") || iface != "wlan0" {
		t.Fatalf("got %s %s", gw, iface)
	}
	if _, _, err := parseProcRoute(strings.NewReader(strings.SplitN(route, "\n", 3)[0] + "\n")); err == nil {
		t.Fatal("sin ruta por defecto debería fallar")
	}
}

func TestSTUNRoundTrip(t *testing.T) {
	_, txid := stunRequest()
	want := netip.MustParseAddrPort("181.45.10.20:54321")
	// Armar una respuesta Binding Success con XOR-MAPPED-ADDRESS.
	attr := make([]byte, 12)
	binary.BigEndian.PutUint16(attr[0:], stunAttrXorMapped)
	binary.BigEndian.PutUint16(attr[2:], 8)
	attr[5] = 0x01
	binary.BigEndian.PutUint16(attr[6:], want.Port()^(stunMagic>>16))
	a := want.Addr().As4()
	binary.BigEndian.PutUint32(attr[8:], binary.BigEndian.Uint32(a[:])^stunMagic)
	msg := make([]byte, stunHeaderLen)
	binary.BigEndian.PutUint16(msg[0:], stunBindingSuccess)
	binary.BigEndian.PutUint16(msg[2:], uint16(len(attr)))
	binary.BigEndian.PutUint32(msg[4:], stunMagic)
	copy(msg[8:], txid[:])
	msg = append(msg, attr...)

	got, err := parseSTUNResponse(msg, txid)
	if err != nil || got != want {
		t.Fatalf("got %v, %v", got, err)
	}
	var other [12]byte
	if _, err := parseSTUNResponse(msg, other); err == nil {
		t.Fatal("txid distinto debería fallar")
	}
}

func TestSTUNAgainstLocalServer(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	go func() { // servidor STUN de juguete: responde la dirección de origen
		buf := make([]byte, 1500)
		n, from, err := pc.ReadFrom(buf)
		if err != nil || n < stunHeaderLen {
			return
		}
		u := from.(*net.UDPAddr)
		resp := make([]byte, stunHeaderLen+12)
		binary.BigEndian.PutUint16(resp[0:], stunBindingSuccess)
		binary.BigEndian.PutUint16(resp[2:], 12)
		copy(resp[4:20], buf[4:20])
		binary.BigEndian.PutUint16(resp[20:], stunAttrXorMapped)
		binary.BigEndian.PutUint16(resp[22:], 8)
		resp[25] = 1
		binary.BigEndian.PutUint16(resp[26:], uint16(u.Port)^(stunMagic>>16))
		binary.BigEndian.PutUint32(resp[28:], binary.BigEndian.Uint32(u.IP.To4())^stunMagic)
		_, _ = pc.WriteTo(resp, from)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, err := STUNMappedAddr(ctx, "udp4", pc.LocalAddr().String())
	if err != nil || got != ip("127.0.0.1") {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestParseNATPMP(t *testing.T) {
	b := []byte{0, 128, 0, 0, 0, 0, 0, 42, 100, 72, 14, 9}
	got, err := parseNATPMPResponse(b)
	if err != nil || got != ip("100.72.14.9") {
		t.Fatalf("got %v, %v", got, err)
	}
	b[3] = 3 // network failure
	if _, err := parseNATPMPResponse(b); err == nil {
		t.Fatal("código de error debería fallar")
	}
}

func TestUPnPParsing(t *testing.T) {
	desc := `<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
 <device>
  <deviceType>urn:schemas-upnp-org:device:InternetGatewayDevice:1</deviceType>
  <deviceList><device>
   <deviceType>urn:schemas-upnp-org:device:WANDevice:1</deviceType>
   <deviceList><device>
    <deviceType>urn:schemas-upnp-org:device:WANConnectionDevice:1</deviceType>
    <serviceList><service>
     <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
     <controlURL>/ctl/IPConn</controlURL>
    </service></serviceList>
   </device></deviceList>
  </device></deviceList>
 </device>
</root>`
	svcs, err := findWANServices([]byte(desc), "http://192.168.0.1:5000/rootDesc.xml")
	if err != nil {
		t.Fatal(err)
	}
	if len(svcs) != 1 || svcs[0].ServiceType != "urn:schemas-upnp-org:service:WANIPConnection:1" || svcs[0].ControlURL != "http://192.168.0.1:5000/ctl/IPConn" {
		t.Fatalf("got %+v", svcs)
	}
	soap := `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body>
<u:GetExternalIPAddressResponse xmlns:u="urn:schemas-upnp-org:service:WANIPConnection:1">
<NewExternalIPAddress>100.72.14.9</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`
	got, err := parseExternalIPSOAP([]byte(soap))
	if err != nil || got != ip("100.72.14.9") {
		t.Fatalf("got %v, %v", got, err)
	}
	loc := parseSSDPLocation([]byte("HTTP/1.1 200 OK\r\nCACHE-CONTROL: max-age=120\r\nLOCATION: http://192.168.0.1:5000/rootDesc.xml\r\nST: upnp:rootdevice\r\n\r\n"))
	if loc != "http://192.168.0.1:5000/rootDesc.xml" {
		t.Fatalf("location %q", loc)
	}
}

func TestUPnPGetExternalIP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("SOAPAction"), "#GetExternalIPAddress") {
			http.Error(w, "acción", 400)
			return
		}
		_, _ = w.Write([]byte(`<Envelope><Body><R><NewExternalIPAddress>181.45.10.20</NewExternalIPAddress></R></Body></Envelope>`))
	}))
	defer srv.Close()
	got, err := upnpGetExternalIP(context.Background(), "urn:schemas-upnp-org:service:WANIPConnection:1", srv.URL)
	if err != nil || got != ip("181.45.10.20") {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestConsensus(t *testing.T) {
	rs := []SourceResult{
		{Source: "a", IP: ip("181.45.10.20")},
		{Source: "b", IP: ip("181.45.10.20")},
		{Source: "c", IP: ip("190.1.1.1")},
		{Source: "d", Err: "timeout"},
		{Source: "e", IP: ip("2800:810::1")},
	}
	got, agree := consensus(rs, true)
	if got != ip("181.45.10.20") || agree {
		t.Fatalf("got %v agree=%v", got, agree)
	}
	got6, _ := consensus(rs, false)
	if got6 != ip("2800:810::1") {
		t.Fatalf("v6 %v", got6)
	}
}

func TestProbeEndToEnd(t *testing.T) {
	// El "host" abre un puerto con el nonce; el probe se conecta de vuelta.
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	nonce := newNonce()
	host := &http.Server{Handler: nonceHandler(nonce)}
	go func() { _ = host.Serve(ln) }()
	defer host.Close()

	probe := httptest.NewServer(ProbeHandler(ProbeServerConfig{Token: "secreto", MinInterval: time.Nanosecond, DialTimeout: 2 * time.Second}))
	defer probe.Close()

	ok := AskProbe(context.Background(), probe.URL, "4", port, nonce, "secreto", 5*time.Second)
	if !ok.Reachable || ok.IP != "127.0.0.1" {
		t.Fatalf("alcanzable esperado: %+v", ok)
	}
	bad := AskProbe(context.Background(), probe.URL, "4", port, newNonce(), "secreto", 5*time.Second)
	if bad.Reachable {
		t.Fatalf("nonce distinto no debería dar alcanzable: %+v", bad)
	}
	noTok := AskProbe(context.Background(), probe.URL, "4", port, nonce, "otro", 5*time.Second)
	if noTok.Reachable || noTok.Error == "" {
		t.Fatalf("token malo debería fallar: %+v", noTok)
	}
	host.Close()
	closed := AskProbe(context.Background(), probe.URL, "4", port, nonce, "secreto", 5*time.Second)
	if closed.Reachable {
		t.Fatalf("puerto cerrado: %+v", closed)
	}
}

func TestProbeRateLimit(t *testing.T) {
	probe := httptest.NewServer(ProbeHandler(ProbeServerConfig{MinInterval: time.Hour, DialTimeout: 200 * time.Millisecond}))
	defer probe.Close()
	_ = AskProbe(context.Background(), probe.URL, "4", 1, newNonce(), "", 2*time.Second)
	second := AskProbe(context.Background(), probe.URL, "4", 1, newNonce(), "", 2*time.Second)
	if !strings.Contains(second.Error, "demasiados") {
		t.Fatalf("esperaba rate limit: %+v", second)
	}
}

func TestWriteText(t *testing.T) {
	r := Report{
		Local:    []LocalAddr{{Iface: "eth0", IP: ip("192.168.0.23"), Kind: KindPrivate}},
		SeenIPv4: ip("181.45.10.20"), SeenIPv4Agree: true,
		RouterWAN: ip("100.72.14.9"), RouterWANMethod: "UPnP",
		Port:   8080,
		Reach4: &ProbeResult{Family: "IPv4", Reachable: false},
	}
	r.Verdict = Decide(r.Local, r.SeenIPv4, r.RouterWAN)
	r.Suggestions = suggest(r)
	var sb strings.Builder
	r.WriteText(&sb, false)
	out := sb.String()
	for _, want := range []string{"192.168.0.23", "181.45.10.20", "100.72.14.9", "CGNAT detectado", "Puerto 8080", "relay"} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en:\n%s", want, out)
		}
	}
}
