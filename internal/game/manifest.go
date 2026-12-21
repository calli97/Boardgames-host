// Package game tiene los tipos de un juego instalado: el manifest
// (boardgame.json, igual que manifest.ts del SDK) y su validación.
package game

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Manifest es boardgame.json (ver boardgame-sdk/packages/protocol/src/manifest.ts).
type Manifest struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Version     string      `json:"version"`
	HostAPI     string      `json:"hostApi"`
	Players     PlayerRange `json:"players"`
	Logic       string      `json:"logic"`
	Client      string      `json:"client"`
	Assets      string      `json:"assets,omitempty"`
	Description string      `json:"description,omitempty"`
	Authors     []string    `json:"authors,omitempty"`
	Options     []OptionDef `json:"options,omitempty"`
	Colors      []string    `json:"colors,omitempty"`
}

// PlayerRange es {min, max}.
type PlayerRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// OptionDef es una opción que el admin elige antes de empezar.
type OptionDef struct {
	ID      string          `json:"id"`
	Label   string          `json:"label"`
	Type    string          `json:"type"` // bool | int | choice
	Default json.RawMessage `json:"default"`
	Min     *float64        `json:"min,omitempty"`
	Max     *float64        `json:"max,omitempty"`
	Choices []Choice        `json:"choices,omitempty"`
}

// Choice es un valor posible de una opción "choice".
type Choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// OptionValues son los valores elegidos (bool, número o string) por id.
type OptionValues map[string]any

var (
	idRE     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	semverRE = regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
	optIDRE  = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
)

// SafePath dice si p es una ruta relativa segura dentro del paquete.
func SafePath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." || seg == "" {
			return false
		}
	}
	return true
}

// Validate devuelve los problemas del manifest (vacío si está bien), con
// las mismas reglas que validateManifest del SDK.
func (m *Manifest) Validate(hostAPI string) []string {
	var errs []string
	if !idRE.MatchString(m.ID) {
		errs = append(errs, "id: minúsculas, números y guiones, hasta 64")
	}
	if strings.TrimSpace(m.Name) == "" {
		errs = append(errs, "name: obligatorio")
	}
	if !semverRE.MatchString(m.Version) {
		errs = append(errs, "version: debe ser semver (1.2.0)")
	}
	if m.HostAPI != hostAPI {
		errs = append(errs, fmt.Sprintf("hostApi: este host entiende %q, el juego pide %q", hostAPI, m.HostAPI))
	}
	if m.Players.Min < 1 || m.Players.Max < m.Players.Min || m.Players.Max > 32 {
		errs = append(errs, "players: {min, max} enteros con 1 ≤ min ≤ max ≤ 32")
	}
	if !SafePath(m.Logic) {
		errs = append(errs, "logic: ruta relativa dentro del paquete")
	}
	if !SafePath(m.Client) {
		errs = append(errs, "client: ruta relativa dentro del paquete")
	}
	if m.Assets != "" && !SafePath(m.Assets) {
		errs = append(errs, "assets: ruta relativa dentro del paquete")
	}
	seen := map[string]bool{}
	for i, o := range m.Options {
		if e := o.validate(); e != "" {
			errs = append(errs, fmt.Sprintf("options[%d]: %s", i, e))
		}
		if seen[o.ID] {
			errs = append(errs, fmt.Sprintf("options[%d]: id repetido %q", i, o.ID))
		}
		seen[o.ID] = true
	}
	return errs
}

func (o OptionDef) defaultValue() (any, error) {
	var v any
	err := json.Unmarshal(o.Default, &v)
	return v, err
}

func (o OptionDef) validate() string {
	if !optIDRE.MatchString(o.ID) {
		return "id inválido"
	}
	if o.Label == "" {
		return "falta label"
	}
	d, err := o.defaultValue()
	if err != nil {
		return "default inválido"
	}
	if e := o.check(d); e != "" {
		return "default: " + e
	}
	if o.Type == "choice" && len(o.Choices) == 0 {
		return "choices vacío"
	}
	return ""
}

// check valida un valor contra la opción; "" si está bien.
func (o OptionDef) check(v any) string {
	switch o.Type {
	case "bool":
		if _, ok := v.(bool); !ok {
			return "debe ser booleano"
		}
	case "int":
		f, ok := v.(float64)
		if !ok || f != float64(int64(f)) {
			return "debe ser entero"
		}
		if o.Min != nil && f < *o.Min {
			return fmt.Sprintf("menor que el mínimo %v", *o.Min)
		}
		if o.Max != nil && f > *o.Max {
			return fmt.Sprintf("mayor que el máximo %v", *o.Max)
		}
	case "choice":
		s, ok := v.(string)
		if !ok {
			return "debe ser texto"
		}
		for _, c := range o.Choices {
			if c.Value == s {
				return ""
			}
		}
		return "no está entre las opciones"
	default:
		return fmt.Sprintf("type desconocido %q", o.Type)
	}
	return ""
}

// DefaultOptions completa las opciones con sus valores por defecto.
func (m *Manifest) DefaultOptions() OptionValues {
	out := OptionValues{}
	for _, o := range m.Options {
		if v, err := o.defaultValue(); err == nil {
			out[o.ID] = v
		}
	}
	return out
}

// MergeOptions valida los cambios del admin y los aplica sobre cur. Las
// opciones que no existen en el manifest son un error.
func (m *Manifest) MergeOptions(cur, changes OptionValues) (OptionValues, error) {
	out := OptionValues{}
	for k, v := range cur {
		out[k] = v
	}
	for k, v := range changes {
		var def *OptionDef
		for i := range m.Options {
			if m.Options[i].ID == k {
				def = &m.Options[i]
			}
		}
		if def == nil {
			return nil, fmt.Errorf("opción desconocida %q", k)
		}
		if e := def.check(v); e != "" {
			return nil, fmt.Errorf("%s: %s", def.Label, e)
		}
		out[k] = v
	}
	return out, nil
}
