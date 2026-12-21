import { useMemo, useState, type ReactNode } from "react";
import qrcode from "qrcode-generator";
import { copyText } from "./util";

/** Código QR dibujado como SVG en el navegador (sin servicios externos). */
export function QR({ text, size = 168 }: { text: string; size?: number }) {
  const path = useMemo(() => {
    const qr = qrcode(0, "M");
    qr.addData(text);
    qr.make();
    const n = qr.getModuleCount();
    let d = "";
    for (let r = 0; r < n; r++) for (let c = 0; c < n; c++) if (qr.isDark(r, c)) d += `M${c + 2} ${r + 2}h1v1h-1z`;
    return { d, n: n + 4 };
  }, [text]);
  return (
    <svg className="qr" width={size} height={size} viewBox={`0 0 ${path.n} ${path.n}`} role="img" aria-label={`Código QR de ${text}`} shapeRendering="crispEdges">
      <rect width={path.n} height={path.n} fill="#fff" />
      <path d={path.d} fill="#000" />
    </svg>
  );
}

export function CopyButton({ text, label = "Copiar" }: { text: string; label?: string }) {
  const [state, setState] = useState<"" | "ok" | "err">("");
  return (
    <button
      type="button"
      className="secondary"
      onClick={async () => {
        setState((await copyText(text)) ? "ok" : "err");
        setTimeout(() => setState(""), 1800);
      }}
    >
      {state === "ok" ? "¡Copiado!" : state === "err" ? "Copialo a mano" : label}
    </button>
  );
}

export function Card({ title, children, actions }: { title?: ReactNode; children: ReactNode; actions?: ReactNode }) {
  return (
    <section className="card">
      {(title || actions) && (
        <header className="card-head">
          {title && <h2>{title}</h2>}
          {actions}
        </header>
      )}
      {children}
    </section>
  );
}

export function Modal({ title, children, onClose }: { title: string; children: ReactNode; onClose: () => void }) {
  return (
    <div className="modal-bg" onClick={onClose}>
      <div className="modal" role="dialog" aria-modal="true" aria-label={title} onClick={(e) => e.stopPropagation()}>
        <h2>{title}</h2>
        {children}
      </div>
    </div>
  );
}

export function ErrorText({ error }: { error: string | null }) {
  return error ? <p className="error" role="alert">{error}</p> : null;
}

const colorNames: Record<string, string> = {
  rojo: "#d33", azul: "#2a6fdb", verde: "#2a9d55", amarillo: "#e8b500", negro: "#222", blanco: "#eee",
  naranja: "#f07b1d", violeta: "#8a4fd8", rosa: "#e75fa6", celeste: "#36b4e5", gris: "#888", marron: "#8b5a2b",
  red: "#d33", blue: "#2a6fdb", green: "#2a9d55", yellow: "#e8b500", black: "#222", white: "#eee",
};

/** Un color del manifest para mostrar: nombre conocido o #hex; si no, gris. */
export function swatch(c?: string): string {
  if (!c) return "transparent";
  if (/^#[0-9a-fA-F]{3,8}$/.test(c)) return c;
  return colorNames[c.toLowerCase()] ?? "#999";
}
