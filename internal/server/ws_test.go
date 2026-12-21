package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func dialWS(t *testing.T, srvURL string, c *http.Client, origin string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	u, _ := url.Parse(srvURL)
	h := http.Header{}
	for _, ck := range c.Jar.Cookies(u) {
		h.Add("Cookie", ck.Name+"="+ck.Value)
	}
	if origin != "" {
		h.Set("Origin", origin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(srvURL, "http")+"/ws", &websocket.DialOptions{HTTPHeader: h})
}

// readUntil lee hasta un mensaje del tipo pedido (con timeout).
func readUntil(t *testing.T, c *websocket.Conn, typ string) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("esperando %q: %v", typ, err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		if m["t"] == typ {
			return m
		}
	}
}

func write(t *testing.T, c *websocket.Conn, msg string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
		t.Fatal(err)
	}
}

func TestWebSocketTwoClients(t *testing.T) {
	srv, _ := authServer(t)

	// Sin sesión: 401 antes del upgrade.
	if _, res, err := dialWS(t, srv.URL, client(t), ""); err == nil || res == nil || res.StatusCode != 401 {
		t.Fatalf("sin login: %v %v", res, err)
	}
	admin := client(t)
	login(t, admin, srv.URL, "nahuel", "clave-admin")
	// Otro Origin (otra página usando la cookie): 403.
	if _, res, err := dialWS(t, srv.URL, admin, "http://evil.example"); err == nil || res == nil || res.StatusCode != 403 {
		t.Fatalf("origin ajeno: %v %v", res, err)
	}

	wa, _, err := dialWS(t, srv.URL, admin, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer wa.CloseNow()
	if w := readUntil(t, wa, "welcome"); w["you"].(map[string]any)["role"] != "admin" {
		t.Fatalf("welcome: %v", w)
	}

	friend := client(t)
	login(t, friend, srv.URL, "amigo", "clave-amigo")
	wb, _, err := dialWS(t, srv.URL, friend, "") // sin Origin (cliente no navegador): se acepta
	if err != nil {
		t.Fatal(err)
	}
	defer wb.CloseNow()
	readUntil(t, wb, "welcome")
	room := readUntil(t, wa, "room")
	for len(room["room"].(map[string]any)["members"].([]any)) != 2 {
		room = readUntil(t, wa, "room")
	}

	write(t, wb, `{"t":"chat.send","text":"hola a todos"}`)
	if m := readUntil(t, wa, "chat"); m["from"] != "amigo" || m["text"] != "hola a todos" {
		t.Fatalf("chat: %v", m)
	}
	write(t, wb, `{"t":"admin.start"}`)
	if e := readUntil(t, wb, "error"); e["code"] != "forbidden" {
		t.Fatalf("admin desde player: %v", e)
	}
	write(t, wa, `{"t":"ping"}`)
	readUntil(t, wa, "pong")

	// Se va uno: el otro ve que quedó uno solo.
	wb.Close(websocket.StatusNormalClosure, "")
	for {
		room = readUntil(t, wa, "room")
		if len(room["room"].(map[string]any)["members"].([]any)) == 1 {
			break
		}
	}
}
