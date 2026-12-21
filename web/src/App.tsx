import { useEffect, useState } from "react";
import { api, getMe, type User } from "./api";
import { joinToken, navigate, usePath } from "./router";
import { AdminPanel } from "./screens/Admin";
import { Chat } from "./screens/Chat";
import { GameView, Results } from "./screens/GameView";
import { Join } from "./screens/Join";
import { GameSetup, Members, Seats } from "./screens/Lobby";
import { Login } from "./screens/Login";
import { useRoom } from "./useRoom";

export function App() {
  const path = usePath();
  const [me, setMe] = useState<User | null | undefined>(undefined);
  const [fatal, setFatal] = useState<string | null>(null);

  useEffect(() => {
    getMe().then(setMe, (e) => setFatal(String(e?.message ?? e)));
  }, []);

  const token = joinToken(path);
  useEffect(() => {
    // Ya logueado con un link de invitación: directo a la sala.
    if (me && token) navigate("/", true);
  }, [me, token]);

  if (fatal) return <main className="narrow"><p className="error">No se pudo hablar con el host: {fatal}</p></main>;
  if (me === undefined) return <main className="narrow"><p className="muted">Cargando…</p></main>;
  if (!me) {
    if (token) return <Join token={token} onJoin={(u) => { setMe(u); navigate("/", true); }} onLogin={() => navigate("/")} />;
    return <Login onLogin={setMe} />;
  }
  return <RoomPage me={me} onLoggedOut={() => setMe(null)} path={path} />;
}

type Tab = "sala" | "partida" | "admin";

function RoomPage({ me, onLoggedOut, path }: { me: User; onLoggedOut: () => void; path: string }) {
  const r = useRoom(onLoggedOut);
  const phase = r.room?.phase;
  const inGame = phase === "playing" || phase === "results";
  const isAdmin = me.role === "admin";
  const tab: Tab = path.startsWith("/admin") && isAdmin ? "admin" : path.startsWith("/partida") && inGame ? "partida" : "sala";

  // Al empezar una partida, todos van a la vista del juego.
  useEffect(() => {
    if (phase === "playing" && !path.startsWith("/admin")) navigate("/partida", true);
    if (!inGame && path.startsWith("/partida")) navigate("/", true);
  }, [phase]);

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
        <span className="who">
          {me.displayName}
          <button className="link" onClick={async () => { await api("POST", "/auth/logout").catch(() => {}); onLoggedOut(); navigate("/", true); }}>
            Salir
          </button>
        </span>
      </header>
      {r.status !== "open" && (
        <div className="banner warn" role="status">
          {r.status === "connecting" ? "Conectando con el host…" : `Sin conexión. Reintentando${r.retryIn ? ` en ${Math.ceil(r.retryIn / 1000)} s` : ""}…`}
        </div>
      )}
      <div className="toasts" aria-live="assertive">
        {r.notices.filter((n) => n.code !== "new_author").map((n) => (
          <div key={n.id} className="toast" onClick={() => r.dismiss(n.id)}>{n.message}</div>
        ))}
      </div>
      <main className="content">
        {tab === "admin" && <AdminPanel me={me} />}
        {tab === "partida" && (
          <div className="play">
            <div className="play-main">
              {phase === "results" && <Results r={r} />}
              <GameView r={r} />
            </div>
            <aside className="play-side"><Chat r={r} /></aside>
          </div>
        )}
        {tab === "sala" && (
          <div className="grid">
            <div className="col">
              <GameSetup r={r} />
              <Seats r={r} />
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
