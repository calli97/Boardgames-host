import { expect, test } from "vitest";
import { loadChatMin, saveChatMin } from "./chatpref";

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
