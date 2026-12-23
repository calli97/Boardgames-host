import { useEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { api, ApiError, getMe, returnAs, type User } from "./api";
import { unreadCount } from "./chatlog";
import { loadChatMin, saveChatMin } from "./chatpref";
import { CopyButton, ErrorText, Modal, QR } from "./components";
import { forgetGuest, loadGuest, pauseGuest, saveGuest } from "./guest";
import { joinToken, navigate, returnCode, usePath } from "./router";
import { AdminPanel } from "./screens/Admin";
import { Chat } from "./screens/Chat";
import { GameView, Results } from "./screens/GameView";
import { Join } from "./screens/Join";
import { GameSetup, Members, Seats } from "./screens/Lobby";
import { SavedSeats } from "./screens/Saved";
import { Login } from "./screens/Login";
import { useShownStatus } from "./shown";
import { useRoom } from "./useRoom";

/** Vuelve como invitado con un código; si el código ya no sirve, lo olvida. */
async function comeBack(code: string): Promise<User> {
  try {
    const u = await returnAs(code);
    saveGuest({ id: u.id, name: u.displayName, code });
    return u;
  } catch (e) {
    if (e instanceof ApiError && e.status === 410) forgetGuest(code);
    throw e;
  }
}

/** Quién soy: la cookie; si no hay, el link /volver o el código guardado. */
async function whoAmI(): Promise<{ user: User | null; error?: string }> {
  const me = await getMe();
  if (me) return { user: me };
  const fromLink = returnCode(location.pathname);
  const saved = loadGuest();
  const code = fromLink ?? (saved?.auto ? saved.code : null);
  if (!code) return { user: null };
  try {
    return { user: await comeBack(code) };
  } catch (e) {
    return { user: null, error: e instanceof Error ? e.message : String(e) };
  }
}

export function App() {
  const path = usePath();
  const [me, setMe] = useState<User | null | undefined>(undefined);
  const [fatal, setFatal] = useState<string | null>(null);

  const [backError, setBackError] = useState<string | null>(null);

  const enter = () => {
    whoAmI().then(
      ({ user, error }) => {
        setBackError(error ?? null);
        setMe(user);
      },
      (e) => setFatal(String(e?.message ?? e)),
    );
  };
  useEffect(enter, []);

  // Un invitado sin código guardado en este navegador pide uno.
  useEffect(() => {
    if (me?.role !== "guest") return;
    const saved = loadGuest();
    if (saved?.id === me.id) {
      saveGuest({ id: me.id, name: me.displayName, code: saved.code });
      return;
    }
    api<{ code: string }>("POST", "/me/return-code").then(
      (r) => saveGuest({ id: me.id, name: me.displayName, code: r.code }),
      () => {}, // sigue con la cookie; se reintenta la próxima vez
    );
  }, [me]);

  const token = joinToken(path);
  const back = returnCode(path);
  useEffect(() => {
    // Ya logueado con un link de invitación: directo a la sala.
    if (me && (token || back)) navigate("/", true);
  }, [me, token, back]);

  if (fatal) return <main className="narrow"><p className="error">No se pudo hablar con el host: {fatal}</p></main>;
  if (me === undefined) return <main className="narrow"><p className="muted">Cargando…</p></main>;
  if (!me) {
    const onBack = async (code: string) => setMe(await comeBack(code));
    if (token) return <Join token={token} onJoin={(u) => { setMe(u); navigate("/", true); }} onLogin={() => navigate("/")} onBack={onBack} />;
    return <Login onLogin={setMe} onBack={onBack} backError={backError} />;
  }
  return <RoomPage me={me} onLoggedOut={enter} path={path} />;
}

function MyLink({ onClose }: { onClose: () => void }) {
  const g = loadGuest();
  const url = g ? `${location.origin}/volver/${g.code}` : null;
  return (
    <Modal title="Tu link para volver" onClose={onClose}>
      {url && g ? (
        <>
          <p>Este navegador ya te recuerda. Guardá este link por si entrás desde otro navegador o dispositivo: volvés como <b>{g.name}</b>, a tu misma partida.</p>
          <div className="row wrap">
            <code className="break">{url}</code>
            <CopyButton text={url} />
          </div>
          <QR text={url} />
          <p className="muted small">Es solo para vos: quien lo tenga entra con tu nombre.</p>
        </>
      ) : (
        <ErrorText error="No se pudo guardar tu código en este navegador. Pedile un link para volver al admin." />
      )}
      <button onClick={onClose}>Listo</button>
    </Modal>
  );
}

type Tab = "sala" | "partida" | "admin";

function RoomPage({ me, onLoggedOut, path }: { me: User; onLoggedOut: () => void; path: string }) {
  const r = useRoom(onLoggedOut);
  const phase = r.room?.phase;
  const shown = useShownStatus(r.match);
  const inGame = phase === "playing" || phase === "results";
  const isAdmin = me.role === "admin";
  const tab: Tab = path.startsWith("/admin") && isAdmin ? "admin" : path.startsWith("/partida") && inGame ? "partida" : "sala";

  // Al empezar una partida, todos van a la vista del juego.
  useEffect(() => {
    if (phase === "playing" && !path.startsWith("/admin")) navigate("/partida", true);
    if (!inGame && path.startsWith("/partida")) navigate("/", true);
  }, [phase]);

  // En la partida el chat se puede minimizar: queda un botón arriba con lo que falta leer.
  const [chatMin, setChatMin] = useState(loadChatMin);
  const [seen, setSeen] = useState(0);
  const chatSide = useRef<HTMLElement>(null);
  const chatVisible = tab === "sala" || (tab === "partida" && !chatMin);
  const lastChat = r.chat.at(-1)?.id ?? 0;
  const unread = chatVisible ? 0 : unreadCount(r.chat, seen);
  useEffect(() => {
    if (chatVisible && lastChat) setSeen(lastChat);
  }, [chatVisible, lastChat]);
  const minimizeChat = (min: boolean) => {
    flushSync(() => setChatMin(min));
    saveChatMin(min);
    // En el celular el chat va debajo del juego: al abrirlo, ir hasta ahí.
    if (!min) chatSide.current?.scrollIntoView({ block: "nearest" });
  };

  const [showLink, setShowLink] = useState(false);
  const go = (t: Tab) => navigate(t === "sala" ? "/" : "/" + t);

  return (
    <div className="app">
      <header className="top">
        <span className="brand small">BoardGames</span>
        <nav className="tabs">
          <button className={tab === "sala" ? "on" : ""} onClick={() => go("sala")}>Sala</button>
          {inGame && <button className={tab === "partida" ? "on" : ""} onClick={() => go("partida")}>Partida</button>}
          {isAdmin && <button className={tab === "admin" ? "on" : ""} onClick={() => go("admin")}>Admin</button>}
        </nav>
        {tab === "partida" && chatMin && (
          <button className="secondary chat-open" onClick={() => minimizeChat(false)}>
            Chat{unread > 0 && <span className="tag" aria-label={`${unread} sin leer`}>{unread}</span>}
          </button>
        )}
        <span className="who">
          {me.displayName}
          {me.role === "guest" && <button className="link" onClick={() => setShowLink(true)}>Mi link</button>}
          <button className="link" onClick={async () => { pauseGuest(); await api("POST", "/auth/logout").catch(() => {}); onLoggedOut(); navigate("/", true); }}>
            Salir
          </button>
        </span>
      </header>
      {r.status !== "open" && (
        <div className="banner warn" role="status">
          {r.status === "connecting" ? "Conectando con el host…" : `Sin conexión. Reintentando${r.retryIn ? ` en ${Math.ceil(r.retryIn / 1000)} s` : ""}…`}
        </div>
      )}
      {showLink && <MyLink onClose={() => setShowLink(false)} />}
      <div className="toasts" aria-live="assertive">
        {r.notices.filter((n) => n.code !== "new_author").map((n) => (
          <div key={n.id} className="toast" onClick={() => r.dismiss(n.id)}>{n.message}</div>
        ))}
      </div>
      <main className={tab === "partida" ? "content wide" : "content"}>
        {tab === "admin" && <AdminPanel me={me} />}
        {tab === "partida" && (
          <div className={chatMin ? "play solo" : "play"}>
            <div className="play-main">
              {phase === "results" && <Results r={r} status={shown.status} />}
              <GameView r={r} status={shown.status} onShown={shown.onShown} />
            </div>
            {!chatMin && <aside className="play-side" ref={chatSide}><Chat r={r} onMinimize={() => minimizeChat(true)} /></aside>}
          </div>
        )}
        {tab === "sala" && (
          <div className="grid">
            <div className="col">
              <GameSetup r={r} />
              {phase === "configuring" && r.room?.saved ? <SavedSeats r={r} saved={r.room.saved} /> : <Seats r={r} />}
              {inGame && <button onClick={() => go("partida")}>Ver la partida</button>}
            </div>
            <div className="col">
              <Members r={r} />
              <Chat r={r} />
            </div>
          </div>
        )}
      </main>
    </div>
  );
}
