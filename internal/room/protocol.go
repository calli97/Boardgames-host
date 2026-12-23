// Package room es la sala única del host (D-16): miembros, chat, asientos y
// el pasaje lobby → installing → configuring → playing → results. Los
// mensajes son los de boardgame-sdk/packages/protocol/src/ws.ts.
package room

import (
	"encoding/json"

	"github.com/calli97/Boardgames-host/internal/game"
)

// Phase es RoomPhase.
type Phase string

const (
	PhaseLobby       Phase = "lobby"
	PhaseInstalling  Phase = "installing"
	PhaseConfiguring Phase = "configuring"
	PhasePlaying     Phase = "playing"
	PhaseResults     Phase = "results"
)

// Member es un usuario en la sala.
type Member struct {
	UserID string `json:"userId"`
	Name   string `json:"name"`
	Role   string `json:"role"` // admin | player | guest
	Online bool   `json:"online"`
}

// GameInfo es RoomState.game.
type GameInfo struct {
	ID      string           `json:"id"`
	Name    string           `json:"name"`
	Version string           `json:"version"`
	Players game.PlayerRange `json:"players"`
	// Repo es "owner/repo" de GitHub; ClientURL, la página del juego para el iframe.
	Repo        string           `json:"repo,omitempty"`
	ClientURL   string           `json:"clientUrl,omitempty"`
	Description string           `json:"description,omitempty"`
	OptionDefs  []game.OptionDef `json:"optionDefs,omitempty"`
	Colors      []string         `json:"colors,omitempty"`
}

// Seat es Player & {userId}.
type Seat struct {
	game.Player
	UserID string `json:"userId"`
}

// State es RoomState.
type State struct {
	Phase           Phase             `json:"phase"`
	Members         []Member          `json:"members"`
	Game            *GameInfo         `json:"game,omitempty"`
	InstallProgress *float64          `json:"installProgress,omitempty"`
	Seats           *[]Seat           `json:"seats,omitempty"`
	Options         game.OptionValues `json:"options,omitempty"`
	// CanRemove: el juego en curso permite sacar a un desconectado.
	CanRemove bool `json:"canRemove,omitempty"`
	// Saved: la partida guardada que se está preparando (en configuring).
	Saved *SavedMatch `json:"saved,omitempty"`
}

// clientMsg es la unión de ClientMessage.
type clientMsg struct {
	T        string            `json:"t"`
	Text     string            `json:"text"`
	Seat     *int              `json:"seat"`
	Color    string            `json:"color"`
	Repo     string            `json:"repo"`
	Tag      string            `json:"tag"`
	Confirm  bool              `json:"confirmNewAuthor"`
	Options  game.OptionValues `json:"options"`
	ID       int64             `json:"id"`
	UserID   string            `json:"userId"`
	PlayerID string            `json:"playerId"`
	MoveID   string            `json:"moveId"`
	Move     json.RawMessage   `json:"move"`
}

// Mensajes servidor → cliente.

type welcomeMsg struct {
	T             string `json:"t"` // welcome
	You           Member `json:"you"`
	ServerVersion string `json:"serverVersion"`
}

type roomMsg struct {
	T    string `json:"t"` // room
	Room State  `json:"room"`
}

type chatMsg struct {
	T    string `json:"t"` // chat
	From string `json:"from"`
	Text string `json:"text"`
	At   string `json:"at"`
}

type matchStateMsg struct {
	T      string          `json:"t"` // match.state
	Me     *string         `json:"me"`
	View   json.RawMessage `json:"view"`
	Status game.Status     `json:"status"`
	Seq    int             `json:"seq"`
}

type moveResultMsg struct {
	T      string          `json:"t"` // match.moveResult
	MoveID string          `json:"moveId"`
	OK     bool            `json:"ok"`
	Error  *game.MoveError `json:"error,omitempty"`
}

type errorMsg struct {
	T       string `json:"t"` // error
	Code    string `json:"code"`
	Message string `json:"message"`
	Author  string `json:"author,omitempty"` // solo en new_author
}

type pongMsg struct {
	T string `json:"t"` // pong
}
