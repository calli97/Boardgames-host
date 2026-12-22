import { useCallback, useEffect, useState } from "react";
import { api, type CreatedInvite, type InstalledGame, type Invite, type NetInfo, type UpdateInfo, type User } from "../api";
import { Card, CopyButton, ErrorText, QR } from "../components";
import { gameKey } from "../games";
import type { SavedMatch } from "../protocol";
import { deleteMatchesQuery } from "../saved";
import { fmtDate } from "../util";
import { LoseMatches } from "./Saved";

function useLoad<T>(path: string, pick: (d: any) => T, every?: number) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const reload = useCallback(async () => {
    try {
      setData(pick(await api("GET", path)));
      setError(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }, [path]);
  useEffect(() => {
    reload();
    if (!every) return;
    const t = setInterval(reload, every);
    return () => clearInterval(t);
  }, [reload, every]);
  return { data, error, reload, setError };
}

const statusText: Record<string, string> = { alcanzable: "✔ alcanzable", "no-alcanzable": "✘ no alcanzable", "sin-probar": "? sin probar" };

/** La URL pública que anda (relay o IP alcanzable), si hay. */
export function publicURL(n: NetInfo): string | null {
  if (n.https?.state === "ok" && n.https.url) return n.https.url;
  if (n.relay?.connected && n.relay.url) return n.relay.url;
  for (const e of [n.ipv4, n.ipv6]) if (e && e.status === "alcanzable") return e.url;
  return null;
}

/** El link para pasarle a los amigos: la URL pública que ande, o la local. */
export function bestURL(n: NetInfo): string | null {
  const p = publicURL(n);
  if (p) return p;
  return n.ipv4?.url ?? n.ipv6?.url ?? n.local[0] ?? null;
}

export function NetInfoBanner() {
  const { data: n, error } = useLoad<NetInfo>("/netinfo", (d) => d, 15000);
  if (error) return <Card title="Dirección del host"><ErrorText error={error} /></Card>;
  if (!n) return null;
  const url = bestURL(n);
  return (
    <Card title="Dirección del host">
      {n.pending && <p className="muted">Revisando la red…</p>}
      {n.disabled && <p className="muted">El chequeo de red está apagado (--no-netcheck).</p>}
      <div className="netinfo">
        <div className="stack">
          {n.https && (
            <div className="endpoint">
              {n.https.state === "ok" && n.https.url ? (
                <>
                  <code>{n.https.url}</code> <span className="st alcanzable">🔒 HTTPS</span>
                  <CopyButton text={n.https.url} />
                  {n.https.notAfter && <p className="muted small">Certificado hasta {fmtDate(n.https.notAfter)} (se renueva solo).</p>}
                </>
              ) : n.https.state === "no-disponible" ? (
                <p className="muted small">HTTPS no disponible: {n.https.error}</p>
              ) : n.https.state === "error" ? (
                <p className="hint">HTTPS: no salió el certificado ({n.https.error}). Se sigue por HTTP y se reintenta solo.</p>
              ) : (
                <p className="muted small">HTTPS: obteniendo el certificado…</p>
              )}
            </div>
          )}
          {n.relay && (
            <div className="endpoint">
              {n.relay.connected && n.relay.url ? (
                <>
                  <code>{n.relay.url}</code> <span className="st alcanzable">✔ por el relay</span>
                  <CopyButton text={n.relay.url} />
                </>
              ) : (
                <>
                  <code>{n.relay.addr}</code>{" "}
                  <span className="st no-alcanzable">{n.relay.error ? "✘ relay: " + n.relay.error : "conectando con el relay…"}</span>
                </>
              )}
            </div>
          )}
          {[n.ipv4, n.ipv6].map((e, i) =>
            e ? (
              <div key={i} className="endpoint">
                <code>{e.url}</code> <span className={"st " + e.status}>{statusText[e.status] ?? e.status}</span>
                <CopyButton text={e.url} />
                {e.error && <p className="muted small">{e.error}</p>}
              </div>
            ) : null,
          )}
          {n.local.length > 0 && (
            <p className="muted small">En tu red: {n.local.map((u) => <code key={u}>{u} </code>)}</p>
          )}
          {n.suggestion && <p className="hint">{n.suggestion}</p>}
          <p className="muted small">Para que alguien entre, mandale una invitación (abajo).</p>
        </div>
        {url && <QR text={url} />}
      </div>
    </Card>
  );
}

export function Invites() {
  const { data, error, reload, setError } = useLoad<Invite[]>("/admin/invites", (d) => d.invites);
  const [created, setCreated] = useState<CreatedInvite | null>(null);
  const { data: net } = useLoad<NetInfo>("/netinfo", (d) => d);
  // Si el admin entra por la red local, el link de afuera es el del relay o la IP pública.
  const outside = net && created ? publicURL(net) : null;
  const outsideURL = outside && created && !created.url.startsWith(outside) ? outside.replace(/\/$/, "") + created.path : null;
  const [hours, setHours] = useState(24);
  const [uses, setUses] = useState(5);
  return (
    <Card title="Invitaciones">
      <form
        className="row wrap"
        onSubmit={async (e) => {
          e.preventDefault();
          try {
            setCreated(await api<CreatedInvite>("POST", "/admin/invites", { ttlHours: hours, maxUses: uses }));
            reload();
          } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
          }
        }}
      >
        <label className="inline">
          Dura
          <select value={hours} onChange={(e) => setHours(Number(e.target.value))}>
            <option value={2}>2 horas</option>
            <option value={24}>1 día</option>
            <option value={168}>1 semana</option>
          </select>
        </label>
        <label className="inline">
          Usos
          <input type="number" min={1} max={100} value={uses} onChange={(e) => setUses(Math.max(1, Number(e.target.value) || 1))} />
        </label>
        <button>Crear link</button>
      </form>
      {created && (
        <div className="invite-new">
          <p>
            Link nuevo (se muestra <b>una sola vez</b>):
          </p>
          <div className="row wrap">
            <code className="break">{created.url}</code>
            <CopyButton text={created.url} />
          </div>
          {outsideURL && (
            <>
              <p className="small">Para quien entra desde afuera:</p>
              <div className="row wrap">
                <code className="break">{outsideURL}</code>
                <CopyButton text={outsideURL} />
              </div>
            </>
          )}
          <QR text={outsideURL ?? created.url} />
          <p className="muted small">Vence {fmtDate(created.invite.expiresAt)} · {created.invite.maxUses} usos.</p>
        </div>
      )}
      <ErrorText error={error} />
      {data && data.length > 0 && (
        <table className="list">
          <thead>
            <tr><th>Creada</th><th>Vence</th><th>Usos</th><th /></tr>
          </thead>
          <tbody>
            {data.map((i) => (
              <tr key={i.id} className={i.usable ? "" : "muted"}>
                <td>{fmtDate(i.createdAt)}</td>
                <td>{fmtDate(i.expiresAt)}</td>
                <td>{i.uses}/{i.maxUses}</td>
                <td>
                  {i.usable && (
                    <button className="link danger" onClick={async () => {
                      await api("DELETE", "/admin/invites/" + encodeURIComponent(i.id)).catch((e) => setError(e.message));
                      reload();
                    }}>Revocar</button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Card>
  );
}

const roleText: Record<string, string> = { admin: "admin", player: "jugador", guest: "invitado" };

export function Users({ me }: { me: User }) {
  const { data, error, reload, setError } = useLoad<User[]>("/admin/users", (d) => d.users);
  const { data: net } = useLoad<NetInfo>("/netinfo", (d) => d);
  const [back, setBack] = useState<{ name: string; url: string } | null>(null);
  const [nu, setNu] = useState({ username: "", password: "", role: "player" });
  const act = async (fn: () => Promise<unknown>) => {
    try {
      await fn();
      setError(null);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
    reload();
  };
  return (
    <Card title="Usuarios">
      <ErrorText error={error} />
      {data && (
        <table className="list">
          <thead>
            <tr><th>Nombre</th><th>Rol</th><th /></tr>
          </thead>
          <tbody>
            {data.map((u) => (
              <tr key={u.id} className={u.disabled ? "muted" : ""}>
                <td>
                  {u.displayName}
                  {u.role !== "guest" && u.username !== u.displayName && <span className="muted small"> ({u.username})</span>}
                  {u.disabled && <span className="tag light">bloqueado</span>}
                </td>
                <td>
                  <select value={u.role} disabled={u.id === me.id}
                    onChange={(e) => act(() => api("PATCH", `/admin/users/${u.id}`, { role: e.target.value }))}>
                    {Object.entries(roleText).map(([v, t]) => <option key={v} value={v}>{t}</option>)}
                  </select>
                </td>
                <td className="actions">
                  {u.id !== me.id && (
                    <>
                      {u.role === "guest" && !u.disabled && (
                        <button className="link" onClick={() => act(async () => {
                          const r = await api<{ path: string }>("POST", `/admin/users/${u.id}/return-code`);
                          setBack({ name: u.displayName, url: ((net && publicURL(net)) ?? location.origin).replace(/\/$/, "") + r.path });
                        })}>Link para volver</button>
                      )}
                      <button className="link" onClick={() => act(() => api("PATCH", `/admin/users/${u.id}`, { disabled: !u.disabled }))}>
                        {u.disabled ? "Desbloquear" : "Bloquear"}
                      </button>
                      <button className="link danger" onClick={() => {
                        if (confirm(`¿Borrar a ${u.displayName}?`)) act(() => api("DELETE", `/admin/users/${u.id}`));
                      }}>Borrar</button>
                    </>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {back && (
        <div className="invite-new">
          <p>Link para que <b>{back.name}</b> vuelva con su mismo nombre (se muestra <b>una sola vez</b>):</p>
          <div className="row wrap">
            <code className="break">{back.url}</code>
            <CopyButton text={back.url} />
          </div>
          <QR text={back.url} />
        </div>
      )}
      <details>
        <summary>Crear usuario con contraseña</summary>
        <form className="stack" onSubmit={(e) => {
          e.preventDefault();
          act(async () => {
            await api("POST", "/admin/users", nu);
            setNu({ username: "", password: "", role: "player" });
          });
        }}>
          <label>Usuario<input value={nu.username} onChange={(e) => setNu({ ...nu, username: e.target.value })} autoCapitalize="off" required /></label>
          <label>Contraseña<input type="password" autoComplete="new-password" value={nu.password} onChange={(e) => setNu({ ...nu, password: e.target.value })} required /></label>
          <label>Rol
            <select value={nu.role} onChange={(e) => setNu({ ...nu, role: e.target.value })}>
              <option value="player">jugador</option>
              <option value="admin">admin</option>
            </select>
          </label>
          <button>Crear</button>
        </form>
      </details>
    </Card>
  );
}

const errText = (e: unknown) => (e instanceof Error ? e.message : String(e));

/** Lo que se perdería ahora mismo: se vuelve a pedir la lista por si hubo partidas nuevas. */
async function atRisk(affected: (g: InstalledGame) => boolean): Promise<{ matches: SavedMatch[]; live?: number }> {
  const { games } = await api<{ games: InstalledGame[] }>("GET", "/admin/games");
  const hit = games.filter(affected);
  return { matches: hit.flatMap((g) => g.matches), live: hit.find((g) => g.live)?.live };
}

/** Busca si el juego tiene una versión nueva y ofrece instalarla en lugar de la que está. */
function GameUpdate({ game, onDone }: { game: InstalledGame; onDone: () => void }) {
  const [info, setInfo] = useState<UpdateInfo | null>(null);
  const [busy, setBusy] = useState<"" | "check" | "update">("");
  const [error, setError] = useState<string | null>(null);
  const [risk, setRisk] = useState<{ matches: SavedMatch[]; live?: number } | null>(null);
  const run = async (what: "check" | "update", lose: SavedMatch[] = []) => {
    setBusy(what);
    setError(null);
    setRisk(null);
    try {
      if (what === "update" && !lose.length) {
        const r = await atRisk((g) => gameKey(g) === gameKey(game));
        if (r.matches.length) return setRisk(r);
      }
      setInfo(await api<UpdateInfo>("POST", `/admin/games/${game.id}/${what}${deleteMatchesQuery(lose)}`));
    } catch (e) {
      setError(errText(e));
    } finally {
      setBusy("");
      if (what === "update") onDone();
    }
  };
  return (
    <div className="stack">
      {info?.available ? (
        <button disabled={!!busy} onClick={() => run("update")}>{busy === "update" ? "Instalando…" : `Instalar ${info.latest}`}</button>
      ) : (
        <button className="secondary" disabled={!!busy} onClick={() => run("check")}>{busy === "check" ? "Buscando…" : "Buscar versión nueva"}</button>
      )}
      {info && !info.available && !busy && <span className="muted small">Tenés la última ({info.current}).</span>}
      <ErrorText error={error} />
      {risk && (
        <LoseMatches action={`Si actualizás ${game.name || game.repo} a ${info?.latest}`} verb="Actualizar y borrar" {...risk}
          onConfirm={() => run("update", risk.matches)} onClose={() => setRisk(null)} />
      )}
    </div>
  );
}

export function HostVersion() {
  const [info, setInfo] = useState<UpdateInfo | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  return (
    <Card title="Versión del host">
      <button className="secondary" disabled={busy} onClick={async () => {
        setBusy(true);
        setError(null);
        try {
          setInfo(await api<UpdateInfo>("POST", "/admin/host/check"));
        } catch (e) {
          setError(e instanceof Error ? e.message : String(e));
        } finally {
          setBusy(false);
        }
      }}>{busy ? "Buscando…" : "Buscar versión nueva"}</button>
      <ErrorText error={error} />
      {info && (info.available
        ? <p className="hint">Hay una versión nueva: {info.latest} (tenés {info.current}). En la terminal del host corré <code>bgh update</code>.</p>
        : <p className="muted small">Tenés {info.current}. El último release es {info.latest}.</p>)}
    </Card>
  );
}

export function Games() {
  const { data, error, reload, setError } = useLoad<InstalledGame[]>("/admin/games", (d) => d.games);
  const [risk, setRisk] = useState<{ game: InstalledGame; matches: SavedMatch[]; live?: number } | null>(null);
  const label = (g: InstalledGame) => `${g.name || g.repo} ${g.version}`;
  const remove = async (g: InstalledGame, lose: SavedMatch[] = []) => {
    setRisk(null);
    let failed: string | null = null;
    try {
      if (!lose.length) {
        const r = await atRisk((x) => x.id === g.id);
        if (r.matches.length) return setRisk({ game: g, ...r });
        if (!confirm(`¿Borrar ${label(g)}?` + (g.inUse ? " Está elegido en la Sala: vuelve al inicio." : ""))) return;
      }
      await api("DELETE", `/admin/games/${g.id}${deleteMatchesQuery(lose)}`);
    } catch (e) {
      failed = errText(e);
    }
    await reload();
    if (failed) setError(failed);
  };
  return (
    <Card title="Juegos instalados">
      <ErrorText error={error} />
      {data && data.length === 0 && <p className="muted">Todavía no hay juegos. Elegí uno en la pestaña Sala.</p>}
      {data && data.length > 0 && (
        <table className="list">
          <thead>
            <tr><th>Juego</th><th>Versión</th><th /></tr>
          </thead>
          <tbody>
            {data.map((g, i) => (
              <tr key={g.id}>
                <td>{g.name || g.repo}<div className="muted small">{g.owner}/{g.repo} · {fmtDate(g.installedAt)}</div></td>
                <td title={"SHA-256 " + g.sha256}>
                  {g.version}
                  {g.matches.length > 0 && <div className="muted small">{g.matches.length === 1 ? "1 partida" : `${g.matches.length} partidas`} sin terminar</div>}
                </td>
                <td className="actions">
                  {/* Un botón por juego, en la versión instalada más reciente. */}
                  {data.findIndex((x) => x.owner === g.owner && x.repo === g.repo) === i && <GameUpdate game={g} onDone={reload} />}
                  {g.inUse && <span className="muted small">en uso</span>}
                  <button className="link danger" aria-label={`Borrar ${label(g)}`} onClick={() => remove(g)}>Borrar</button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {risk && (
        <LoseMatches action={`Si borrás ${label(risk.game)}`} verb="Borrar el juego y" matches={risk.matches} live={risk.live}
          onConfirm={() => remove(risk.game, risk.matches)} onClose={() => setRisk(null)} />
      )}
    </Card>
  );
}

export function AdminPanel({ me }: { me: User }) {
  return (
    <div className="grid">
      <div className="col">
        <NetInfoBanner />
        <Invites />
      </div>
      <div className="col">
        <Users me={me} />
        <Games />
        <HostVersion />
      </div>
    </div>
  );
}
