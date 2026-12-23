import { expect, test } from "vitest";
import type { Member, SavedMatch } from "./protocol";
import { deleteMatchesQuery, missingToResume, namesText } from "./saved";

test("nombres de una partida", () => {
  expect(namesText(["Ana"])).toBe("Ana");
  expect(namesText(["Ana", "Beto", "Caro"])).toBe("Ana, Beto y Caro");
});

test("las partidas que se aceptan perder van por id", () => {
  expect(deleteMatchesQuery([])).toBe("");
  expect(deleteMatchesQuery([{ id: 3 }, { id: 5 }] as SavedMatch[])).toBe("?deleteMatches=3,5");
});

test("qué falta para seguir una partida guardada", () => {
  const p = (n: number, name: string) => ({ id: `p${n}`, name, seat: n - 1 });
  const saved = { id: 1, players: [p(1, "Ana"), p(2, "Beto"), p(3, "Caro")] } as SavedMatch;
  const seat = (n: number, name: string) => ({ ...p(n, name), userId: String(n) });
  const member = (n: number, online: boolean) => ({ userId: String(n), online }) as Member;
  expect(missingToResume(saved, [seat(1, "Ana")], [member(1, true)])).toContain("faltan ocupar 2 lugares");
  const all = [seat(1, "Ana"), seat(2, "Beto"), seat(3, "Caro")];
  expect(missingToResume(saved, all, [member(1, true), member(2, false), member(3, true)])).toContain("Falta: Beto");
  expect(missingToResume(saved, all, [1, 2, 3].map((n) => member(n, true)))).toBeNull();
  // Beto salió de la partida: se sigue sin él.
  const out = { ...p(2, "Beto"), left: true };
  const two = { ...saved, players: [saved.players[0]!, out, saved.players[2]!] };
  expect(missingToResume(two, [{ ...out, userId: "" }], [])).toContain("con 2 jugadores: faltan ocupar 2 lugares");
  expect(missingToResume(two, [seat(1, "Ana"), { ...out, userId: "" }, seat(3, "Caro")], [member(1, true), member(3, true)])).toBeNull();
});
