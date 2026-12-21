import { describe, expect, it } from "vitest";
import { RoomSocket, backoff, wsURL, type WSLike } from "./socket";

class FakeWS implements WSLike {
  readyState = 0;
  sent: string[] = [];
  onopen: WSLike["onopen"] = null;
  onclose: WSLike["onclose"] = null;
  onmessage: WSLike["onmessage"] = null;
  onerror: WSLike["onerror"] = null;
  send(d: string) { this.sent.push(d); }
  close() { this.readyState = 3; }
  open() { this.readyState = 1; this.onopen?.({}); }
  msg(m: unknown) { this.onmessage?.({ data: typeof m === "string" ? m : JSON.stringify(m) }); }
  drop() { this.readyState = 3; this.onclose?.({ code: 1006 }); }
}

function harness(beforeRetry?: () => Promise<boolean>) {
  const sockets: FakeWS[] = [];
  const timers: { fn: () => void; ms: number }[] = [];
  const msgs: unknown[] = [];
  const statuses: string[] = [];
  const s = new RoomSocket({
    url: "ws://h/ws",
    onMessage: (m) => msgs.push(m),
    onStatus: (st, ms) => statuses.push(ms === undefined ? st : `${st}:${ms}`),
    create: () => { const w = new FakeWS(); sockets.push(w); return w; },
    setTimer: (fn, ms) => { const t = { fn, ms }; timers.push(t); return t; },
    clearTimer: (t) => { const i = timers.indexOf(t as never); if (i >= 0) timers.splice(i, 1); },
    random: () => 1,
    baseMs: 100,
    maxMs: 1000,
    beforeRetry,
  });
  const fire = async () => { const t = timers.shift()!; t.fn(); await Promise.resolve(); await Promise.resolve(); return t.ms; };
  return { s, sockets, timers, msgs, statuses, fire };
}

describe("backoff", () => {
  it("crece exponencial, con tope y azar entre la mitad y el total", () => {
    expect(backoff(0, 100, 1000, () => 1)).toBe(100);
    expect(backoff(0, 100, 1000, () => 0)).toBe(50);
    expect(backoff(3, 100, 1000, () => 1)).toBe(800);
    expect(backoff(10, 100, 1000, () => 1)).toBe(1000);
  });
});

describe("RoomSocket", () => {
  it("reconecta con espera creciente y la reinicia con welcome", async () => {
    const h = harness();
    expect(h.sockets).toHaveLength(1);
    h.sockets[0].drop();
    expect(await h.fire()).toBe(100);
    h.sockets[1].drop();
    expect(await h.fire()).toBe(200);
    h.sockets[2].drop();
    expect(await h.fire()).toBe(400);
    const ws = h.sockets[3];
    ws.open();
    ws.msg({ t: "welcome", you: {}, serverVersion: "x" });
    ws.msg("no es json");
    ws.msg({ sin: "t" });
    expect(h.msgs).toHaveLength(1);
    ws.drop();
    expect(await h.fire()).toBe(100); // volvió a empezar
  });

  it("send solo con conexión abierta", () => {
    const h = harness();
    expect(h.s.send({ t: "ping" })).toBe(false);
    h.sockets[0].open();
    expect(h.s.send({ t: "chat.send", text: "hola" })).toBe(true);
    expect(JSON.parse(h.sockets[0].sent[0])).toEqual({ t: "chat.send", text: "hola" });
  });

  it("deja de reintentar si beforeRetry dice que no (sesión vencida)", async () => {
    const h = harness(async () => false);
    h.sockets[0].drop();
    await h.fire();
    expect(h.sockets).toHaveLength(1);
    expect(h.timers).toHaveLength(0);
  });

  it("stop corta todo y retryNow adelanta el reintento", async () => {
    const h = harness();
    h.sockets[0].drop();
    expect(h.timers).toHaveLength(1);
    h.s.retryNow();
    expect(h.timers).toHaveLength(0);
    expect(h.sockets).toHaveLength(2);
    h.s.stop();
    h.sockets[1].drop(); // llega el close del socket viejo
    expect(h.timers).toHaveLength(0);
  });

  it("wsURL usa wss con https", () => {
    expect(wsURL({ protocol: "https:", host: "a:1" })).toBe("wss://a:1/ws");
    expect(wsURL({ protocol: "http:", host: "a" })).toBe("ws://a/ws");
  });
});
