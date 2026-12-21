import { useState } from "react";
import { ErrorText } from "../components";
import { loadGuest, parseCode } from "../guest";

/** Para invitados que ya entraron antes: volver con el mismo nombre. */
export function Back({ onBack, error: initial = null }: { onBack: (code: string) => Promise<void>; error?: string | null }) {
  const [saved] = useState(() => loadGuest());
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | null>(initial);
  const [busy, setBusy] = useState(false);
  const go = async (c: string) => {
    setBusy(true);
    setError(null);
    try {
      await onBack(c);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
      setBusy(false);
    }
  };
  return (
    <section className="card stack">
      <h2>¿Ya habías entrado?</h2>
      {saved && <button type="button" disabled={busy} onClick={() => go(saved.code)}>Volver como {saved.name}</button>}
      <form className="stack" onSubmit={(e) => { e.preventDefault(); go(parseCode(code)); }}>
        <label>
          Tu código o link para volver
          <input value={code} onChange={(e) => setCode(e.target.value)} placeholder="XXXX-XXXX-XXXX-XXXX" autoCapitalize="characters" autoCorrect="off" spellCheck={false} required />
        </label>
        <ErrorText error={error} />
        <button className="secondary" disabled={busy || !code.trim()}>Volver</button>
      </form>
      <p className="muted small">¿No lo tenés? El admin te puede pasar un link nuevo desde su panel.</p>
    </section>
  );
}
