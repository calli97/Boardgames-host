import type { ClientMessage, ServerMessage } from "./protocol";

/** Lo mínimo de WebSocket que usamos (para poder probar con uno falso). */
export interface WSLike {
  readyState: number;
  send(data: string): void;
  close(code?: number, reason?: string): void;
  onopen: ((ev: unknown) => void) | null;
  onclose: ((ev: { code: number }) => void) | null;
  onmessage: ((ev: { data: unknown }) => void) | null;
  onerror: ((ev: unknown) => void) | null;
}

export type SocketStatus = "connecting" | "open" | "closed";

export interface SocketOptions {
  url: string;
  onMessage: (m: ServerMessage) => void;
  onStatus?: (s: SocketStatus, retryInMs?: number) => void;
  /** Antes de reintentar: si devuelve false se deja de intentar (p. ej. la sesión venció). */
  beforeRetry?: () => Promise<boolean>;
  create?: (url: string) => WSLike;
  setTimer?: (fn: () => void, ms: number) => unknown;
  clearTimer?: (t: unknown) => void;
  random?: () => number;
  baseMs?: number;
  maxMs?: number;
}

const OPEN = 1;

/** Espera antes del intento n (0, 1, 2…): exponencial con tope y algo de azar. */
export function backoff(attempt: number, baseMs = 500, maxMs = 15000, random = Math.random): number {
  const exp = Math.min(maxMs, baseMs * 2 ** attempt);
  return Math.round(exp / 2 + (random() * exp) / 2);
}

/**
 * Conexión a /ws que se reconecta sola. Los mensajes enviados sin conexión
 * se descartan (salvo que se pida encolar): el estado de la sala llega
 * completo al reconectar.
 */
export class RoomSocket {
  private ws: WSLike | null = null;
  private attempt = 0;
  private timer: unknown = null;
  private stopped = false;
  private readonly o: Required<Omit<SocketOptions, "beforeRetry" | "onStatus">> &
    Pick<SocketOptions, "beforeRetry" | "onStatus">;

  constructor(opts: SocketOptions) {
    this.o = {
      create: (u) => new WebSocket(u) as unknown as WSLike,
      setTimer: (fn, ms) => setTimeout(fn, ms),
      clearTimer: (t) => clearTimeout(t as ReturnType<typeof setTimeout>),
      random: Math.random,
      baseMs: 500,
      maxMs: 15000,
      ...opts,
    };
    this.connect();
  }

  private status(s: SocketStatus, retry?: number) {
    this.o.onStatus?.(s, retry);
  }

  private connect() {
    if (this.stopped) return;
    this.status("connecting");
    const ws = this.o.create(this.o.url);
    this.ws = ws;
    ws.onopen = () => {
      if (this.ws !== ws) return;
      this.status("open");
    };
    ws.onmessage = (ev) => {
      if (this.ws !== ws || typeof ev.data !== "string") return;
      let m: ServerMessage;
      try {
        m = JSON.parse(ev.data);
      } catch {
        return;
      }
      if (m && typeof m === "object" && typeof (m as { t?: unknown }).t === "string") {
        // Recién con el welcome se da la conexión por buena.
        if (m.t === "welcome") this.attempt = 0;
        this.o.onMessage(m);
      }
    };
    ws.onerror = () => {};
    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.ws = null;
      this.scheduleRetry();
    };
  }

  private scheduleRetry() {
    if (this.stopped) return;
    const wait = backoff(this.attempt, this.o.baseMs, this.o.maxMs, this.o.random);
    this.attempt++;
    this.status("closed", wait);
    this.timer = this.o.setTimer(async () => {
      this.timer = null;
      if (this.stopped) return;
      if (this.o.beforeRetry && !(await this.o.beforeRetry())) {
        this.stop();
        return;
      }
      this.connect();
    }, wait);
  }

  /** Manda un mensaje; devuelve false si no hay conexión. */
  send(m: ClientMessage): boolean {
    if (!this.ws || this.ws.readyState !== OPEN) return false;
    this.ws.send(JSON.stringify(m));
    return true;
  }

  /** Reintenta ya (p. ej. al volver a la pestaña). */
  retryNow() {
    if (this.stopped || this.ws) return;
    if (this.timer !== null) this.o.clearTimer(this.timer);
    this.timer = null;
    this.connect();
  }

  stop() {
    this.stopped = true;
    if (this.timer !== null) this.o.clearTimer(this.timer);
    this.timer = null;
    const ws = this.ws;
    this.ws = null;
    ws?.close(1000, "bye");
    this.status("closed");
  }
}

export function wsURL(loc: { protocol: string; host: string } = location): string {
  return (loc.protocol === "https:" ? "wss://" : "ws://") + loc.host + "/ws";
}
