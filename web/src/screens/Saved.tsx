import { useCallback, useEffect, useState } from "react";
import { api } from "../api";
import { Card, ErrorText, Modal, swatch } from "../components";
import type { Player, SavedMatch } from "../protocol";
import { namesText } from "../saved";
import type { RoomApi } from "../useRoom";
import { fmtDate } from "../util";

const Dot = ({ p }: { p: Player }) => (p.color ? <span className="swatch" style={{ background: swatch(p.color) }} title={p.color} /> : null);

function details(m: SavedMatch): string {
  return [`${m.seq} ${m.seq === 1 ? "jugada" : "jugadas"}`, m.label, `v${m.version}`].filter(Boolean).join(" · ");
}

/** Las partidas sin terminar del juego elegido, para cargar una en vez de empezar de cero. */
export function SavedMatches({ r, repo }: { r: RoomApi; repo: string }) {
  const [list, setList] = useState<SavedMatch[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const load = useCallback(() => {
    api<{ matches: SavedMatch[] }>("GET", `/admin/matches?game=${encodeURIComponent(repo)}`).then(
      (d) => setList(d.matches),
      (e) => setError("No se pudieron cargar las partidas guardadas: " + (e instanceof Error ? e.message : String(e))),
    );
  }, [repo]);
  useEffect(load, [load]);

  const remove = async (m: SavedMatch) => {
    if (!confirm(`¿Borrar la partida de ${namesText(m.players.map((p) => p.name))} (${fmtDate(m.updatedAt)})? No se puede recuperar.`)) return;
    setError(null);
    try {
      await api("DELETE", `/admin/matches/${m.id}`);
    } catch (e) {
      setError("No se pudo borrar: " + (e instanceof Error ? e.message : String(e)));
    }
    load();
  };

  if (!error && !list?.length) return null;
  return (
    <div className="stack">
      <h3>Partidas guardadas{list ? ` (${list.length})` : ""}</h3>
      <ErrorText error={error} />
      <ul className="saved-list">
        {(list ?? []).map((m) => {
          const names = namesText(m.players.map((p) => p.name));
          return (
            <li key={m.id} className="saved-item">
              <div className="game-info">
                <b>{names}</b>
                <span className="muted small">Jugada el {fmtDate(m.updatedAt)} · {details(m)}</span>
              </div>
              <button disabled={r.status !== "open"} aria-label={`Cargar la partida de ${names}`} onClick={() => r.send({ t: "admin.loadMatch", id: m.id })}>
                Cargar
              </button>
              <button className="link danger" aria-label={`Borrar la partida de ${names}`} onClick={() => remove(m)}>Borrar</button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

/** Aviso antes de borrar o actualizar un juego que tiene partidas sin terminar. */
export function LoseMatches({ action, verb, matches, live, onConfirm, onClose }: {
  action: string; // "Si actualizás X a v2"
  verb: string; // "Actualizar y borrar"
  matches: SavedMatch[];
  live?: number;
  onConfirm: () => void;
  onClose: () => void;
}) {
  const one = matches.length === 1;
  return (
    <Modal title={one ? "Vas a perder una partida guardada" : `Vas a perder ${matches.length} partidas guardadas`} onClose={onClose}>
      <p>{action}, {one ? "esta partida se borra" : "estas partidas se borran"} y no se {one ? "puede" : "pueden"} recuperar:</p>
      <ul className="saved-list lose-list">
        {matches.map((m) => (
          <li key={m.id} className="saved-item">
            <div className="game-info">
              <b>{namesText(m.players.map((p) => p.name))}</b>
              <span className="muted small">Jugada el {fmtDate(m.updatedAt)} · {details(m)}</span>
              {m.id === live && <span className="error small">Se está jugando ahora: se corta para todos.</span>}
            </div>
          </li>
        ))}
      </ul>
      <div className="row end wrap">
        <button className="secondary" autoFocus onClick={onClose}>Cancelar</button>
        <button className="danger" onClick={onConfirm}>{verb} {one ? "la partida" : "las partidas"}</button>
      </div>
    </Modal>
  );
}

export function SavedSummary({ saved }: { saved: SavedMatch }) {
  return (
    <div>
      <h3>Partida guardada</h3>
      <p>{namesText(saved.players.map((p) => p.name))}</p>
      <p className="muted small">Jugada el {fmtDate(saved.updatedAt)} · {details(saved)}</p>
    </div>
  );
}

/** Los lugares de la partida guardada. El admin puede poner a cualquiera en cualquiera. */
export function SavedSeats({ r, saved }: { r: RoomApi; saved: SavedMatch }) {
  const admin = r.you?.role === "admin";
  const seats = r.room?.seats ?? [];
  const members = r.room?.members ?? [];
  const seatOf = (userId: string) => seats.find((s) => s.userId === userId);
  return (
    <Card title={`Lugares (${seats.length} de ${saved.players.length})`}>
      <p className="muted small">
        {admin
          ? "Quien entra con el mismo nombre va solo a su lugar. Podés cambiar a cualquiera."
          : "Si entraste con el mismo nombre, ya estás en tu lugar. Si no, te lo asigna el admin."}
      </p>
      <ol className="places">
        {saved.players.map((p) => {
          const s = seats.find((x) => x.seat === p.seat);
          const online = s && members.some((m) => m.userId === s.userId && m.online);
          return (
            <li key={p.seat} className={"place" + (s ? " taken" : "")}>
              <span className="seat-n">{p.seat + 1}</span>
              <span className="was"><Dot p={p} /><span className="muted small">Jugaba</span> {p.name}</span>
              {p.left ? (
                <span className="now muted">salió de la partida</span>
              ) : admin ? (
                <select className="now" aria-label={`Quién juega en el lugar de ${p.name}`} value={s?.userId ?? ""}
                  onChange={(e) => r.send({ t: "admin.assignSeat", seat: p.seat, ...(e.target.value ? { userId: e.target.value } : {}) })}>
                  <option value="">Libre</option>
                  {members.map((m) => {
                    const at = seatOf(m.userId);
                    return (
                      <option key={m.userId} value={m.userId}>
                        {m.name}{!m.online ? " (desconectado)" : at && at.seat !== p.seat ? ` (lugar ${at.seat + 1})` : ""}
                      </option>
                    );
                  })}
                </select>
              ) : (
                <span className="now">
                  {s ? <b>{s.name}{s.userId === r.you?.userId ? " (vos)" : ""}</b> : <span className="muted">libre</span>}
                  {s && !online && <span className="muted small"> desconectado</span>}
                </span>
              )}
            </li>
          );
        })}
      </ol>
    </Card>
  );
}
