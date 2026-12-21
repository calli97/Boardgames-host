package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	dir := t.TempDir()
	logic, err := os.ReadFile("../../internal/gameengine/testdata/counter.js")
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		p := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("logic.js", string(logic))
	write("client/index.html", "<p>x</p>")
	write("boardgame.json", `{"id":"contador","name":"Contador","version":"1.0.0","hostApi":"1","players":{"min":1,"max":3},"logic":"logic.js","client":"client/index.html"}`)
	var out, errb bytes.Buffer
	if err := run([]string{"validate", dir}, nil, &out, &errb); err != nil || !strings.Contains(out.String(), "OK") {
		t.Fatalf("validate: %v %s %s", err, out.String(), errb.String())
	}
	write("logic.js", "var x = 1;")
	if err := run([]string{"validate", dir}, nil, &out, &errb); err == nil || !strings.Contains(err.Error(), "defineGame") {
		t.Fatalf("sin defineGame: %v", err)
	}
	write("logic.js", "globalThis.__boardgame__ = {setup: function(){ return Math.random() }, move: function(){}, view: function(){}, status: function(){}};")
	if err := run([]string{"validate", dir}, nil, &out, &errb); err == nil || !strings.Contains(err.Error(), "Math.random") {
		t.Fatalf("Math.random: %v", err)
	}
}
