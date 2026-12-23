import { useEffect, useRef, useState } from "react";
import type { RoomApi } from "../useRoom";

/** Con onMinimize muestra el botón para sacarlo de la vista. */
export function Chat({ r, onMinimize }: { r: RoomApi; onMinimize?: () => void }) {
  const [text, setText] = useState("");
  const list = useRef<HTMLOListElement>(null);
  useEffect(() => {
    const el = list.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [r.chat]);
  return (
    <section className="card chat">
      <div className="card-head">
        <h2>Chat</h2>
        {onMinimize && <button className="link" onClick={onMinimize}>Minimizar</button>}
      </div>
      <ol ref={list} className="chat-list" aria-live="polite">
        {r.chat.length === 0 && <li className="muted small">Todavía no hay mensajes.</li>}
        {r.chat.map((m) => (
          <li key={m.id}>
            <b>{m.from}:</b> {m.text}
          </li>
        ))}
      </ol>
      <form
        className="row"
        onSubmit={(e) => {
          e.preventDefault();
          if (text.trim() && r.send({ t: "chat.send", text })) setText("");
        }}
      >
        <input value={text} maxLength={500} onChange={(e) => setText(e.target.value)} placeholder="Escribí algo…" aria-label="Mensaje" />
        <button disabled={!text.trim() || r.status !== "open"}>Enviar</button>
      </form>
    </section>
  );
}
