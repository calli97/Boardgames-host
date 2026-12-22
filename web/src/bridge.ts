import {
  IFRAME_PROTOCOL,
  isGameToHost,
  type GameStatus,
  type HostToGame,
  type Json,
  type MoveError,
  type OptionValues,
  type Player,
  type PlayerID,
} from "./protocol";

/** Lo que el puente necesita de window y del iframe (falsos en los tests). */
export interface MessageSourceLike {
  postMessage(msg: unknown, targetOrigin: string): void;
}

export interface BridgeOptions {
  /** La ventana del iframe: solo se aceptan mensajes que vengan de ella. */
  frame: () => MessageSourceLike | null;
  /** Manda la jugada por /ws. Devuelve false si no hay conexión. */
  sendMove: (moveId: string, move: Json) => boolean;
  onResize?: (height: number) => void;
  onReady?: () => void;
  /** El juego terminó de animar y ya muestra el estado `seq`. */
  onShown?: (seq: number) => void;
}

export interface InitData {
  gameId: string;
  gameVersion: string;
  me: PlayerID | null;
  players: Player[];
  options: OptionValues;
  locale: string;
}

const MAX_PENDING = 64;

/**
 * Puente postMessage entre la página del host y la UI del juego (código
 * ajeno, en un iframe sandbox con origen opaco). Se filtra por la ventana
 * de origen (no por origin, que es "null") y por isGameToHost.
 */
export class GameBridge {
  private ready = false;
  private init: InitData | null = null;
  private state: { view: Json; status: GameStatus; seq: number } | null = null;
  private sentSeq = -1;
  private pending = new Set<string>();

  constructor(private readonly o: BridgeOptions) {}

  /** Handler para window "message". */
  handleEvent = (ev: { source: unknown; data: unknown }) => {
    const frame = this.o.frame();
    if (!frame || ev.source !== frame) return;
    const m = ev.data;
    if (!isGameToHost(m)) return;
    switch (m.type) {
      case "ready":
        // También llega si el iframe se recargó: se vuelve a mandar todo.
        this.ready = true;
        this.sentSeq = -1;
        this.pending.clear();
        this.o.onReady?.();
        this.flush();
        break;
      case "move":
        if (!this.ready) return;
        if (this.pending.size >= MAX_PENDING) {
          this.post({ protocol: IFRAME_PROTOCOL, type: "moveResult", moveId: m.moveId, ok: false,
            error: { code: "too_many", message: "demasiadas jugadas sin respuesta" } });
          return;
        }
        if (this.o.sendMove(m.moveId, m.move as Json)) {
          this.pending.add(m.moveId);
        } else {
          this.post({ protocol: IFRAME_PROTOCOL, type: "moveResult", moveId: m.moveId, ok: false,
            error: { code: "offline", message: "sin conexión con el host; probá de nuevo" } });
        }
        break;
      case "resize":
        this.o.onResize?.(m.height);
        break;
      case "shown":
        // Un seq que todavía no se mandó no puede estar a la vista.
        if (m.seq <= this.sentSeq) this.o.onShown?.(m.seq);
        break;
    }
  };

  /** Datos de init (jugadores, opciones…). Se mandan cuando el juego avisa ready. */
  setInit(d: InitData) {
    const changed = JSON.stringify(d) !== JSON.stringify(this.init);
    this.init = d;
    if (changed && this.ready) {
      this.sentSeq = -1; // el juego vuelve a recibir init + estado
      this.flush();
    }
  }

  /** Estado nuevo desde /ws (match.state). */
  setState(view: Json, status: GameStatus, seq: number) {
    if (this.state && seq < this.state.seq) return; // viejo
    this.state = { view, status, seq };
    this.flush();
  }

  /** Respuesta a una jugada (match.moveResult). Solo se reenvía si la mandó este iframe. */
  moveResult(moveId: string, ok: boolean, error?: MoveError) {
    if (!this.pending.delete(moveId)) return;
    this.post({ protocol: IFRAME_PROTOCOL, type: "moveResult", moveId, ok, ...(error ? { error } : {}) });
  }

  /** El iframe se recargó o cambió: hay que esperar otro ready. */
  reset() {
    this.ready = false;
    this.sentSeq = -1;
    this.pending.clear();
  }

  private flush() {
    if (!this.ready || !this.init) return;
    if (this.sentSeq === -1) {
      this.post({ protocol: IFRAME_PROTOCOL, type: "init", ...this.init });
      this.sentSeq = -2; // init mandado, estado todavía no
    }
    if (this.state && this.state.seq !== this.sentSeq) {
      this.post({ protocol: IFRAME_PROTOCOL, type: "state", ...this.state });
      this.sentSeq = this.state.seq;
    }
  }

  private post(m: HostToGame) {
    // Origen opaco: no hay otro targetOrigin posible. Lo que se manda es
    // solo lo que ese jugador puede ver (view), igual que por /ws.
    this.o.frame()?.postMessage(m, "*");
  }
}
