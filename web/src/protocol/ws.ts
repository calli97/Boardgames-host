// Copiado de boardgame-sdk@a08720b (ws.ts) por scripts/sync-protocol.sh. No editar acá.
import type { GameStatus, Json, MoveError, Player, PlayerID } from "./common.js";
import type { GameOption, OptionValues } from "./manifest.js";

/**
 * Mensajes WebSocket entre el front del host (navegador) y el servidor Go,
 * en `/ws`. Un socket por pestaña. Todo es JSON con un campo `t` (tipo).
 * Esto es interno del host: los juegos no lo ven, ellos solo hablan por
 * postMessage (iframe.ts). Se publica acá para que el front y el servidor
 * compartan una sola definición.
 *
 * Una sola partida a la vez por host (D-16): hay una única sala.
 */

/** Fases de la sala (doc 03). */
export type RoomPhase = "lobby" | "installing" | "configuring" | "playing" | "results";

export interface Member {
  userId: string;
  name: string;
  role: "admin" | "player" | "guest";
  online: boolean;
}

/** El juego elegido, con lo que el front necesita del manifest. */
export interface GameInfo {
  id: string;
  name: string;
  version: string;
  players: { min: number; max: number };
  /** "owner/repo" de GitHub. */
  repo?: string;
  /** Página del juego para el iframe: /games/OWNER/REPO/VERSION/<client>. */
  clientUrl?: string;
  description?: string;
  /** Opciones del manifest, para armar el formulario de configuración. */
  optionDefs?: GameOption[];
  colors?: string[];
}

export interface RoomState {
  phase: RoomPhase;
  members: Member[];
  /** Juego elegido (desde "installing" en adelante). */
  game?: GameInfo;
  /** Progreso de descarga, 0..1, en "installing". */
  installProgress?: number;
  /** Asientos y opciones (desde "configuring"). */
  seats?: (Player & { userId: string })[];
  options?: OptionValues;
  /** En "playing": el juego permite que el admin saque a un desconectado. */
  canRemove?: boolean;
  /** Partida guardada que se está preparando para seguir (en "configuring"). */
  saved?: SavedMatch;
}

/** Una partida sin terminar. El host la guarda en cada jugada. */
export interface SavedMatch {
  id: number;
  /** "owner/repo" y la versión del juego con la que se sigue. */
  game: string;
  version: string;
  /** Sus lugares, con el nombre de quien los jugaba. Se sigue con esa misma cantidad. */
  players: Player[];
  /** Cantidad de jugadas. */
  seq: number;
  label?: string;
  createdAt: string;
  /** Fecha de la última jugada. */
  updatedAt: string;
}

// ── cliente → servidor ────────────────────────────────────────

export type ClientMessage =
  | { t: "chat.send"; text: string }
  | { t: "seat.take"; seat: number; color?: string }
  | { t: "seat.leave" }
  // Solo admin:
  // confirmNewAuthor: el admin aceptó instalar el primer juego de ese autor
  // (después de recibir el error "new_author").
  | { t: "admin.chooseGame"; repo: string; tag?: string; confirmNewAuthor?: boolean }
  | { t: "admin.setOptions"; options: OptionValues }
  // Con una partida guardada cargada, admin.start la sigue: tienen que estar
  // todos sus lugares ocupados y conectados.
  | { t: "admin.start" }
  | { t: "admin.loadMatch"; id: number }
  // Con una partida guardada cargada: pone a userId en ese lugar (sin userId,
  // lo deja libre). Si los dos tenían lugar, se intercambian.
  | { t: "admin.assignSeat"; seat: number; userId?: string }
  // Vuelve al lobby y deja la partida guardada; admin.abort la da por perdida.
  | { t: "admin.saveAndLeave" }
  | { t: "admin.abort" }
  // Saca de la partida en curso a un jugador desconectado. No se puede deshacer.
  | { t: "admin.removePlayer"; playerId: PlayerID }
  // En partida (lo reenvía el host desde el iframe):
  | { t: "match.move"; moveId: string; move: Json }
  | { t: "ping" };

// ── servidor → cliente ────────────────────────────────────────

export type ServerMessage =
  | { t: "welcome"; you: Member; serverVersion: string }
  | { t: "room"; room: RoomState }
  | { t: "chat"; from: string; text: string; at: string }
  | { t: "match.state"; me: PlayerID | null; view: Json; status: GameStatus; seq: number }
  | { t: "match.moveResult"; moveId: string; ok: boolean; error?: MoveError }
  // author: solo con code "new_author" (el usuario de GitHub del repo).
  | { t: "error"; code: ErrorCode; message: string; author?: string }
  | { t: "pong" };

/** Códigos de error que manda el host en `{ t: "error" }`. */
export const ERROR_CODES = [
  "unknown_message", "bad_message", "forbidden", "spectator", "wrong_phase",
  "chat_rate", "chat_too_long",
  "bad_seat", "seat_taken", "bad_color", "color_taken", "bad_players",
  "bad_repo", "no_installer", "new_author", "install_failed", "bad_options",
  "no_engine", "start_failed", "bad_member", "load_failed", "save_failed", "engine_error", "no_match", "not_your_turn", "view_failed",
] as const;
export type ErrorCode = (typeof ERROR_CODES)[number];
