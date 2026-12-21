import { useEffect, useRef, useState } from "react";
import type { RoomApi } from "../useRoom";

export function Chat({ r }: { r: RoomApi }) {
  const [text, setText] = useState("");
  const list = useRef<HTMLOListElement>(null);
  useEffect(() => {
    const el = list.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [r.chat.length]);
  return (
    <section className="card chat">
      <h2>Chat</h2>
      <ol ref={list} className="chat-list" aria-live="polite">
        {r.chat.length === 0 && <li className="muted small">Todavía no hay mensajes.</li>}
        {r.chat.map((m, i) => (
          <li key={i}>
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
