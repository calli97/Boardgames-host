package netcheck

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Servicios para saber qué IP nos ve internet. Se consultan varios para no
// depender de uno solo (doc 01, punto 2).
var (
	DefaultIPv4Services = []string{"https://api.ipify.org", "https://ifconfig.me/ip", "https://icanhazip.com"}
	DefaultIPv6Services = []string{"https://api6.ipify.org", "https://ifconfig.co/ip"}
	DefaultSTUNServers  = []string{"stun.l.google.com:19302", "stun.cloudflare.com:3478"}
)

// SourceResult es la respuesta de un servicio externo.
type SourceResult struct {
	Source string     `json:"source"`
	IP     netip.Addr `json:"ip,omitzero"`
	Err    string     `json:"error,omitempty"`
}

// familyClient devuelve un cliente HTTP que solo sale por IPv4 ("tcp4") o
// IPv6 ("tcp6"), sin proxy, para que la IP que vea el servicio sea la nuestra.
func familyClient(network string, timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: timeout}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
				return d.DialContext(ctx, network, addr)
			},
			TLSHandshakeTimeout: timeout,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func queryIPService(ctx context.Context, c *http.Client, u string) (netip.Addr, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return netip.Addr{}, err
	}
	req.Header.Set("User-Agent", "bgh-netcheck")
	req.Header.Set("Accept", "text/plain")
	res, err := c.Do(req)
	if err != nil {
		return netip.Addr{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return netip.Addr{}, fmt.Errorf("respondió %s", res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 256))
	if err != nil {
		return netip.Addr{}, err
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(string(b)))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("respuesta inválida %q", strings.TrimSpace(string(b)))
	}
	return ip.Unmap(), nil
}

// SeenAddrs consulta en paralelo los servicios HTTP y STUN de una familia
// ("4" o "6") y devuelve todas las respuestas.
func SeenAddrs(ctx context.Context, family string, httpSvcs, stunSvcs []string, timeout time.Duration) []SourceResult {
	c := familyClient("tcp"+family, timeout)
	results := make([]SourceResult, len(httpSvcs)+len(stunSvcs))
	var wg sync.WaitGroup
	for i, u := range httpSvcs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ip, err := queryIPService(ctx, c, u)
			results[i] = SourceResult{Source: u, IP: ip, Err: errString(err)}
		}()
	}
	for j, s := range stunSvcs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			ip, err := STUNMappedAddr(sctx, "udp"+family, s)
			results[len(httpSvcs)+j] = SourceResult{Source: "stun:" + s, IP: ip, Err: errString(err)}
		}()
	}
	wg.Wait()
	return results
}

// consensus devuelve la IP más repetida entre las respuestas válidas de la
// familia pedida, y si todas coincidieron.
func consensus(rs []SourceResult, want4 bool) (netip.Addr, bool) {
	count := map[netip.Addr]int{}
	var order []netip.Addr
	for _, r := range rs {
		if !r.IP.IsValid() || r.IP.Is4() != want4 {
			continue
		}
		if count[r.IP] == 0 {
			order = append(order, r.IP)
		}
		count[r.IP]++
	}
	var best netip.Addr
	for _, ip := range order {
		if count[ip] > count[best] {
			best = ip
		}
	}
	return best, len(order) <= 1
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
