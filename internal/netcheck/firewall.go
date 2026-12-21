package netcheck

import (
	"bufio"
	"io"
	"os"
	"strings"
)

// ufwConfPath es el archivo de configuración de ufw; se puede leer sin sudo.
var ufwConfPath = "/etc/ufw/ufw.conf"

// UFWActive dice si ufw está habilitado (ENABLED=yes en ufw.conf). Si el
// archivo no existe o no se puede leer, devuelve false.
func UFWActive() bool {
	f, err := os.Open(ufwConfPath)
	if err != nil {
		return false
	}
	defer f.Close()
	return parseUFWConf(f)
}

func parseUFWConf(r io.Reader) bool {
	enabled := false
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != "ENABLED" {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		enabled = strings.EqualFold(v, "yes")
	}
	return enabled
}
