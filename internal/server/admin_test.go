package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func doJSON(t *testing.T, c *http.Client, method, url, body string) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, url, rd)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(res.Body).Decode(&m)
	return res.StatusCode, m
}

func TestInviteJoinFlow(t *testing.T) {
	srv, _ := authServer(t)
	admin := client(t)
	login(t, admin, srv.URL, "nahuel", "clave-admin")

	code, m := doJSON(t, admin, "POST", srv.URL+"/api/admin/invites", `{"ttlHours":2,"maxUses":1}`)
	if code != 201 {
		t.Fatalf("crear invitación: %d %v", code, m)
	}
	path := m["path"].(string)
	if !strings.HasPrefix(path, "/join/") || !strings.HasPrefix(m["url"].(string), srv.URL+"/join/") {
		t.Fatalf("link: %v", m)
	}
	token := strings.TrimPrefix(path, "/join/")

	// El amigo entra con un apodo y queda logueado como invitado.
	friend := client(t)
	code, m = doJSON(t, friend, "POST", srv.URL+"/api/join/"+token, `{"nickname":"Pepe"}`)
	if code != 201 {
		t.Fatalf("join: %d %v", code, m)
	}
	first := m
	code, m = doJSON(t, friend, "GET", srv.URL+"/api/me", "")
	if code != 200 || m["user"].(map[string]any)["role"] != "guest" || m["user"].(map[string]any)["displayName"] != "Pepe" {
		t.Fatalf("me invitado: %d %v", code, m)
	}
	// Vuelve desde otro navegador, sin cookie y con la invitación agotada.
	rc, _ := first["returnCode"].(string)
	other := client(t)
	if code, _ := doJSON(t, other, "POST", srv.URL+"/api/return", `{"code":"AAAA-BBBB-CCCC-DDDD"}`); code != 410 {
		t.Fatalf("código falso: %d", code)
	}
	code, m = doJSON(t, other, "POST", srv.URL+"/api/return", `{"code":" `+strings.ToLower(strings.ReplaceAll(rc, "-", ""))+` "}`)
	if code != 200 || m["user"].(map[string]any)["id"] != first["user"].(map[string]any)["id"] {
		t.Fatalf("volver: %d %v", code, m)
	}
	if code, m = doJSON(t, other, "GET", srv.URL+"/api/me", ""); code != 200 || m["user"].(map[string]any)["displayName"] != "Pepe" {
		t.Fatalf("me al volver: %d %v", code, m)
	}
	// El invitado pide otro código, y el admin le puede generar uno.
	if code, m = doJSON(t, other, "POST", srv.URL+"/api/me/return-code", ""); code != 201 || m["code"] == rc {
		t.Fatalf("código propio: %d %v", code, m)
	}
	guest := srv.URL + "/api/admin/users/" + itoa(int(first["user"].(map[string]any)["id"].(float64)))
	if code, _ := doJSON(t, other, "POST", guest+"/return-code", ""); code != 403 {
		t.Fatalf("código ajeno siendo invitado: %d", code)
	}
	code, m = doJSON(t, admin, "POST", guest+"/return-code", "")
	if code != 201 || !strings.HasPrefix(m["path"].(string), "/volver/") {
		t.Fatalf("código por el admin: %d %v", code, m)
	}
	if code, _ := doJSON(t, admin, "POST", srv.URL+"/api/me/return-code", ""); code != 400 {
		t.Fatalf("un admin no usa código: %d", code)
	}
	// Bloqueado no vuelve.
	doJSON(t, admin, "PATCH", guest, `{"disabled":true}`)
	if code, _ := doJSON(t, client(t), "POST", srv.URL+"/api/return", `{"code":"`+rc+`"}`); code != 410 {
		t.Fatalf("bloqueado: %d", code)
	}
	doJSON(t, admin, "PATCH", guest, `{"disabled":false}`)
	if code, _ := doJSON(t, friend, "POST", srv.URL+"/api/return", `{"code":"`+rc+`"}`); code != 200 {
		t.Fatalf("desbloqueado: %d", code)
	}
	// Un invitado no es admin.
	if code, _ := doJSON(t, friend, "GET", srv.URL+"/api/admin/users", ""); code != 403 {
		t.Fatalf("invitado en admin: %d", code)
	}
	// Agotada.
	if code, _ := doJSON(t, client(t), "POST", srv.URL+"/api/join/"+token, `{"nickname":"Otro"}`); code != 410 {
		t.Fatalf("agotada: %d", code)
	}
	// Lista y revocación.
	code, m = doJSON(t, admin, "GET", srv.URL+"/api/admin/invites", "")
	invs := m["invites"].([]any)
	if code != 200 || len(invs) != 1 || invs[0].(map[string]any)["uses"].(float64) != 1 || invs[0].(map[string]any)["usable"] != false {
		t.Fatalf("lista: %d %v", code, m)
	}
	id := invs[0].(map[string]any)["id"].(string)
	if code, _ := doJSON(t, admin, "DELETE", srv.URL+"/api/admin/invites/"+id, ""); code != 204 {
		t.Fatalf("revocar: %d", code)
	}
	if code, _ := doJSON(t, admin, "DELETE", srv.URL+"/api/admin/invites/"+id, ""); code != 404 {
		t.Fatalf("revocar otra vez: %d", code)
	}
}

func TestAdminUsersAPI(t *testing.T) {
	srv, _ := authServer(t)
	admin := client(t)
	login(t, admin, srv.URL, "nahuel", "clave-admin")

	code, m := doJSON(t, admin, "POST", srv.URL+"/api/admin/users", `{"username":"carla","password":"clave-carla","role":"player"}`)
	if code != 201 {
		t.Fatalf("crear: %d %v", code, m)
	}
	id := int(m["user"].(map[string]any)["id"].(float64))
	if _, ok := m["user"].(map[string]any)["passwordHash"]; ok {
		t.Fatal("no se expone el hash")
	}
	if code, _ := doJSON(t, admin, "POST", srv.URL+"/api/admin/users", `{"username":"Carla","password":"clave-carla"}`); code != 409 {
		t.Fatalf("repetido: %d", code)
	}
	code, m = doJSON(t, admin, "GET", srv.URL+"/api/admin/users", "")
	if code != 200 || len(m["users"].([]any)) != 3 {
		t.Fatalf("lista: %d %v", code, m)
	}
	carla := client(t)
	if res := login(t, carla, srv.URL, "carla", "clave-carla"); res.StatusCode != 200 {
		t.Fatal("login carla")
	}
	u := srv.URL + "/api/admin/users/" + itoa(id)
	if code, _ := doJSON(t, admin, "PATCH", u, `{"disabled":true}`); code != 200 {
		t.Fatalf("desactivar: %d", code)
	}
	if code, _ := doJSON(t, carla, "GET", srv.URL+"/api/me", ""); code != 401 {
		t.Fatalf("desactivada sigue logueada: %d", code)
	}
	if code, _ := doJSON(t, admin, "PATCH", u, `{"disabled":false,"password":"otra-clave"}`); code != 200 {
		t.Fatalf("reactivar y cambiar clave: %d", code)
	}
	if res := login(t, carla, srv.URL, "carla", "otra-clave"); res.StatusCode != 200 {
		t.Fatal("login con la clave nueva")
	}
	// Sobre uno mismo.
	_, me := doJSON(t, admin, "GET", srv.URL+"/api/me", "")
	myID := int(me["user"].(map[string]any)["id"].(float64))
	if code, _ := doJSON(t, admin, "PATCH", srv.URL+"/api/admin/users/"+itoa(myID), `{"disabled":true}`); code != 409 {
		t.Fatalf("desactivarse: %d", code)
	}
	if code, _ := doJSON(t, admin, "DELETE", srv.URL+"/api/admin/users/"+itoa(myID), ""); code != 409 {
		t.Fatalf("borrarse: %d", code)
	}
	if code, _ := doJSON(t, admin, "DELETE", u, ""); code != 204 {
		t.Fatalf("borrar: %d", code)
	}
	if code, _ := doJSON(t, admin, "DELETE", srv.URL+"/api/admin/users/abc", ""); code != 404 {
		t.Fatalf("id inválido: %d", code)
	}
	if code, _ := doJSON(t, client(t), "GET", srv.URL+"/api/admin/users", ""); code != 401 {
		t.Fatalf("sin login: %d", code)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
