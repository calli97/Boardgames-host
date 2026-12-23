import { expect, test } from "vitest";
import { loadChatMin, saveChatMin, unreadCount } from "./chatpref";

test("recuerda si el chat está minimizado", () => {
  const m = new Map<string, string>();
  const s = { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) };
  expect(loadChatMin(s)).toBe(false);
  saveChatMin(true, s);
  expect(loadChatMin(s)).toBe(true);
  saveChatMin(false, s);
  expect(loadChatMin(s)).toBe(false);
});

test("sin almacenamiento el chat queda abierto", () => {
  const fail = () => { throw new Error("bloqueado"); };
  const s = { getItem: fail, setItem: fail };
  expect(() => saveChatMin(true, s)).not.toThrow();
  expect(loadChatMin(s)).toBe(false);
});

test("mensajes sin leer", () => {
  // El chat guarda solo los últimos: se cuenta por id, no por posición.
  const chat = [{ id: 7 }, { id: 8 }, { id: 9 }];
  expect(unreadCount(chat, 9)).toBe(0);
  expect(unreadCount(chat, 7)).toBe(2);
  expect(unreadCount([], 9)).toBe(0);
});
