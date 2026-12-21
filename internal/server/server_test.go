package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func testHandler() http.Handler {
	return New(Config{Static: fstest.MapFS{
		"index.html": {Data: []byte("<h1>hola</h1>")},
	}})
}

func TestHealth(t *testing.T) {
	rec := httptest.NewRecorder()
	testHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/health", nil))
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "ok" {
		t.Fatalf("body %v", body)
	}
}

func TestAPINotFoundIsJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	testHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/nada", nil))
	if rec.Code != 404 || !strings.Contains(rec.Header().Get("Content-Type"), "json") {
		t.Fatalf("status %d, content-type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestServesEmbeddedFront(t *testing.T) {
	srv := httptest.NewServer(testHandler())
	defer srv.Close()
	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(b), "hola") {
		t.Fatalf("got %q", b)
	}
}

func TestProbeNonceAndNetInfo(t *testing.T) {
	h := New(Config{
		Static:     fstest.MapFS{"index.html": {Data: []byte("x")}},
		ProbeNonce: "0123456789abcdef0123456789abcdef",
		NetInfo:    func() any { return map[string]any{"port": 8080, "pending": true} },
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/.well-known/bgh-probe", nil))
	b, _ := io.ReadAll(rec.Body)
	if rec.Code != 200 || string(b) != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("probe: %d %q", rec.Code, b)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/netinfo", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"pending":true`) {
		t.Fatalf("netinfo: %d %s", rec.Code, rec.Body.String())
	}
	// Sin nonce no hay ruta de probe (cae al front estático → 404).
	rec = httptest.NewRecorder()
	testHandler().ServeHTTP(rec, httptest.NewRequest("GET", "/.well-known/bgh-probe", nil))
	if rec.Code != 404 {
		t.Fatalf("sin nonce: %d", rec.Code)
	}
}
