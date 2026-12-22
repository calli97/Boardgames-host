// Copiado de boardgame-sdk@1a97f4a (common.ts) por scripts/sync-protocol.sh. No editar acá.
/** Identificador estable de un jugador dentro de una partida (lo asigna el host). */
export type PlayerID = string;

/** Cualquier valor que sobreviva a JSON.stringify/parse sin cambios. */
export type Json = null | boolean | number | string | Json[] | { [key: string]: Json };

/** Un jugador sentado en la partida. */
export interface Player {
  id: PlayerID;
  /** Nombre visible (usuario o apodo de invitado). */
  name: string;
  /** Asiento, 0..n-1, en el orden de juego inicial. */
  seat: number;
  /** Color elegido en la configuración, si el juego usa colores. */
  color?: string;
  /** Equipo, si el juego usa equipos. */
  team?: number;
}

/** Estado de la partida tal como lo reporta la lógica del juego. */
export type GameStatus =
  | {
      phase: "playing";
      /** Jugadores que pueden mover ahora (uno en juegos por turnos, varios en jugadas simultáneas). */
      activePlayers: PlayerID[];
      /** Texto corto para la UI del host, p. ej. "Ronda 3". Opcional. */
      label?: string;
    }
  | {
      phase: "over";
      /** Posiciones finales: ranking[0] son los ganadores (puede haber empate). */
      ranking: PlayerID[][];
      /** Puntaje final por jugador, si el juego tiene puntaje. */
      scores?: Record<PlayerID, number>;
      label?: string;
    };

/** Resultado de intentar aplicar una jugada. */
export type MoveResult<S> = { ok: true; state: S } | { ok: false; error: MoveError };

/** Error de jugada: `code` lo interpreta el juego, `message` se le muestra al jugador. */
export interface MoveError {
  code: string;
  message: string;
}
