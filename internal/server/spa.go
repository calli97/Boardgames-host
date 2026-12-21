package server

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// spaCSP es la CSP del front del host. Los juegos van en un iframe de
// /games (mismo origen, pero sandbox) y el WebSocket a /ws del mismo host.
const spaCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; connect-src 'self'; frame-src 'self'; object-src 'none'; " +
	"base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// spaHandler sirve el build del front. Una ruta que no es un archivo
// (p. ej. /join/TOKEN o /admin) devuelve index.html para que el ruteo lo haga
// React. /api, /games, /ws y /.well-known nunca caen en el fallback.
func spaHandler(static fs.FS) http.Handler {
	files := http.FileServerFS(static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := path.Clean("/" + r.URL.Path)
		for _, pre := range []string{"/api", "/games", "/ws", "/.well-known"} {
			if p == pre || strings.HasPrefix(p, pre+"/") {
				http.NotFound(w, r)
				return
			}
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		name := strings.TrimPrefix(p, "/")
		if name != "" {
			if st, err := fs.Stat(static, name); err == nil && !st.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					// Vite les pone un hash en el nombre: no cambian nunca.
					h.Set("Cache-Control", "public, max-age=31536000, immutable")
				} else {
					h.Set("Cache-Control", "no-cache")
				}
				files.ServeHTTP(w, r)
				return
			}
			if path.Ext(name) != "" {
				http.NotFound(w, r) // un archivo que no existe no es una ruta del front
				return
			}
		}
		b, err := fs.ReadFile(static, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		h.Set("Content-Security-Policy", spaCSP)
		_, _ = w.Write(b)
	})
}
