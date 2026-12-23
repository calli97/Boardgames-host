import { useEffect, useMemo, useRef, useState } from "react";
import { GameBridge } from "../bridge";
import { swatch } from "../components";
import type { GameStatus, Player } from "../protocol";
import type { RoomApi } from "../useRoom";

/**
 * La UI del juego en un iframe sandbox (solo allow-scripts: origen opaco, sin
 * cookies ni acceso a la API). Habla con el host por GameBridge.
 */
export function GameView({ r, status: st, onShown }: { r: RoomApi; status: GameStatus | undefined; onShown: (seq: number | null) => void }) {
  const room = r.room;
  const game = room?.game;
  const frame = useRef<HTMLIFrameElement>(null);
  const [height, setHeight] = useState<number | null>(null);
  const [loaded, setLoaded] = useState(false);

  const bridge = useMemo(
    () =>
      new GameBridge({
        frame: () => frame.current?.contentWindow ?? null,
        sendMove: (moveId, move) => r.send({ t: "match.move", moveId, move }),
        onResize: (h) => setHeight(Math.max(120, h)),
        onReady: () => setLoaded(true),
        onShown,
      }),
    [], // r.send y onShown son estables
  );

  // Sin el juego a la vista no hay a quién esperar.
  useEffect(() => () => onShown(null), [onShown]);

  const { onMoveResult } = r;
  useEffect(() => {
    window.addEventListener("message", bridge.handleEvent);
    const off = onMoveResult((id, ok, err) => bridge.moveResult(id, ok, err));
    return () => {
      window.removeEventListener("message", bridge.handleEvent);
      off();
    };
  }, [bridge, onMoveResult]);

  const players: Player[] = useMemo(
    // Sin `left`: el juego ya lo sabe por su vista, y otro init lo haría empezar de nuevo.
    () => (room?.seats ?? []).map(({ userId: _u, left: _l, ...p }) => p),
    [room?.seats],
  );

  useEffect(() => {
    if (!game || !r.match) return;
    bridge.setInit({
      gameId: game.id,
      gameVersion: game.version,
      me: r.match.me,
      players,
      options: room?.options ?? {},
      locale: navigator.language || "es-AR",
    });
  }, [bridge, game, r.match?.me, players, room?.options]);

  useEffect(() => {
    if (r.match) bridge.setState(r.match.view, r.match.status, r.match.seq);
  }, [bridge, r.match]);

  if (!game) return null;
  if (!game.clientUrl) return <p className="card">Este juego no tiene pantalla para mostrar.</p>;
  const active = st?.phase === "playing" ? st.activePlayers : [];
  const me = r.match?.me ?? null;
  const online = new Set((room?.members ?? []).filter((m) => m.online).map((m) => m.userId));
  const canRemove = r.you?.role === "admin" && room?.canRemove === true && st?.phase === "playing";
  const remove = (p: Player) => {
    if (confirm(`¿Sacar a ${p.name} de la partida? El juego sigue sin esa persona, y no se puede deshacer.`)) r.send({ t: "admin.removePlayer", playerId: p.id });
  };

  return (
    <div className="game">
      <div className="game-bar">
        <ul className="turns">
          {(room?.seats ?? []).map((p) => (
            <li key={p.id} className={active.includes(p.id) ? "active" : p.left ? "left" : ""}>
              {p.color && <span className="swatch" style={{ background: swatch(p.color) }} />}
              {p.name}
              {p.id === me && <span className="muted"> (vos)</span>}
              {p.left && <span className="muted"> (salió)</span>}
              {!p.left && !online.has(p.userId) && (
                <>
                  <span className="muted"> (desconectado)</span>
                  {canRemove && <button className="link danger" disabled={r.status !== "open"} aria-label={`Sacar a ${p.name} de la partida`} onClick={() => remove(p)}>Sacar</button>}
                </>
              )}
            </li>
          ))}
        </ul>
        <span className="muted small">
          {st?.label ?? ""}
          {me === null && " · mirando"}
          {me !== null && active.includes(me) && " · ¡te toca!"}
        </span>
      </div>
      {!loaded && <p className="muted small">Cargando el juego…</p>}
      <iframe
        ref={frame}
        key={game.clientUrl}
        className="game-frame"
        title={game.name}
        src={game.clientUrl}
        sandbox="allow-scripts"
        referrerPolicy="no-referrer"
        allow="fullscreen"
        style={height ? { height } : undefined}
      />
    </div>
  );
}

export function Results({ r, status: st }: { r: RoomApi; status: GameStatus | undefined }) {
  const seats = r.room?.seats ?? [];
  if (!st || st.phase !== "over") return null;
  const name = (id: string) => seats.find((s) => s.id === id)?.name ?? id;
  return (
    <section className="card results">
      <h2>Resultado</h2>
      {st.label && <p>{st.label}</p>}
      <ol>
        {st.ranking.map((group, i) => (
          <li key={i} className={i === 0 ? "winner" : ""}>
            {i === 0 ? "🏆 " : `${i + 1}º `}
            {group.map(name).join(" y ")}
            {st.scores && <span className="muted"> — {group.map((id) => st.scores?.[id] ?? 0).join(" / ")} pts</span>}
          </li>
        ))}
      </ol>
    </section>
  );
}
