package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPAFallback(t *testing.T) {
	h := New(Config{Static: fstest.MapFS{
		"index.html":         {Data: []byte("<div id=root></div>")},
		"assets/app-123.js":  {Data: []byte("console.log(1)")},
		"assets/app-123.css": {Data: []byte("body{}")},
	}})
	get := func(p string) *http.Response {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		return rec.Result()
	}
	for _, p := range []string{"/", "/join/abcdefghijklmnop", "/admin", "/partida", "/algo/que/no/existe"} {
		res := get(p)
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != 200 || !strings.Contains(string(b), "root") {
			t.Errorf("%s: %d %q", p, res.StatusCode, b)
		}
		if csp := res.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "script-src 'self'") {
			t.Errorf("%s: CSP %q", p, csp)
		}
	}
	res := get("/assets/app-123.js")
	if b, _ := io.ReadAll(res.Body); res.StatusCode != 200 || string(b) != "console.log(1)" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("asset: %d %q %v", res.StatusCode, b, res.Header)
	}
	// Sin fallback: archivos que no existen, la API, /games y /ws.
	for _, p := range []string{"/assets/nada.js", "/favicon.ico", "/api/nada", "/games/a/b/1.0.0/x", "/ws", "/ws/x"} {
		res := get(p)
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != 404 || strings.Contains(string(b), "root") {
			t.Errorf("%s: %d %q", p, res.StatusCode, b)
		}
	}
}
