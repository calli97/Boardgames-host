// Lo que el navegador recuerda de un invitado para volver a entrar con el
// mismo usuario: la cookie de sesión alcanza casi siempre; si se perdió, el
// código abre una sesión nueva.

export interface SavedGuest {
  id: number;
  name: string;
  code: string;
  /** false después de "Salir": se ofrece volver, pero no se entra solo. */
  auto: boolean;
}

const KEY = "bg.guest";

type Store = Pick<Storage, "getItem" | "setItem" | "removeItem">;

export function loadGuest(s: Store = localStorage): SavedGuest | null {
  try {
    const g = JSON.parse(s.getItem(KEY) ?? "null");
    if (g && typeof g.id === "number" && typeof g.name === "string" && typeof g.code === "string" && g.code) {
      return { id: g.id, name: g.name, code: g.code, auto: g.auto !== false };
    }
  } catch {
    /* dato roto o almacenamiento bloqueado */
  }
  return null;
}

export function saveGuest(g: Omit<SavedGuest, "auto">, s: Store = localStorage) {
  try {
    s.setItem(KEY, JSON.stringify({ ...g, auto: true }));
  } catch {
    /* sin almacenamiento: queda la cookie */
  }
}

export function pauseGuest(s: Store = localStorage) {
  const g = loadGuest(s);
  try {
    if (g) s.setItem(KEY, JSON.stringify({ ...g, auto: false }));
  } catch {
    /* nada */
  }
}

/** Olvida el código, solo si es ese (el de otro invitado se conserva). */
export function forgetGuest(code: string, s: Store = localStorage) {
  if (loadGuest(s)?.code !== code) return;
  try {
    s.removeItem(KEY);
  } catch {
    /* nada */
  }
}

/** Código escrito a mano, o el link entero pegado. */
export function parseCode(input: string): string {
  const m = /\/volver\/([^/?#\s]+)/.exec(input);
  return (m ? m[1] : input).trim();
}
