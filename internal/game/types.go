package game

import "encoding/json"

// Tipos de common.ts del SDK.

// Player es un jugador sentado en la partida.
type Player struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Seat  int    `json:"seat"`
	Color string `json:"color,omitempty"`
	Team  *int   `json:"team,omitempty"`
	// Left: el admin lo sacó de la partida.
	Left bool `json:"left,omitempty"`
}

// Status es GameStatus: {phase:"playing", activePlayers} o {phase:"over", ranking}.
type Status struct {
	Phase         string             `json:"phase"`
	ActivePlayers []string           `json:"activePlayers,omitempty"`
	AdminMoves    bool               `json:"adminMoves,omitempty"`
	Ranking       [][]string         `json:"ranking,omitempty"`
	Scores        map[string]float64 `json:"scores,omitempty"`
	Label         string             `json:"label,omitempty"`
}

// MarshalJSON respeta la forma de cada fase: "playing" siempre lleva
// activePlayers (aunque esté vacío) y "over" siempre lleva ranking.
func (s Status) MarshalJSON() ([]byte, error) {
	type playing struct {
		Phase         string   `json:"phase"`
		ActivePlayers []string `json:"activePlayers"`
		AdminMoves    bool     `json:"adminMoves,omitempty"`
		Label         string   `json:"label,omitempty"`
	}
	type over struct {
		Phase   string             `json:"phase"`
		Ranking [][]string         `json:"ranking"`
		Scores  map[string]float64 `json:"scores,omitempty"`
		Label   string             `json:"label,omitempty"`
	}
	if s.Phase == "over" {
		r := s.Ranking
		if r == nil {
			r = [][]string{}
		}
		return json.Marshal(over{s.Phase, r, s.Scores, s.Label})
	}
	a := s.ActivePlayers
	if a == nil {
		a = []string{}
	}
	return json.Marshal(playing{s.Phase, a, s.AdminMoves, s.Label})
}

// IsActive dice si el jugador puede mover ahora.
func (s Status) IsActive(id string) bool {
	if s.Phase != "playing" {
		return false
	}
	for _, p := range s.ActivePlayers {
		if p == id {
			return true
		}
	}
	return false
}

// MoveError es el error de una jugada rechazada.
type MoveError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Package es un juego instalado y listo para jugar.
type Package struct {
	Owner, Repo string // de GitHub, en minúsculas ("" en tests)
	Tag         string
	Manifest    Manifest
	Logic       []byte // logic.js
	Dir         string // carpeta con el contenido del paquete (front del juego)
}

// Key identifica el juego entre partidas guardadas: "owner/repo" si viene
// de GitHub, si no el id del manifest.
func (p *Package) Key() string {
	if p.Owner != "" {
		return p.Owner + "/" + p.Repo
	}
	return p.Manifest.ID
}

// ClientPath es la ruta HTTP base donde el host sirve el front del juego.
func (p *Package) ClientPath() string {
	return "/games/" + p.Owner + "/" + p.Repo + "/" + p.Manifest.Version + "/"
}
