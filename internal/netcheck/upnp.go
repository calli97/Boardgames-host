package netcheck

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// UPnP-IGD: descubrir el router (por SSDP o, si nadie responde, probando las
// URL de descripción más comunes en la puerta de enlace) y pedirle
// GetExternalIPAddress.

const ssdpAddr = "239.255.255.250:1900"

// ErrUPnPNoControl indica que el router publica su descripción UPnP pero no
// atiende el pedido de IP externa (control deshabilitado, 404/500, etc.).
var ErrUPnPNoControl = errors.New("upnp: el router publica UPnP pero no responde al pedido de IP (probá reiniciar el router)")

var errSSDPNoReply = errors.New("upnp: ningún router respondió (UPnP desactivado o no soportado)")

// lanClient no usa proxy: el router está en la red local.
var lanClient = &http.Client{
	Timeout:   3 * time.Second,
	Transport: &http.Transport{Proxy: nil},
}

// probeClient es para adivinar URLs de descripción: timeout corto.
var probeClient = &http.Client{
	Timeout:   1500 * time.Millisecond,
	Transport: &http.Transport{Proxy: nil},
}

// ssdpSearchTargets son los ST que se mandan en el M-SEARCH.
var ssdpSearchTargets = []string{
	"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
	"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
	"urn:schemas-upnp-org:service:WANIPConnection:2",
	"urn:schemas-upnp-org:service:WANIPConnection:1",
	"upnp:rootdevice",
}

// wellKnownDescPaths son puertos y rutas típicos de la descripción del IGD
// en routers hogareños (libupnp/linux-igd, miniupnpd, Fritz!Box, Windows ICS).
var wellKnownDescPaths = []struct {
	Port int
	Path string
}{
	{49152, "/gatedesc.xml"},
	{5000, "/rootDesc.xml"},
	{1900, "/rootDesc.xml"},
	{1900, "/gatedesc.xml"},
	{49000, "/igddesc.xml"},
	{2869, "/upnphost/udhisapi.dll?content=uuid:"}, // casi nunca sirve sin uuid; queda último
}

// fallbackDescURLs arma las URL conocidas para la puerta de enlace gw.
func fallbackDescURLs(gw netip.Addr) []string {
	if !gw.IsValid() {
		return nil
	}
	out := make([]string, 0, len(wellKnownDescPaths))
	for _, p := range wellKnownDescPaths {
		if strings.Contains(p.Path, "uuid:") {
			continue // sin el uuid del dispositivo no se puede armar
		}
		out = append(out, "http://"+net.JoinHostPort(gw.String(), strconv.Itoa(p.Port))+p.Path)
	}
	return out
}

// descCandidates ordena las URL a probar: primero las que respondieron por
// SSDP y después las conocidas, sin repetir.
func descCandidates(ssdp []string, gw netip.Addr) []string {
	var out []string
	for _, u := range append(slices.Clone(ssdp), fallbackDescURLs(gw)...) {
		if !slices.Contains(out, u) {
			out = append(out, u)
		}
	}
	return out
}

// ssdpDiscover manda un M-SEARCH y devuelve las URL LOCATION que respondan.
// Si lanIP es válida, el socket se ata a esa IP para que el multicast salga
// por la interfaz de la LAN y no por docker0 u otra interfaz virtual.
func ssdpDiscover(ctx context.Context, lanIP netip.Addr, wait time.Duration) ([]string, error) {
	var laddr *net.UDPAddr
	if lanIP.IsValid() && lanIP.Is4() {
		laddr = &net.UDPAddr{IP: lanIP.AsSlice()}
	}
	conn, err := net.ListenUDP("udp4", laddr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	dst, err := net.ResolveUDPAddr("udp4", ssdpAddr)
	if err != nil {
		return nil, err
	}
	for _, st := range ssdpSearchTargets {
		req := "M-SEARCH * HTTP/1.1\r\nHOST: " + ssdpAddr + "\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: " + st + "\r\n\r\n"
		if _, err := conn.WriteTo([]byte(req), dst); err != nil {
			return nil, err
		}
	}
	deadline := time.Now().Add(wait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetReadDeadline(deadline)
	seen := map[string]bool{}
	var locs []string
	buf := make([]byte, 2048)
	for {
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			break // timeout: terminó la espera
		}
		if loc := parseSSDPLocation(buf[:n]); loc != "" && !seen[loc] {
			seen[loc] = true
			locs = append(locs, loc)
		}
	}
	if len(locs) == 0 {
		return nil, errSSDPNoReply
	}
	return locs, nil
}

func parseSSDPLocation(b []byte) string {
	resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(b)), nil)
	if err != nil {
		return ""
	}
	resp.Body.Close()
	return resp.Header.Get("Location")
}

type upnpRoot struct {
	URLBase string     `xml:"URLBase"`
	Device  upnpDevice `xml:"device"`
}

type upnpDevice struct {
	Services []upnpService `xml:"serviceList>service"`
	Devices  []upnpDevice  `xml:"deviceList>device"`
}

type upnpService struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

// wanService es un servicio WAN con su URL de control absoluta.
type wanService struct {
	ServiceType string
	ControlURL  string
}

// wanRank ordena los tipos de servicio: WANIPConnection:2, :1, después PPP.
func wanRank(st string) int {
	switch {
	case strings.Contains(st, ":WANIPConnection:2"):
		return 0
	case strings.Contains(st, ":WANIPConnection:"):
		return 1
	case strings.Contains(st, ":WANPPPConnection:"):
		return 2
	}
	return -1
}

// findWANServices busca los servicios WANIPConnection/WANPPPConnection y los
// devuelve ordenados por preferencia, con la URL de control absoluta.
func findWANServices(descXML []byte, location string) ([]wanService, error) {
	var root upnpRoot
	if err := xml.Unmarshal(descXML, &root); err != nil {
		return nil, fmt.Errorf("upnp: descripción inválida: %w", err)
	}
	base := location
	if strings.TrimSpace(root.URLBase) != "" {
		base = strings.TrimSpace(root.URLBase)
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	var out []wanService
	var walk func(d upnpDevice)
	walk = func(d upnpDevice) {
		for _, s := range d.Services {
			st := strings.TrimSpace(s.ServiceType)
			if wanRank(st) < 0 {
				continue
			}
			ref, err := url.Parse(strings.TrimSpace(s.ControlURL))
			if err != nil {
				continue
			}
			out = append(out, wanService{ServiceType: st, ControlURL: baseURL.ResolveReference(ref).String()})
		}
		for _, c := range d.Devices {
			walk(c)
		}
	}
	walk(root.Device)
	if len(out) == 0 {
		return nil, errors.New("upnp: el dispositivo no tiene servicio WAN")
	}
	slices.SortStableFunc(out, func(a, b wanService) int { return wanRank(a.ServiceType) - wanRank(b.ServiceType) })
	return out, nil
}

// soapAttempts devuelve los pares (serviceType, controlURL) a probar: cada
// servicio con su tipo y, si es WANIPConnection:2, también como :1 (hay
// routers que solo aceptan la acción con el tipo v1).
func soapAttempts(svcs []wanService) []wanService {
	var out []wanService
	add := func(w wanService) {
		if !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	for _, s := range svcs {
		add(s)
		if strings.Contains(s.ServiceType, ":WANIPConnection:2") {
			add(wanService{ServiceType: strings.Replace(s.ServiceType, ":WANIPConnection:2", ":WANIPConnection:1", 1), ControlURL: s.ControlURL})
		}
	}
	return out
}

// parseExternalIPSOAP extrae NewExternalIPAddress de la respuesta SOAP.
func parseExternalIPSOAP(b []byte) (netip.Addr, error) {
	dec := xml.NewDecoder(bytes.NewReader(b))
	for {
		tok, err := dec.Token()
		if err != nil {
			return netip.Addr{}, errors.New("upnp: respuesta sin NewExternalIPAddress")
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "NewExternalIPAddress" {
			var s string
			if err := dec.DecodeElement(&s, &se); err != nil {
				return netip.Addr{}, err
			}
			ip, err := netip.ParseAddr(strings.TrimSpace(s))
			if err != nil {
				return netip.Addr{}, fmt.Errorf("upnp: IP externa inválida %q", s)
			}
			return ip.Unmap(), nil
		}
	}
}

// soapStatusError es una respuesta HTTP distinta de 200 al pedido SOAP.
type soapStatusError struct{ Status string }

func (e *soapStatusError) Error() string { return "upnp: el router respondió " + e.Status }

func upnpGetExternalIP(ctx context.Context, serviceType, controlURL string) (netip.Addr, error) {
	body := `<?xml version="1.0"?>` +
		`<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">` +
		`<s:Body><u:GetExternalIPAddress xmlns:u="` + serviceType + `"/></s:Body></s:Envelope>`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, controlURL, strings.NewReader(body))
	if err != nil {
		return netip.Addr{}, err
	}
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+serviceType+`#GetExternalIPAddress"`)
	res, err := lanClient.Do(req)
	if err != nil {
		return netip.Addr{}, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return netip.Addr{}, err
	}
	if res.StatusCode != http.StatusOK {
		return netip.Addr{}, &soapStatusError{Status: res.Status}
	}
	return parseExternalIPSOAP(b)
}

// fetchDesc baja la descripción UPnP de loc.
func fetchDesc(ctx context.Context, c *http.Client, loc string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loc, nil)
	if err != nil {
		return nil, err
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upnp: %s respondió %s", loc, res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 256<<10))
}

// UPnPExternalAddr busca el router (SSDP desde lanIP y, si nadie responde,
// las URL conocidas de gw) y le pide su IP WAN. Si encuentra la descripción
// pero el control responde con error HTTP, devuelve ErrUPnPNoControl.
func UPnPExternalAddr(ctx context.Context, gw, lanIP netip.Addr) (netip.Addr, error) {
	locs, ssdpErr := ssdpDiscover(ctx, lanIP, 2500*time.Millisecond)
	var (
		lastErr    error = ssdpErr
		foundDesc  bool
		onlyStatus = true // todos los fallos de control fueron respuestas HTTP != 200
	)
	for _, loc := range descCandidates(locs, gw) {
		if ctx.Err() != nil {
			break
		}
		client := probeClient
		if slices.Contains(locs, loc) {
			client = lanClient
		}
		desc, err := fetchDesc(ctx, client, loc)
		if err != nil {
			continue // URL adivinada que no existe: seguir
		}
		svcs, err := findWANServices(desc, loc)
		if err != nil {
			lastErr = err
			continue
		}
		foundDesc = true
		for _, a := range soapAttempts(svcs) {
			ip, err := upnpGetExternalIP(ctx, a.ServiceType, a.ControlURL)
			if err == nil {
				return ip, nil
			}
			var se *soapStatusError
			if !errors.As(err, &se) {
				onlyStatus = false
			}
			lastErr = err
		}
	}
	if foundDesc && onlyStatus {
		return netip.Addr{}, ErrUPnPNoControl
	}
	if lastErr == nil {
		lastErr = errSSDPNoReply
	}
	return netip.Addr{}, lastErr
}
