// Package web embebe el front del host en el binario (D-06: un solo puerto).
//
// dist/ es el build del front en React (scripts/build-web.sh) y se commitea,
// así `go build` no necesita Node.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// Dist devuelve los archivos estáticos del front, con dist/ como raíz.
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // solo pasa si el embed está mal armado
	}
	return sub
}
