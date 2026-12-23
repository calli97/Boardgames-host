// El chat durante la partida se puede minimizar; el navegador se acuerda.

const KEY = "bg.chat.min";

type Store = Pick<Storage, "getItem" | "setItem">;

export function loadChatMin(s?: Store): boolean {
  try {
    return (s ?? localStorage).getItem(KEY) === "1";
  } catch {
    return false; // almacenamiento bloqueado
  }
}

export function saveChatMin(min: boolean, s?: Store) {
  try {
    (s ?? localStorage).setItem(KEY, min ? "1" : "0");
  } catch {
    /* sin almacenamiento: vale hasta recargar */
  }
}

/** Mensajes que llegaron después del último visto. */
export const unreadCount = (chat: { id: number }[], seen: number) => chat.filter((m) => m.id > seen).length;
