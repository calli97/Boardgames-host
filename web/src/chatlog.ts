// Los mensajes del chat que se ven. Al conectar, el host manda "welcome", los
// últimos mensajes y "room"; acá se reconoce cuáles ya habían llegado, para no
// contarlos otra vez como sin leer.

export interface ChatLine {
  /** Crece con cada mensaje. Lo anterior a abrir la página no pasa de 0. */
  id: number;
  from: string;
  text: string;
  at: string;
}

const MAX_CHAT = 200;

export class ChatLog {
  lines: ChatLine[] = [];
  private before: ChatLine[] = [];
  private lastId = -MAX_CHAT;

  welcome() {
    this.before = this.lines;
    this.lines = [];
  }

  add(m: Omit<ChatLine, "id">) {
    const i = this.before.findIndex((b) => b.at === m.at && b.from === m.from && b.text === m.text);
    const id = i >= 0 ? this.before[i].id : ++this.lastId;
    if (i >= 0) this.before = this.before.slice(i + 1);
    this.lines = [...this.lines.slice(-(MAX_CHAT - 1)), { id, from: m.from, text: m.text, at: m.at }];
  }

  /** Llegó "room": terminó el historial. */
  ready() {
    this.before = [];
    this.lastId = Math.max(this.lastId, 0);
  }
}

/** Mensajes que llegaron después del último visto. */
export const unreadCount = (chat: ChatLine[], seen: number) => chat.filter((m) => m.id > seen).length;
