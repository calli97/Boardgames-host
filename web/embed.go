// Package web embebe el front del host en el binario (D-06: un solo puerto).
//
// Por ahora dist/ tiene un index.html de muestra. Cuando exista el front en
// React, su build (Vite) va a escribir acá y quedará embebido igual.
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
