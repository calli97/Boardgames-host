package auth

import (
	"net/netip"
	"sync"
	"time"
)

// Limiter cuenta los logins fallidos por IP: después de Max fallos dentro de
// Window, bloquea esa IP hasta que el fallo más viejo salga de la ventana.
type Limiter struct {
	Max    int
	Window time.Duration
	Now    func() time.Time

	mu    sync.Mutex
	fails map[netip.Addr][]time.Time
}

// NewLimiter crea un limitador de 5 fallos cada 5 minutos.
func NewLimiter() *Limiter {
	return &Limiter{Max: 5, Window: 5 * time.Minute, Now: time.Now}
}

func (l *Limiter) prune(ip netip.Addr, now time.Time) []time.Time {
	ts := l.fails[ip]
	i := 0
	for i < len(ts) && now.Sub(ts[i]) >= l.Window {
		i++
	}
	ts = ts[i:]
	if len(ts) == 0 {
		delete(l.fails, ip)
	} else {
		l.fails[ip] = ts
	}
	return ts
}

// Allow dice si la IP puede intentar; si no, cuánto falta.
func (l *Limiter) Allow(ip netip.Addr) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fails == nil {
		return true, 0
	}
	now := l.Now()
	ts := l.prune(ip, now)
	if len(ts) < l.Max {
		return true, 0
	}
	return false, l.Window - now.Sub(ts[0])
}

// Fail registra un intento fallido.
func (l *Limiter) Fail(ip netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fails == nil {
		l.fails = map[netip.Addr][]time.Time{}
	}
	now := l.Now()
	l.fails[ip] = append(l.prune(ip, now), now)
	if len(l.fails) > 10000 { // tope de memoria ante un ataque distribuido
		for k := range l.fails {
			l.prune(k, now)
		}
	}
}

// Reset borra los fallos de la IP (login correcto).
func (l *Limiter) Reset(ip netip.Addr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, ip)
}
