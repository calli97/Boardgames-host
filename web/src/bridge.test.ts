import { describe, expect, it } from "vitest";
import { GameBridge, type InitData } from "./bridge";

const P = "bg/1";

function setup() {
  const posted: any[] = [];
  const frame = { postMessage: (m: unknown) => posted.push(m) };
  const sent: [string, unknown][] = [];
  let online = true;
  const heights: number[] = [];
  const shown: number[] = [];
  const b = new GameBridge({
    frame: () => frame,
    sendMove: (id, mv) => {
      if (!online) return false;
      sent.push([id, mv]);
      return true;
    },
    onResize: (h) => heights.push(h),
    onShown: (s) => shown.push(s),
  });
  const init: InitData = { gameId: "contador", gameVersion: "1.0.0", me: "p1", players: [{ id: "p1", name: "Ana", seat: 0 }], options: {}, locale: "es" };
  const fromGame = (data: unknown, source: unknown = frame) => b.handleEvent({ source, data });
  return { b, posted, sent, frame, init, fromGame, heights, shown, setOnline: (v: boolean) => (online = v) };
}

describe("GameBridge", () => {
  it("manda init y estado después de ready, sin duplicar", () => {
    const t = setup();
    t.b.setInit(t.init);
    t.b.setState({ total: 1 }, { phase: "playing", activePlayers: ["p1"] }, 0);
    expect(t.posted).toHaveLength(0); // el juego todavía no avisó ready
    t.fromGame({ protocol: P, type: "ready", hostApi: "1" });
    expect(t.posted.map((m) => m.type)).toEqual(["init", "state"]);
    expect(t.posted[0].me).toBe("p1");
    t.b.setState({ total: 1 }, { phase: "playing", activePlayers: ["p1"] }, 0);
    expect(t.posted).toHaveLength(2);
    t.b.setState({ total: 3 }, { phase: "playing", activePlayers: ["p1"] }, 1);
    t.b.setState({ total: 0 }, { phase: "playing", activePlayers: ["p1"] }, 0); // viejo
    expect(t.posted.map((m) => m.seq)).toEqual([undefined, 0, 1]);
  });

  it("avisa lo que el juego ya muestra, salvo estados que no se mandaron", () => {
    const t = setup();
    t.b.setInit(t.init);
    t.fromGame({ protocol: P, type: "ready", hostApi: "1" });
    t.fromGame({ protocol: P, type: "shown", seq: 0 }); // todavía no hay estado
    t.b.setState({ total: 1 }, { phase: "playing", activePlayers: ["p1"] }, 3);
    for (const seq of [2, 3, 4, -1, 1.5]) t.fromGame({ protocol: P, type: "shown", seq });
    expect(t.shown).toEqual([2, 3]);
  });

  it("ignora mensajes de otras ventanas y mensajes inválidos", () => {
    const t = setup();
    t.b.setInit(t.init);
    t.fromGame({ protocol: P, type: "ready", hostApi: "1" }, { postMessage() {} }); // otra ventana
    t.fromGame({ protocol: P, type: "ready", hostApi: "1" }, null);
    expect(t.posted).toHaveLength(0);
    t.fromGame({ protocol: P, type: "ready", hostApi: "1" });
    t.posted.length = 0;
    for (const bad of [
      null, "hola", 42, { type: "move", moveId: "a", move: 1 }, // sin protocol
      { protocol: "bg/2", type: "move", moveId: "a", move: 1 },
      { protocol: P, type: "move", moveId: "../x", move: 1 },
      { protocol: P, type: "move", moveId: "a".repeat(65), move: 1 },
      { protocol: P, type: "move", moveId: "a" }, // sin move
      { protocol: P, type: "resize", height: 1e9 },
      { protocol: P, type: "resize", height: Number.NaN },
      { protocol: P, type: "eval", code: "x" },
    ]) t.fromGame(bad);
    expect(t.sent).toHaveLength(0);
    expect(t.heights).toHaveLength(0);
    expect(t.posted).toHaveLength(0);
  });

  it("reenvía jugadas y solo las respuestas de este iframe", () => {
    const t = setup();
    t.b.setInit(t.init);
    t.fromGame({ protocol: P, type: "move", moveId: "m0", move: { add: 1 } }); // antes de ready
    expect(t.sent).toHaveLength(0);
    t.fromGame({ protocol: P, type: "ready", hostApi: "1" });
    t.posted.length = 0;
    t.fromGame({ protocol: P, type: "move", moveId: "m1", move: { add: 2 } });
    expect(t.sent).toEqual([["m1", { add: 2 }]]);
    t.b.moveResult("otra", true);
    t.b.moveResult("m1", false, { code: "bad", message: "no" });
    t.b.moveResult("m1", true); // repetida
    expect(t.posted).toEqual([{ protocol: P, type: "moveResult", moveId: "m1", ok: false, error: { code: "bad", message: "no" } }]);
  });

  it("sin conexión responde enseguida con error", () => {
    const t = setup();
    t.b.setInit(t.init);
    t.fromGame({ protocol: P, type: "ready", hostApi: "1" });
    t.posted.length = 0;
    t.setOnline(false);
    t.fromGame({ protocol: P, type: "move", moveId: "m1", move: 1 });
    expect(t.posted[0]).toMatchObject({ type: "moveResult", moveId: "m1", ok: false, error: { code: "offline" } });
  });

  it("resize válido y reinit al cambiar los datos", () => {
    const t = setup();
    t.b.setInit(t.init);
    t.fromGame({ protocol: P, type: "ready", hostApi: "1" });
    t.fromGame({ protocol: P, type: "resize", height: 480 });
    expect(t.heights).toEqual([480]);
    t.posted.length = 0;
    t.b.setInit({ ...t.init, me: null });
    expect(t.posted.map((m) => m.type)).toEqual(["init"]);
    expect(t.posted[0].me).toBeNull();
  });
});
