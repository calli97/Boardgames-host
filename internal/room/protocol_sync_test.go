package room

import (
	"os"
	"regexp"
	"testing"
)

// Los códigos de error que manda la sala tienen que estar en ERROR_CODES del
// protocolo (copia del SDK en web/src/protocol/ws.ts).
func TestErrorCodesInProtocol(t *testing.T) {
	ts, err := os.ReadFile("../../web/src/protocol/ws.ts")
	if err != nil {
		t.Skip("sin web/src/protocol:", err)
	}
	m := regexp.MustCompile(`(?s)ERROR_CODES = \[(.*?)\]`).FindSubmatch(ts)
	if m == nil {
		t.Fatal("no encuentro ERROR_CODES en ws.ts")
	}
	known := map[string]bool{}
	for _, c := range regexp.MustCompile(`"([a-z_]+)"`).FindAllSubmatch(m[1], -1) {
		known[string(c[1])] = true
	}
	var src []byte
	for _, f := range []string{"room.go", "saved.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src = append(src, b...)
	}
	for _, c := range regexp.MustCompile(`(?:sendErr\(c, |Code: )"([a-z_]+)"`).FindAllSubmatch(src, -1) {
		if !known[string(c[1])] {
			t.Errorf("el código %q no está en ERROR_CODES del protocolo", c[1])
		}
	}
}
