// Package version guarda la versión del binario. Se sobreescribe al compilar:
//
//	go build -ldflags "-X github.com/calli97/Boardgames-host/internal/version.Version=v0.1.0"
package version

// Version es la versión del host. "dev" en compilaciones locales.
var Version = "dev"

// HostAPI es la versión del protocolo host↔juego que este host entiende.
// Un juego cuyo manifest pide otro "hostApi" se rechaza al instalar.
const HostAPI = "1"
