import { expect, test } from "vitest";
import { ChatLog, unreadCount } from "./chatlog";

const msg = (text: string, at = "2026-01-01T00:00:00Z") => ({ from: "Ana", text, at });

test("lo anterior a abrir la página no cuenta como sin leer", () => {
  const c = new ChatLog();
  c.welcome();
  for (let i = 0; i < 50; i++) c.add(msg(`viejo ${i}`));
  c.ready();
  expect(unreadCount(c.lines, 0)).toBe(0);
  c.add(msg("nuevo"));
  expect(unreadCount(c.lines, 0)).toBe(1);
});

test("al reconectar siguen sin leer los mismos, más los que llegaron en el medio", () => {
  const c = new ChatLog();
  c.welcome();
  c.ready();
  c.add(msg("jaja"));
  const seen = c.lines[0].id;
  c.add(msg("jaja")); // igual y en el mismo segundo
  c.welcome();
  c.add(msg("jaja"));
  c.add(msg("jaja"));
  c.add(msg("durante el corte"));
  c.ready();
  expect(c.lines.map((l) => l.text)).toEqual(["jaja", "jaja", "durante el corte"]);
  expect(unreadCount(c.lines, seen)).toBe(2);
  expect(new Set(c.lines.map((l) => l.id)).size).toBe(3);
});
