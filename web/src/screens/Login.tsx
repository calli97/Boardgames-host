import { useState } from "react";
import { api, type User } from "../api";
import { ErrorText } from "../components";
import { Back } from "./Back";

export function Login({ onLogin, onBack, backError }: { onLogin: (u: User) => void; onBack: (code: string) => Promise<void>; backError: string | null }) {
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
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
            const r = await api<{ user: User }>("POST", "/auth/login", { username, password });
            onLogin(r.user);
          } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
          } finally {
            setBusy(false);
          }
        }}
      >
        <h2>Entrar</h2>
        <label>
          Usuario
          <input autoFocus autoComplete="username" value={username} onChange={(e) => setUsername(e.target.value)} required />
        </label>
        <label>
          Contraseña
          <input type="password" autoComplete="current-password" value={password} onChange={(e) => setPassword(e.target.value)} required />
        </label>
        <ErrorText error={error} />
        <button disabled={busy}>{busy ? "Entrando…" : "Entrar"}</button>
        <p className="muted small">¿Te pasaron un link de invitación? Abrilo directo: te deja entrar con un apodo.</p>
      </form>
      <Back onBack={onBack} error={backError} />
    </main>
  );
}
