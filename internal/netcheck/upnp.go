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
	"strings"
	"time"
)

// UPnP-IGD: descubrir el router por SSDP y pedirle GetExternalIPAddress.

const ssdpAddr = "239.255.255.250:1900"

// lanClient no usa proxy: el router está en la red local.
var lanClient = &http.Client{
	Timeout:   3 * time.Second,
	Transport: &http.Transport{Proxy: nil},
}

// ssdpDiscover manda un M-SEARCH y devuelve las URL LOCATION que respondan.
func ssdpDiscover(ctx context.Context, wait time.Duration) ([]string, error) {
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	dst, err := net.ResolveUDPAddr("udp4", ssdpAddr)
	if err != nil {
		return nil, err
	}
	for _, st := range []string{
		"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
		"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
		"urn:schemas-upnp-org:service:WANIPConnection:1",
	} {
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
		return nil, errors.New("upnp: ningún router respondió (UPnP desactivado o no soportado)")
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

// findWANService busca el servicio WANIPConnection o WANPPPConnection y
// devuelve su tipo y la URL de control absoluta.
func findWANService(descXML []byte, location string) (serviceType, controlURL string, err error) {
	var root upnpRoot
	if err := xml.Unmarshal(descXML, &root); err != nil {
		return "", "", fmt.Errorf("upnp: descripción inválida: %w", err)
	}
	base := location
	if root.URLBase != "" {
		base = root.URLBase
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return "", "", err
	}
	var walk func(d upnpDevice) *upnpService
	walk = func(d upnpDevice) *upnpService {
		for i, s := range d.Services {
			if strings.Contains(s.ServiceType, ":WANIPConnection:") || strings.Contains(s.ServiceType, ":WANPPPConnection:") {
				return &d.Services[i]
			}
		}
		for _, c := range d.Devices {
			if s := walk(c); s != nil {
				return s
			}
		}
		return nil
	}
	s := walk(root.Device)
	if s == nil {
		return "", "", errors.New("upnp: el dispositivo no tiene servicio WAN")
	}
	ref, err := url.Parse(strings.TrimSpace(s.ControlURL))
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(s.ServiceType), baseURL.ResolveReference(ref).String(), nil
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
		return netip.Addr{}, fmt.Errorf("upnp: el router respondió %s", res.Status)
	}
	return parseExternalIPSOAP(b)
}

// UPnPExternalAddr descubre el router por SSDP y le pide su IP WAN.
func UPnPExternalAddr(ctx context.Context) (netip.Addr, error) {
	locs, err := ssdpDiscover(ctx, 2500*time.Millisecond)
	if err != nil {
		return netip.Addr{}, err
	}
	var lastErr error
	for _, loc := range locs {
		ip, err := func() (netip.Addr, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, loc, nil)
			if err != nil {
				return netip.Addr{}, err
			}
			res, err := lanClient.Do(req)
			if err != nil {
				return netip.Addr{}, err
			}
			defer res.Body.Close()
			desc, err := io.ReadAll(io.LimitReader(res.Body, 256<<10))
			if err != nil {
				return netip.Addr{}, err
			}
			st, ctl, err := findWANService(desc, loc)
			if err != nil {
				return netip.Addr{}, err
			}
			return upnpGetExternalIP(ctx, st, ctl)
		}()
		if err == nil {
			return ip, nil
		}
		lastErr = err
	}
	return netip.Addr{}, lastErr
}
