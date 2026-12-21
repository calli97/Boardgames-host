package server

import (
	"context"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/calli97/Boardgames-host/internal/auth"
	"github.com/calli97/Boardgames-host/internal/db"
	"github.com/calli97/Boardgames-host/internal/room"
)

func init() {
	auth.DefaultParams = auth.Params{Memory: 8 * 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
}

func authServer(t *testing.T) (*httptest.Server, *auth.Service) {
	t.Helper()
	g, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(g) })
	st := auth.NewStore(g)
	ctx := context.Background()
	if _, err := st.CreateUser(ctx, "nahuel", "clave-admin", db.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUser(ctx, "amigo", "clave-amigo", db.RolePlayer); err != nil {
		t.Fatal(err)
	}
	svc := auth.NewService(st, nil)
	srv := httptest.NewServer(New(Config{
		Static:  fstest.MapFS{"index.html": {Data: []byte("x")}},
		Auth:    svc,
		Room:    room.New(room.Config{ServerVersion: "test"}),
		NetInfo: func() any { return map[string]int{"port": 8080} },
	}))
	t.Cleanup(srv.Close)
	return srv, svc
}

func client(t *testing.T) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func login(t *testing.T, c *http.Client, base, user, pass string) *http.Response {
	t.Helper()
	res, err := c.Post(base+"/api/auth/login", "application/json",
		strings.NewReader(`{"username":"`+user+`","password":"`+pass+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res
}

func get(t *testing.T, c *http.Client, url string) int {
	t.Helper()
	res, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestLoginMeLogout(t *testing.T) {
	srv, _ := authServer(t)
	c := client(t)
	if code := get(t, c, srv.URL+"/api/me"); code != 401 {
		t.Fatalf("/api/me sin login: %d", code)
	}
	res := login(t, c, srv.URL, "Nahuel", "clave-admin")
	if res.StatusCode != 200 {
		t.Fatalf("login: %d", res.StatusCode)
	}
	var ck *http.Cookie
	for _, k := range res.Cookies() {
		if k.Name == auth.CookieName {
			ck = k
		}
	}
	if ck == nil || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode || ck.Secure || ck.MaxAge < 29*24*3600 {
		t.Fatalf("cookie: %+v", ck)
	}
	if code := get(t, c, srv.URL+"/api/me"); code != 200 {
		t.Fatalf("/api/me con login: %d", code)
	}
	if code := get(t, c, srv.URL+"/api/netinfo"); code != 200 {
		t.Fatalf("netinfo admin: %d", code)
	}
	res, err := c.Post(srv.URL+"/api/auth/logout", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 204 {
		t.Fatalf("logout: %d", res.StatusCode)
	}
	if code := get(t, c, srv.URL+"/api/me"); code != 401 {
		t.Fatalf("/api/me después de logout: %d", code)
	}
	// La cookie vieja ya no sirve aunque alguien la haya copiado.
	req, _ := http.NewRequest("GET", srv.URL+"/api/me", nil)
	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: ck.Value})
	r2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if r2.StatusCode != 401 {
		t.Fatalf("token cerrado: %d", r2.StatusCode)
	}
}

func TestRequireRoleAndUniformError(t *testing.T) {
	srv, _ := authServer(t)
	c := client(t)
	if code := get(t, c, srv.URL+"/api/netinfo"); code != 401 {
		t.Fatalf("netinfo sin login: %d", code)
	}
	if res := login(t, c, srv.URL, "amigo", "clave-amigo"); res.StatusCode != 200 {
		t.Fatalf("login player: %d", res.StatusCode)
	}
	if code := get(t, c, srv.URL+"/api/netinfo"); code != 403 {
		t.Fatalf("netinfo player: %d", code)
	}
	body := func(user, pass string) string {
		res, err := http.Post(srv.URL+"/api/auth/login", "application/json", strings.NewReader(`{"username":"`+user+`","password":"`+pass+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b := new(strings.Builder)
		_, _ = io.Copy(b, res.Body)
		return res.Status + " " + b.String()
	}
	a, b := body("nahuel", "mala"), body("nadie", "mala")
	if a != b || !strings.Contains(a, "401") || !strings.Contains(a, "usuario o contraseña incorrectos") {
		t.Fatalf("el error tiene que ser igual:\n%s\n%s", a, b)
	}
}

func TestLoginRateLimit(t *testing.T) {
	srv, svc := authServer(t)
	svc.Limiter.Max = 3
	c := client(t)
	for i := range 3 {
		if res := login(t, c, srv.URL, "nahuel", "mala"); res.StatusCode != 401 {
			t.Fatalf("intento %d: %d", i, res.StatusCode)
		}
	}
	res := login(t, c, srv.URL, "nahuel", "clave-admin")
	if res.StatusCode != 429 || res.Header.Get("Retry-After") == "" {
		t.Fatalf("esperaba 429 con Retry-After, got %d %q", res.StatusCode, res.Header.Get("Retry-After"))
	}
	// X-Forwarded-For no sirve para saltarse el límite.
	req, _ := http.NewRequest("POST", srv.URL+"/api/auth/login", strings.NewReader(`{"username":"nahuel","password":"clave-admin"}`))
	req.Header.Set("X-Forwarded-For", "198.51.100.9")
	r2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if r2.StatusCode != 429 {
		t.Fatalf("con X-Forwarded-For falso: %d", r2.StatusCode)
	}
}
