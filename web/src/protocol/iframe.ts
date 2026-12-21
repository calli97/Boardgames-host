// Copiado de boardgame-sdk@0f4f821 (iframe.ts) por scripts/sync-protocol.sh. No editar acá.
import type { GameStatus, Json, MoveError, Player, PlayerID } from "./common.js";
import type { OptionValues } from "./manifest.js";

/**
 * Mensajes `postMessage` entre la página del host y la UI del juego.
 *
 * La UI del juego corre en `<iframe sandbox="allow-scripts">` sin
 * `allow-same-origin` (origen opaco: no ve cookies ni puede llamar a la API
 * del host). Por eso todo pasa por estos mensajes, y los dos lados validan
 * lo que reciben con `isHostToGame` / `isGameToHost`.
 *
 * Flujo:
 *   juego → host  ready
 *   host  → juego init          (una vez)
 *   host  → juego state         (al iniciar y después de cada jugada de cualquiera)
 *   juego → host  move          (el jugador propone una jugada)
 *   host  → juego moveResult    (aceptada o rechazada, con el mismo moveId)
 */

/** Marca para reconocer nuestros mensajes entre otros postMessage. */
export const IFRAME_PROTOCOL = "bg/1" as const;

interface Envelope<T extends string> {
  protocol: typeof IFRAME_PROTOCOL;
  type: T;
}

// ── host → juego ──────────────────────────────────────────────

export interface InitMessage extends Envelope<"init"> {
  gameId: string;
  gameVersion: string;
  /** Quién mira: un jugador, o null si es espectador. */
  me: PlayerID | null;
  players: Player[];
  options: OptionValues;
  /** Idioma preferido del usuario, p. ej. "es-AR". */
  locale: string;
}

export interface StateMessage<V extends Json = Json> extends Envelope<"state"> {
  /** Vista para este usuario (resultado de `view`). */
  view: V;
  status: GameStatus;
  /** Número de jugada; crece de a uno. Sirve para descartar estados viejos. */
  seq: number;
}

export interface MoveResultMessage extends Envelope<"moveResult"> {
  moveId: string;
  ok: boolean;
  error?: MoveError;
}

export type HostToGame<V extends Json = Json> = InitMessage | StateMessage<V> | MoveResultMessage;

// ── juego → host ──────────────────────────────────────────────

export interface ReadyMessage extends Envelope<"ready"> {
  /** hostApi con el que se compiló la UI. */
  hostApi: string;
}

export interface MoveMessage<M extends Json = Json> extends Envelope<"move"> {
  /** Id que elige la UI para emparejar la respuesta. */
  moveId: string;
  move: M;
}

/** La UI pide un alto para el iframe (opcional; por defecto ocupa el área de juego). */
export interface ResizeMessage extends Envelope<"resize"> {
  height: number;
}

export type GameToHost<M extends Json = Json> = ReadyMessage | MoveMessage<M> | ResizeMessage;

// ── validación ────────────────────────────────────────────────

function envelopeType(x: unknown): string | null {
  if (typeof x !== "object" || x === null) return null;
  const o = x as Record<string, unknown>;
  return o.protocol === IFRAME_PROTOCOL && typeof o.type === "string" ? o.type : null;
}

const MOVE_ID_RE = /^[A-Za-z0-9_-]{1,64}$/;

/** El host usa esto para filtrar lo que manda el iframe (código ajeno). */
export function isGameToHost(x: unknown): x is GameToHost {
  const o = x as Record<string, unknown>;
  switch (envelopeType(x)) {
    case "ready":
      return typeof o.hostApi === "string";
    case "move":
      return typeof o.moveId === "string" && MOVE_ID_RE.test(o.moveId) && "move" in o;
    case "resize":
      return typeof o.height === "number" && Number.isFinite(o.height) && o.height >= 0 && o.height <= 10000;
    default:
      return false;
  }
}

/** La UI del juego usa esto para filtrar lo que le llega. */
export function isHostToGame(x: unknown): x is HostToGame {
  const o = x as Record<string, unknown>;
  switch (envelopeType(x)) {
    case "init":
      return typeof o.gameId === "string" && Array.isArray(o.players);
    case "state":
      return typeof o.seq === "number" && typeof o.status === "object" && "view" in o;
    case "moveResult":
      return typeof o.moveId === "string" && typeof o.ok === "boolean";
    default:
      return false;
  }
}
