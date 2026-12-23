// Copiado de boardgame-sdk@a08720b (logic.ts) por scripts/sync-protocol.sh. No editar acá.
import type { GameStatus, Json, MoveResult, Player, PlayerID } from "./common.js";
import type { OptionValues } from "./manifest.js";

/**
 * Contrato de las reglas de un juego (D-11, D-14).
 *
 * El juego escribe sus reglas en TypeScript, las bundlea a un solo
 * `logic.js` (esbuild, target ES2017, formato IIFE) y el host lo ejecuta con
 * goja. El servidor es autoritativo: el navegador solo propone jugadas.
 *
 * Reglas para que funcione en el host:
 * - Funciones puras: el mismo estado + la misma jugada + la misma
 *   aleatoriedad dan el mismo resultado. Nada de `Date.now()` ni `Math.random()`:
 *   usar `ctx.random`, que el host siembra y guarda (así una partida se puede
 *   repetir y auditar).
 * - El estado `S` tiene que ser JSON (el host lo guarda después de cada jugada).
 * - No hay red, disco, timers ni `require`/`import` en tiempo de ejecución.
 *   Cada llamada tiene un límite de tiempo; si se pasa, el host la corta.
 * - Cartas ocultas y demás información privada viven en `S`; `view` decide
 *   qué ve cada jugador. Nunca mandar `S` entero a la UI.
 */
// S, M y V tienen que poder pasar por JSON (se chequea en tiempo de ejecución,
// no en el tipo: así se pueden usar interfaces).
export interface GameLogic<S = Json, M = Json, V = Json> {
  /** Estado inicial de la partida. */
  setup(ctx: SetupContext): S;

  /**
   * Valida y aplica una jugada de `player`. No debe mutar `state`. `player` es
   * null solo si mueve un admin que no juega (ver `adminMoves` en GameStatus).
   */
  move(state: S, player: PlayerID, move: M, ctx: MoveContext): MoveResult<S>;

  /**
   * Saca de la partida a `player`, que se desconectó y no vuelve. Lo pide el
   * admin. La partida tiene que poder seguir sin él: nunca más mueve. Opcional:
   * sin esta función, el host no ofrece sacar a nadie.
   */
  remove?(state: S, player: PlayerID, ctx: MoveContext): MoveResult<S>;

  /** Lo que ve `viewer` (null = espectador, solo información pública). */
  view(state: S, viewer: PlayerID | null, ctx: ViewContext): V;

  /** Quién juega ahora o si la partida terminó. */
  status(state: S, ctx: ViewContext): GameStatus;
}

/** Datos que el host le pasa a la lógica en cada llamada. */
export interface ViewContext {
  players: readonly Player[];
  options: Readonly<OptionValues>;
  /** Quien mira o mueve es el admin del host. Lo pone el servidor. Falta en hosts anteriores a la 0.4.3. */
  admin?: boolean;
}

export interface SetupContext extends ViewContext {
  random: Random;
}

export interface MoveContext extends ViewContext {
  random: Random;
}

/**
 * Aleatoriedad que provee el host (dados, mezclar el mazo). La semilla la
 * maneja el host y avanza con cada uso.
 */
export interface Random {
  /** Entero uniforme en [0, n). */
  int(n: number): number;
  /** Tirada de un dado de `sides` caras: entero en [1, sides]. */
  die(sides?: number): number;
  /** Copia mezclada del arreglo (Fisher-Yates). */
  shuffle<T>(items: readonly T[]): T[];
}

/**
 * Nombre de la global donde el bundle de `logic.js` deja el juego. El host,
 * después de evaluar el script, lee `globalThis[LOGIC_GLOBAL]`.
 */
export const LOGIC_GLOBAL = "__boardgame__" as const;

/**
 * Registra las reglas del juego. Es lo único que el `logic.js` tiene que
 * llamar; el SDK de reglas lo reexporta para que el autor escriba:
 *
 *   export default defineGame({ setup, move, view, status });
 */
export function defineGame<S = Json, M = Json, V = Json>(
  game: GameLogic<S, M, V>,
): GameLogic<S, M, V> {
  (globalThis as Record<string, unknown>)[LOGIC_GLOBAL] = game;
  return game;
}
