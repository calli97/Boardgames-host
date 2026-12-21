import { useState } from "react";
import { api, type User } from "../api";
import { ErrorText } from "../components";

export function Join({ token, onJoin, onLogin }: { token: string; onJoin: (u: User) => void; onLogin: () => void }) {
  const [nickname, setNickname] = useState(() => localStorage.getItem("bg.nickname") ?? "");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  return (
    <main className="narrow">
      <h1 className="brand">BoardGames</h1>
      <form
        className="card stack"
        onSubmit={async (e) => {
          e.preventDefault();
          setBusy(true);
          setError(null);
          try {
            const r = await api<{ user: User }>("POST", "/join/" + encodeURIComponent(token), { nickname: nickname.trim() });
            localStorage.setItem("bg.nickname", nickname.trim());
            onJoin(r.user);
          } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
          } finally {
            setBusy(false);
          }
        }}
      >
        <h2>Te invitaron a jugar</h2>
        <label>
          ¿Cómo te llamamos?
          <input autoFocus maxLength={24} minLength={2} value={nickname} onChange={(e) => setNickname(e.target.value)} placeholder="Tu apodo" required />
        </label>
        <ErrorText error={error} />
        <button disabled={busy || !nickname.trim()}>{busy ? "Entrando…" : "Entrar a la sala"}</button>
        <button type="button" className="link" onClick={onLogin}>Tengo usuario y contraseña</button>
      </form>
    </main>
  );
}
