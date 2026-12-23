package room

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/calli97/Boardgames-host/internal/game"
)

// User es quién está detrás de una conexión.
type User struct {
	ID   string // id de la base, como texto
	Name string // nombre visible
	Role string // admin | player | guest
}

// Installer consigue un juego (de GitHub, más adelante) y avisa el progreso.
type Installer interface {
	Install(ctx context.Context, repo, tag string, progress func(float64)) (*game.Package, error)
}

// AuthorChecker es opcional: si el Installer lo implementa, la sala pide
// confirmación antes de instalar el primer juego de un autor (D-18).
type AuthorChecker interface {
	CheckAuthor(ctx context.Context, repo string) (owner string, isNew bool, err error)
}

// Engine crea partidas a partir de un juego instalado.
type Engine interface {
	// userIDs: playerID → userID, para guardar con la partida y poder retomarla.
	NewMatch(ctx context.Context, pkg *game.Package, players []game.Player, options game.OptionValues, userIDs map[string]string) (Match, error)

	// Partidas guardadas (ver saved.go).
	ListSaved(ctx context.Context, gameKey string) ([]SavedMatch, error)
	LoadSaved(ctx context.Context, id int64) (*LoadedMatch, error)
	// Resume sigue la partida id; players son sus mismos lugares, quizás con otra gente.
	Resume(ctx context.Context, id int64, players []game.Player, userIDs map[string]string) (Match, error)
	// Park la deja guardada fuera de la sala: no se prepara sola al arrancar.
	Park(ctx context.Context, id int64) error
	DeleteSaved(ctx context.Context, id int64) error
}

// Match es una partida en curso. Los métodos no se llaman en paralelo (la
// sala los llama con su lock tomado).
type Match interface {
	// Move aplica la jugada. Un rechazo de la lógica vuelve en *MoveError;
	// error es una falla del motor (timeout, excepción). admin: quien mueve es
	// el admin; player es "" si además no juega.
	Move(ctx context.Context, player string, admin bool, move json.RawMessage) (*game.MoveError, error)
	// CanRemove dice si el juego permite sacar a un jugador, y Remove lo saca.
	CanRemove() bool
	Remove(ctx context.Context, player string) (*game.MoveError, error)
	// View es lo que ve viewer ("" = espectador).
	View(ctx context.Context, viewer string, admin bool) (json.RawMessage, error)
	Status() game.Status
	Seq() int
	// ID identifica la partida guardada.
	ID() int64
	// Park la deja guardada para seguirla otro día.
	Park(ctx context.Context) error
	// Abort termina la partida sin resultado.
	Abort(ctx context.Context) error
}

// Límites del chat.
const (
	MaxChatLen    = 500
	ChatBurst     = 5
	ChatRefill    = time.Second
	ChatHistory   = 50
	clientBufSize = 128
)

// Client es una conexión (una pestaña). Un usuario puede tener varias.
type Client struct {
	User User

	send      chan []byte
	done      chan struct{}
	closeOnce sync.Once
}

// NewClient crea un cliente con su cola de envío.
func NewClient(u User) *Client {
	return &Client{User: u, send: make(chan []byte, clientBufSize), done: make(chan struct{})}
}

// Outbox es la cola de mensajes a mandar.
func (c *Client) Outbox() <-chan []byte { return c.send }

// Done se cierra cuando la sala echa al cliente (cola llena) o se cierra.
func (c *Client) Done() <-chan struct{} { return c.done }

// Close marca el cliente como terminado.
func (c *Client) Close() { c.closeOnce.Do(func() { close(c.done) }) }

type memberState struct {
	Member
	conns int
	chat  struct {
		tokens float64
		last   time.Time
	}
}

// Config configura la sala.
type Config struct {
	Installer     Installer
	Engine        Engine
	ServerVersion string
	Logger        *slog.Logger
	Now           func() time.Time
}

// Room es la sala. Todo su estado lo protege mu.
type Room struct {
	cfg Config

	mu       sync.Mutex
	phase    Phase
	clients  map[*Client]struct{}
	members  map[string]*memberState // por userID
	order    []string                // orden de llegada de los miembros
	history  []chatMsg
	pkg      *game.Package
	progress float64
	seats    map[int]Seat // por número de asiento
	options  game.OptionValues
	match    Match
	players  map[string]string // userID → playerID durante la partida

	saved *LoadedMatch // partida guardada que se está preparando
	fixed map[int]bool // lugares de saved que ya tocó el admin

	installGen    int
	installCancel context.CancelFunc
}

// New crea la sala en fase lobby.
func New(cfg Config) *Room {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Room{cfg: cfg, phase: PhaseLobby, clients: map[*Client]struct{}{}, members: map[string]*memberState{}}
}

// ── envío ─────────────────────────────────────────────────────

func (r *Room) sendRaw(c *Client, b []byte) {
	select {
	case <-c.done:
	case c.send <- b:
	default:
		// Cola llena: el cliente no da abasto. Se lo echa para no frenar la sala.
		r.cfg.Logger.Warn("cliente lento, se cierra la conexión", "user", c.User.ID)
		c.Close()
	}
}

func (r *Room) send(c *Client, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		r.cfg.Logger.Error("marshal", "err", err)
		return
	}
	r.sendRaw(c, b)
}

func (r *Room) broadcast(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		r.cfg.Logger.Error("marshal", "err", err)
		return
	}
	for c := range r.clients {
		r.sendRaw(c, b)
	}
}

func (r *Room) sendErr(c *Client, code, msg string) {
	r.send(c, errorMsg{T: "error", Code: code, Message: msg})
}

// state arma el RoomState actual.
func (r *Room) state() State {
	st := State{Phase: r.phase, Members: []Member{}}
	for _, id := range r.order {
		st.Members = append(st.Members, r.members[id].Member)
	}
	if r.pkg != nil && r.phase != PhaseLobby {
		m := r.pkg.Manifest
		st.Game = &GameInfo{ID: m.ID, Name: m.Name, Version: m.Version, Players: m.Players,
			Description: m.Description, OptionDefs: m.Options, Colors: m.Colors}
		if r.pkg.Owner != "" {
			st.Game.Repo = r.pkg.Owner + "/" + r.pkg.Repo
			st.Game.ClientURL = r.pkg.ClientPath() + m.Client
		}
	}
	if r.phase == PhaseInstalling {
		p := r.progress
		st.InstallProgress = &p
	}
	if r.phase == PhaseConfiguring || r.phase == PhasePlaying || r.phase == PhaseResults {
		seats := r.sortedSeats()
		st.Seats = &seats
		st.Options = r.options
	}
	st.CanRemove = r.phase == PhasePlaying && r.match != nil && r.match.CanRemove()
	if r.saved != nil {
		st.Saved = &r.saved.SavedMatch
	}
	return st
}

func (r *Room) sortedSeats() []Seat {
	out := make([]Seat, 0, len(r.seats))
	for _, s := range r.seats {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seat < out[j].Seat })
	return out
}

func (r *Room) broadcastRoom() { r.broadcast(roomMsg{T: "room", Room: r.state()}) }

// State devuelve una copia del estado (para tests y la API).
func (r *Room) State() State {
	r.mu.Lock()
	defer r.mu.Unlock()
	b, _ := json.Marshal(r.state())
	var st State
	_ = json.Unmarshal(b, &st)
	return st
}

// ── conexión ──────────────────────────────────────────────────

// Join registra una conexión y le manda el estado.
func (r *Room) Join(c *Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clients[c] = struct{}{}
	m, ok := r.members[c.User.ID]
	if !ok {
		m = &memberState{Member: Member{UserID: c.User.ID}}
		m.chat.tokens = ChatBurst
		r.members[c.User.ID] = m
		r.order = append(r.order, c.User.ID)
	}
	m.Name, m.Role, m.Online = c.User.Name, c.User.Role, true
	m.conns++
	r.send(c, welcomeMsg{T: "welcome", You: m.Member, ServerVersion: r.cfg.ServerVersion})
	for _, h := range r.history {
		r.send(c, h)
	}
	r.autoSeat(c.User.ID)
	r.broadcastRoom()
	if r.match != nil {
		r.sendMatchState(context.Background(), c)
	}
}

// Leave da de baja una conexión. Un usuario sin conexiones queda offline;
// si además no tiene asiento, sale de la lista.
func (r *Room) Leave(c *Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.clients[c]; !ok {
		return
	}
	delete(r.clients, c)
	c.Close()
	m := r.members[c.User.ID]
	m.conns--
	if m.conns > 0 {
		return
	}
	m.Online = false
	if r.seatOf(c.User.ID) < 0 {
		delete(r.members, c.User.ID)
		for i, id := range r.order {
			if id == c.User.ID {
				r.order = append(r.order[:i], r.order[i+1:]...)
				break
			}
		}
	}
	r.broadcastRoom()
}

func (r *Room) seatOf(userID string) int {
	for n, s := range r.seats {
		if s.UserID == userID {
			return n
		}
	}
	return -1
}

// Handle procesa un mensaje del cliente.
func (r *Room) Handle(ctx context.Context, c *Client, data []byte) {
	var m clientMsg
	if err := json.Unmarshal(data, &m); err != nil {
		r.mu.Lock()
		r.sendErr(c, "bad_message", "mensaje inválido")
		r.mu.Unlock()
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.clients[c]; !ok {
		return
	}
	admin := c.User.Role == "admin"
	if strings.HasPrefix(m.T, "admin.") && !admin {
		r.sendErr(c, "forbidden", "solo el admin puede hacer eso")
		return
	}
	switch m.T {
	case "ping":
		r.send(c, pongMsg{T: "pong"})
	case "chat.send":
		r.chat(c, m.Text)
	case "seat.take":
		r.takeSeat(c, m.Seat, m.Color)
	case "seat.leave":
		r.leaveSeat(c)
	case "admin.chooseGame":
		r.chooseGame(ctx, c, m.Repo, m.Tag, m.Confirm)
	case "admin.setOptions":
		r.setOptions(c, m.Options)
	case "admin.start":
		r.start(ctx, c)
	case "admin.loadMatch":
		r.loadMatch(ctx, c, m.ID)
	case "admin.assignSeat":
		r.assignSeat(c, m.Seat, m.UserID)
	case "admin.saveAndLeave":
		r.saveAndLeave(ctx, c)
	case "admin.abort":
		r.abort(ctx, c)
	case "admin.removePlayer":
		r.removePlayer(ctx, c, m.PlayerID)
	case "match.move":
		r.move(ctx, c, m.MoveID, m.Move)
	default:
		r.sendErr(c, "unknown_message", fmt.Sprintf("tipo de mensaje desconocido %q", m.T))
	}
}

// ── chat ──────────────────────────────────────────────────────

func (r *Room) chat(c *Client, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if utf8.RuneCountInString(text) > MaxChatLen {
		r.sendErr(c, "chat_too_long", fmt.Sprintf("el mensaje no puede pasar de %d caracteres", MaxChatLen))
		return
	}
	m := r.members[c.User.ID]
	now := r.cfg.Now()
	if !m.chat.last.IsZero() {
		m.chat.tokens = min(float64(ChatBurst), m.chat.tokens+now.Sub(m.chat.last).Seconds()/ChatRefill.Seconds())
	}
	m.chat.last = now
	if m.chat.tokens < 1 {
		r.sendErr(c, "chat_rate", "estás mandando mensajes muy rápido")
		return
	}
	m.chat.tokens--
	if messyText(text) {
		r.sendErr(c, "bad_message", "ese mensaje no se puede mandar: tiene letras curseadas o un dibujo de bloques")
		return
	}
	msg := chatMsg{T: "chat", From: m.Name, Text: text, At: now.UTC().Format(time.RFC3339)}
	r.history = append(r.history, msg)
	if len(r.history) > ChatHistory {
		r.history = r.history[len(r.history)-ChatHistory:]
	}
	r.broadcast(msg)
}

// ── asientos ──────────────────────────────────────────────────

func (r *Room) takeSeat(c *Client, seat *int, color string) {
	if r.phase != PhaseConfiguring {
		r.sendErr(c, "wrong_phase", "los asientos se eligen mientras se configura la partida")
		return
	}
	if r.saved != nil {
		r.sendErr(c, "forbidden", "en una partida guardada los lugares los asigna el admin")
		return
	}
	man := r.pkg.Manifest
	if seat == nil || *seat < 0 || *seat >= man.Players.Max {
		r.sendErr(c, "bad_seat", fmt.Sprintf("asiento inválido: de 0 a %d", man.Players.Max-1))
		return
	}
	if s, ok := r.seats[*seat]; ok && s.UserID != c.User.ID {
		r.sendErr(c, "seat_taken", "ese asiento ya está ocupado")
		return
	}
	if color != "" {
		if !contains(man.Colors, color) {
			r.sendErr(c, "bad_color", "ese color no está disponible en este juego")
			return
		}
		for _, s := range r.seats {
			if s.Color == color && s.UserID != c.User.ID {
				r.sendErr(c, "color_taken", "ese color ya lo eligió otro jugador")
				return
			}
		}
	}
	if old := r.seatOf(c.User.ID); old >= 0 {
		delete(r.seats, old)
	}
	r.seats[*seat] = Seat{Player: game.Player{ID: "u" + c.User.ID, Name: c.User.Name, Seat: *seat, Color: color}, UserID: c.User.ID}
	r.broadcastRoom()
}

func (r *Room) leaveSeat(c *Client) {
	if r.phase != PhaseConfiguring {
		r.sendErr(c, "wrong_phase", "solo se puede dejar el asiento antes de empezar")
		return
	}
	if r.saved != nil {
		r.sendErr(c, "forbidden", "en una partida guardada los lugares los asigna el admin")
		return
	}
	if n := r.seatOf(c.User.ID); n >= 0 {
		delete(r.seats, n)
		r.broadcastRoom()
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// ── admin ─────────────────────────────────────────────────────

func (r *Room) chooseGame(ctx context.Context, c *Client, repo, tag string, confirmNewAuthor bool) {
	if r.phase == PhaseInstalling || r.phase == PhasePlaying {
		r.sendErr(c, "wrong_phase", "primero terminá o cancelá la partida actual")
		return
	}
	if strings.TrimSpace(repo) == "" {
		r.sendErr(c, "bad_repo", "falta el repo del juego")
		return
	}
	if r.cfg.Installer == nil {
		r.sendErr(c, "no_installer", "este host todavía no puede instalar juegos")
		return
	}
	if ac, ok := r.cfg.Installer.(AuthorChecker); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		owner, isNew, err := ac.CheckAuthor(ctx, repo)
		cancel()
		if err != nil {
			r.sendErr(c, "bad_repo", err.Error())
			return
		}
		if isNew && !confirmNewAuthor {
			r.send(c, errorMsg{T: "error", Code: "new_author", Author: owner,
				Message: "es el primer juego de " + owner + " que se instala en este host: su código va a correr acá. ¿Confiás en este autor?"})
			return
		}
	}
	r.resetGame(ctx)
	// La partida terminada se suelta: quien entre mientras se arma la próxima
	// no tiene que recibir su estado.
	r.match, r.players = nil, nil
	r.phase, r.progress = PhaseInstalling, 0
	r.installGen++
	gen := r.installGen
	ictx, cancel := context.WithCancel(context.Background())
	r.installCancel = cancel
	r.broadcastRoom()

	go func() {
		defer cancel()
		progress := func(p float64) {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.installGen == gen && r.phase == PhaseInstalling {
				r.progress = min(max(p, 0), 1)
				r.broadcastRoom()
			}
		}
		pkg, err := r.cfg.Installer.Install(ictx, repo, tag, progress)
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.installGen != gen || r.phase != PhaseInstalling {
			return // se canceló o se eligió otro juego
		}
		r.installCancel = nil
		if err != nil {
			r.cfg.Logger.Warn("instalación fallida", "repo", repo, "err", err)
			r.phase = PhaseLobby
			r.broadcast(errorMsg{T: "error", Code: "install_failed", Message: "no se pudo instalar el juego: " + err.Error()})
			r.broadcastRoom()
			return
		}
		r.pkg = pkg
		r.phase = PhaseConfiguring
		r.seats = map[int]Seat{}
		r.options = pkg.Manifest.DefaultOptions()
		r.broadcastRoom()
	}()
}

func (r *Room) setOptions(c *Client, opts game.OptionValues) {
	if r.phase != PhaseConfiguring {
		r.sendErr(c, "wrong_phase", "las opciones se cambian mientras se configura la partida")
		return
	}
	if r.saved != nil {
		r.sendErr(c, "wrong_phase", "una partida guardada sigue con las opciones que tenía")
		return
	}
	merged, err := r.pkg.Manifest.MergeOptions(r.options, opts)
	if err != nil {
		r.sendErr(c, "bad_options", err.Error())
		return
	}
	r.options = merged
	r.broadcastRoom()
}

func (r *Room) start(ctx context.Context, c *Client) {
	if r.phase != PhaseConfiguring {
		r.sendErr(c, "wrong_phase", "no hay una partida configurándose")
		return
	}
	if r.saved != nil {
		r.resume(ctx, c)
		return
	}
	man := r.pkg.Manifest
	if n := len(r.seats); n < man.Players.Min || n > man.Players.Max {
		r.sendErr(c, "bad_players", fmt.Sprintf("%s se juega de %d a %d jugadores (hay %d sentados)", man.Name, man.Players.Min, man.Players.Max, n))
		return
	}
	if r.cfg.Engine == nil {
		r.sendErr(c, "no_engine", "este host todavía no puede correr partidas")
		return
	}
	// Asientos renumerados 0..n-1 en el orden elegido; ids p1..pn.
	seats := r.sortedSeats()
	players := make([]game.Player, len(seats))
	r.players = map[string]string{}
	userIDs := map[string]string{}
	newSeats := map[int]Seat{}
	for i, s := range seats {
		p := s.Player
		p.Seat, p.ID = i, "p"+strconv.Itoa(i+1)
		players[i] = p
		r.players[s.UserID] = p.ID
		userIDs[p.ID] = s.UserID
		newSeats[i] = Seat{Player: p, UserID: s.UserID}
	}
	match, err := r.cfg.Engine.NewMatch(ctx, r.pkg, players, r.options, userIDs)
	if err != nil {
		r.players = nil
		r.cfg.Logger.Error("no se pudo empezar la partida", "err", err)
		r.sendErr(c, "start_failed", "no se pudo empezar la partida: "+err.Error())
		return
	}
	r.seats, r.match, r.phase = newSeats, match, PhasePlaying
	r.afterMatchChange(ctx)
}

func (r *Room) abort(ctx context.Context, c *Client) {
	if r.phase == PhaseLobby {
		r.sendErr(c, "wrong_phase", "no hay nada que cancelar")
		return
	}
	r.resetGame(ctx)
	if r.match != nil {
		if err := r.match.Abort(ctx); err != nil {
			r.cfg.Logger.Error("abortar partida", "err", err)
		}
	}
	r.match, r.players = nil, nil
	r.phase = PhaseLobby
	r.broadcastRoom()
}

// resetGame cancela una instalación en curso y suelta juego y asientos. Una
// partida guardada que se estaba preparando sigue guardada.
// Los miembros offline sin asiento se van.
func (r *Room) resetGame(ctx context.Context) {
	if r.installCancel != nil {
		r.installCancel()
		r.installCancel = nil
	}
	r.installGen++
	if r.saved != nil {
		if err := r.cfg.Engine.Park(ctx, r.saved.ID); err != nil {
			r.cfg.Logger.Error("guardar la partida", "id", r.saved.ID, "err", err)
		}
	}
	r.saved, r.fixed = nil, nil
	r.pkg, r.seats, r.options = nil, nil, nil
	r.dropAway()
}

// dropAway saca de la lista a los desconectados sin asiento.
func (r *Room) dropAway() {
	for i := 0; i < len(r.order); {
		id := r.order[i]
		if !r.members[id].Online && r.seatOf(id) < 0 {
			delete(r.members, id)
			r.order = append(r.order[:i], r.order[i+1:]...)
			continue
		}
		i++
	}
}

// ── partida ───────────────────────────────────────────────────

func (r *Room) move(ctx context.Context, c *Client, moveID string, mv json.RawMessage) {
	res := func(ok bool, e *game.MoveError) {
		r.send(c, moveResultMsg{T: "match.moveResult", MoveID: moveID, OK: ok, Error: e})
	}
	if r.phase != PhasePlaying || r.match == nil {
		res(false, &game.MoveError{Code: "no_match", Message: "no hay una partida en curso"})
		return
	}
	// Los dados de quien no está los puede tirar el admin, si el juego lo pide
	// en su status; qué jugada vale lo deciden las reglas con ctx.admin.
	admin := c.User.Role == "admin"
	st := r.match.Status()
	asAdmin := admin && st.AdminMoves
	pid, ok := r.players[c.User.ID]
	if !ok && !asAdmin {
		res(false, &game.MoveError{Code: "spectator", Message: "estás mirando, no jugando"})
		return
	}
	if !st.IsActive(pid) && !asAdmin {
		res(false, &game.MoveError{Code: "not_your_turn", Message: "no es tu turno"})
		return
	}
	if len(mv) == 0 {
		mv = json.RawMessage("null")
	}
	merr, err := r.match.Move(ctx, pid, admin, mv)
	if err != nil {
		r.cfg.Logger.Error("motor de juego", "err", err)
		res(false, &game.MoveError{Code: "engine_error", Message: "el juego falló al procesar la jugada"})
		return
	}
	if merr != nil {
		res(false, merr)
		return
	}
	res(true, nil)
	r.afterMatchChange(ctx)
}

// removePlayer saca de la partida a un jugador desconectado. Su lugar queda
// con su nombre, marcado como que salió.
func (r *Room) removePlayer(ctx context.Context, c *Client, playerID string) {
	if r.phase != PhasePlaying || r.match == nil {
		r.sendErr(c, "no_match", "no hay una partida en curso")
		return
	}
	n := -1
	for i, s := range r.seats {
		if s.ID == playerID && !s.Left {
			n = i
		}
	}
	if n < 0 {
		r.sendErr(c, "bad_member", "ese jugador no está en la partida")
		return
	}
	s := r.seats[n]
	if m := r.members[s.UserID]; m != nil && m.Online {
		r.sendErr(c, "bad_member", s.Name+" está conectado: solo se puede sacar a quien se desconectó")
		return
	}
	merr, err := r.match.Remove(ctx, playerID)
	if err != nil {
		r.cfg.Logger.Error("sacar a un jugador", "err", err)
		r.sendErr(c, "engine_error", "el juego falló al sacar a "+s.Name)
		return
	}
	if merr != nil {
		r.sendErr(c, "bad_member", "no se pudo sacar a "+s.Name+": "+merr.Message)
		return
	}
	// Si vuelve, entra a mirar.
	delete(r.players, s.UserID)
	s.Left, s.UserID = true, ""
	r.seats[n] = s
	r.dropAway()
	r.afterMatchChange(ctx)
}

// afterMatchChange manda la vista a cada conexión y, si terminó, pasa a resultados.
func (r *Room) afterMatchChange(ctx context.Context) {
	if r.match.Status().Phase == "over" {
		r.phase = PhaseResults
	}
	r.broadcastRoom()
	for c := range r.clients {
		r.sendMatchState(ctx, c)
	}
}

func (r *Room) sendMatchState(ctx context.Context, c *Client) {
	pid := r.players[c.User.ID]
	view, err := r.match.View(ctx, pid, c.User.Role == "admin")
	if err != nil {
		r.cfg.Logger.Error("vista de la partida", "err", err, "viewer", pid)
		r.sendErr(c, "view_failed", "no se pudo mostrar la partida")
		return
	}
	var me *string
	if pid != "" {
		me = &pid
	}
	r.send(c, matchStateMsg{T: "match.state", Me: me, View: view, Status: r.match.Status(), Seq: r.match.Seq()})
}

// UsesGame dice si la sala tiene cargada esa versión del juego (eligiéndola,
// configurándola o jugando).
func (r *Room) UsesGame(key, version string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.usesGame(key, version)
}

func (r *Room) usesGame(key, version string) bool {
	return r.pkg != nil && r.phase != PhaseLobby && r.pkg.Key() == key && r.pkg.Manifest.Version == version
}
