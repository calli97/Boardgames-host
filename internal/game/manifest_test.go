package game

import (
	"encoding/json"
	"testing"
)

const sample = `{
 "id":"chinchon","name":"Chinchón","version":"1.0.0","hostApi":"1",
 "players":{"min":2,"max":6},"logic":"logic.js","client":"client/index.html",
 "colors":["rojo","azul"],
 "options":[
  {"id":"limite","label":"Puntos","type":"int","default":100,"min":50,"max":200},
  {"id":"comodines","label":"Comodines","type":"bool","default":true},
  {"id":"mazo","label":"Mazo","type":"choice","default":"50","choices":[{"value":"48","label":"48"},{"value":"50","label":"50"}]}
 ]}`

func TestManifest(t *testing.T) {
	var m Manifest
	if err := json.Unmarshal([]byte(sample), &m); err != nil {
		t.Fatal(err)
	}
	if errs := m.Validate("1"); len(errs) != 0 {
		t.Fatalf("válido: %v", errs)
	}
	if errs := m.Validate("2"); len(errs) != 1 {
		t.Fatalf("hostApi distinto: %v", errs)
	}
	bad := m
	bad.Logic, bad.ID, bad.Players = "../x.js", "Mal", PlayerRange{3, 2}
	if errs := bad.Validate("1"); len(errs) != 3 {
		t.Fatalf("errores: %v", errs)
	}
	d := m.DefaultOptions()
	if d["limite"] != 100.0 || d["comodines"] != true || d["mazo"] != "50" {
		t.Fatalf("defaults: %v", d)
	}
	got, err := m.MergeOptions(d, OptionValues{"limite": 150.0, "mazo": "48"})
	if err != nil || got["limite"] != 150.0 || got["mazo"] != "48" || d["limite"] != 100.0 {
		t.Fatalf("merge: %v %v", got, err)
	}
	for _, ch := range []OptionValues{{"limite": 10.0}, {"limite": 1.5}, {"comodines": "si"}, {"mazo": "52"}, {"nada": 1.0}} {
		if _, err := m.MergeOptions(d, ch); err == nil {
			t.Errorf("debería fallar: %v", ch)
		}
	}
}
