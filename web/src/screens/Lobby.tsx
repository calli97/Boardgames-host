import { useEffect, useState } from "react";
import { Card, Modal, swatch } from "../components";
import type { GameInfo, GameOption, OptionValues } from "../protocol";
import type { RoomApi } from "../useRoom";

const phaseText: Record<string, string> = {
  lobby: "Esperando que el admin elija un juego",
  installing: "Instalando el juego…",
  configuring: "Eligiendo asientos y opciones",
  playing: "Partida en curso",
  results: "Partida terminada",
};

export function Members({ r }: { r: RoomApi }) {
  const members = r.room?.members ?? [];
  return (
    <Card title={`En la sala (${members.filter((m) => m.online).length})`}>
      <ul className="members">
        {members.map((m) => (
          <li key={m.userId} className={m.online ? "" : "offline"}>
            <span className={"dot" + (m.online ? " on" : "")} aria-hidden />
            {m.name}
            {m.userId === r.you?.userId && <span className="muted"> (vos)</span>}
            {m.role === "admin" && <span className="tag">admin</span>}
            {m.role === "guest" && <span className="tag light">invitado</span>}
          </li>
        ))}
      </ul>
    </Card>
  );
}

export function Seats({ r }: { r: RoomApi }) {
  const room = r.room;
  const game = room?.game;
  if (!room || !game || !room.seats) return null;
  const seats = room.seats;
  const mine = seats.find((s) => s.userId === r.you?.userId);
  const editable = room.phase === "configuring";
  const colors = game.colors ?? [];
  const usedColors = new Set(seats.filter((s) => s.userId !== r.you?.userId).map((s) => s.color));
  const pickColor = (prefer?: string) => {
    if (prefer && !usedColors.has(prefer)) return prefer;
    return colors.find((c) => !usedColors.has(c));
  };
  const n = game.players.max;
  return (
    <Card title={`Asientos (${seats.length} de ${game.players.min}–${n})`}>
      <ol className="seats">
        {Array.from({ length: n }, (_, i) => {
          const s = seats.find((x) => x.seat === i);
          const isMine = s && s.userId === r.you?.userId;
          return (
            <li key={i} className={"seat" + (s ? " taken" : "") + (isMine ? " mine" : "")}>
              <span className="seat-n">{i + 1}</span>
              {s ? (
                <>
                  {s.color && <span className="swatch" style={{ background: swatch(s.color) }} title={s.color} />}
                  <span className="seat-name">{s.name}</span>
                  {isMine && editable && (
                    <button className="link" onClick={() => r.send({ t: "seat.leave" })}>Dejar</button>
                  )}
                </>
              ) : editable ? (
                <button className="secondary" onClick={() => r.send({ t: "seat.take", seat: i, color: pickColor(mine?.color) })}>
                  {mine ? "Cambiarme acá" : "Sentarme"}
                </button>
              ) : (
                <span className="muted">libre</span>
              )}
            </li>
          );
        })}
      </ol>
      {mine && editable && colors.length > 0 && (
        <div className="colors" role="radiogroup" aria-label="Tu color">
          {colors.map((c) => (
            <button
              key={c}
              role="radio"
              aria-checked={mine.color === c}
              aria-label={c}
              title={usedColors.has(c) ? `${c} (ocupado)` : c}
              disabled={usedColors.has(c)}
              className={"color" + (mine.color === c ? " on" : "")}
              style={{ background: swatch(c) }}
              onClick={() => r.send({ t: "seat.take", seat: mine.seat, color: c })}
            />
          ))}
        </div>
      )}
    </Card>
  );
}

function OptionsForm({ defs, values, editable, onChange }: { defs: GameOption[]; values: OptionValues; editable: boolean; onChange: (v: OptionValues) => void }) {
  if (defs.length === 0) return <p className="muted small">Este juego no tiene opciones.</p>;
  return (
    <div className="stack">
      {defs.map((o) => {
        const v = values[o.id] ?? o.default;
        switch (o.type) {
          case "bool":
            return (
              <label key={o.id} className="check">
                <input type="checkbox" checked={Boolean(v)} disabled={!editable} onChange={(e) => onChange({ [o.id]: e.target.checked })} />
                {o.label}
              </label>
            );
          case "int":
            return <IntOption key={o.id} o={o} value={Number(v)} editable={editable} onChange={(n) => onChange({ [o.id]: n })} />;
          case "choice":
            return (
              <label key={o.id}>
                {o.label}
                <select value={String(v)} disabled={!editable} onChange={(e) => onChange({ [o.id]: e.target.value })}>
                  {o.choices.map((c) => (
                    <option key={c.value} value={c.value}>{c.label}</option>
                  ))}
                </select>
              </label>
            );
        }
      })}
    </div>
  );
}

function IntOption({ o, value, editable, onChange }: { o: Extract<GameOption, { type: "int" }>; value: number; editable: boolean; onChange: (n: number) => void }) {
  const [text, setText] = useState(String(value));
  useEffect(() => setText(String(value)), [value]);
  const commit = () => {
    const n = Number(text);
    if (Number.isInteger(n) && (o.min === undefined || n >= o.min) && (o.max === undefined || n <= o.max)) {
      if (n !== value) onChange(n);
    } else setText(String(value));
  };
  return (
    <label>
      {o.label}
      {(o.min !== undefined || o.max !== undefined) && (
        <span className="muted small"> ({o.min ?? "…"} a {o.max ?? "…"})</span>
      )}
      <input type="number" inputMode="numeric" step={1} min={o.min} max={o.max} value={text} disabled={!editable}
        onChange={(e) => setText(e.target.value)} onBlur={commit} onKeyDown={(e) => e.key === "Enter" && commit()} />
    </label>
  );
}

export function GameSetup({ r }: { r: RoomApi }) {
  const room = r.room;
  const admin = r.you?.role === "admin";
  if (!room) return null;
  const g: GameInfo | undefined = room.game;
  return (
    <Card title="Juego" actions={<span className="muted small">{phaseText[room.phase]}</span>}>
      {admin && (room.phase === "lobby" || room.phase === "results") && <ChooseGame r={r} />}
      {room.phase === "installing" && (
        <div className="stack">
          <progress value={room.installProgress ?? 0} max={1} />
          <span className="muted small">{Math.round((room.installProgress ?? 0) * 100)}%</span>
        </div>
      )}
      {g && room.phase !== "installing" && (
        <div className="stack">
          <p>
            <b>{g.name}</b> <span className="muted">v{g.version}</span>
            {g.repo && <span className="muted small"> · {g.repo}</span>}
          </p>
          {g.description && <p className="muted">{g.description}</p>}
          {room.phase === "configuring" && (
            <OptionsForm defs={g.optionDefs ?? []} values={room.options ?? {}} editable={admin}
              onChange={(v) => r.send({ t: "admin.setOptions", options: v })} />
          )}
        </div>
      )}
      {admin && room.phase !== "lobby" && (
        <div className="row wrap">
          {room.phase === "configuring" && (
            <button
              disabled={!g || (room.seats?.length ?? 0) < g.players.min || (room.seats?.length ?? 0) > g.players.max}
              onClick={() => r.send({ t: "admin.start" })}
            >
              Empezar partida
            </button>
          )}
          <button className="danger" onClick={() => {
            if (room.phase !== "playing" || confirm("¿Cancelar la partida en curso? Se pierde.")) r.send({ t: "admin.abort" });
          }}>
            {room.phase === "installing" ? "Cancelar instalación" : room.phase === "results" ? "Volver al lobby" : "Cancelar partida"}
          </button>
        </div>
      )}
    </Card>
  );
}

function ChooseGame({ r }: { r: RoomApi }) {
  const [repo, setRepo] = useState(() => localStorage.getItem("bg.lastRepo") ?? "");
  const [tag, setTag] = useState("");
  const pending = r.notices.find((n) => n.code === "new_author");
  const choose = (confirmNewAuthor?: boolean) => {
    localStorage.setItem("bg.lastRepo", repo.trim());
    r.send({ t: "admin.chooseGame", repo: repo.trim(), ...(tag.trim() ? { tag: tag.trim() } : {}), ...(confirmNewAuthor ? { confirmNewAuthor } : {}) });
  };
  return (
    <>
      <form className="stack" onSubmit={(e) => { e.preventDefault(); if (repo.trim()) choose(); }}>
        <label>
          Repo de GitHub
          <input value={repo} onChange={(e) => setRepo(e.target.value)} placeholder="usuario/repo o https://github.com/usuario/repo" autoCapitalize="off" autoCorrect="off" spellCheck={false} />
        </label>
        <label>
          Versión <span className="muted small">(opcional: tag del release, p. ej. v1.0.0; vacío = la última)</span>
          <input value={tag} onChange={(e) => setTag(e.target.value)} placeholder="última" autoCapitalize="off" spellCheck={false} />
        </label>
        <button disabled={!repo.trim() || r.status !== "open"}>Elegir juego</button>
      </form>
      {pending && (
        <Modal title="Autor nuevo" onClose={() => r.dismiss(pending.id)}>
          <p>
            Es el primer juego de <b>{pending.author}</b> que se instala en este host. Las reglas del juego van a correr en
            esta máquina (aisladas) y su pantalla, en los navegadores de todos.
          </p>
          <p>Instalalo solo si confiás en quien lo publicó.</p>
          <div className="row end">
            <button className="secondary" onClick={() => r.dismiss(pending.id)}>Cancelar</button>
            <button onClick={() => { r.dismiss(pending.id); choose(true); }}>Confío, instalar</button>
          </div>
        </Modal>
      )}
    </>
  );
}
