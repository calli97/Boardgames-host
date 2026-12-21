import { expect, test } from "vitest";
import type { InstalledGame } from "./api";
import { gameKey, groupGames, playersText } from "./games";

const g = (repo: string, version: string) => ({ owner: "ana", repo, version }) as InstalledGame;

test("junta las versiones de cada juego sin cambiar el orden", () => {
  const groups = groupGames([g("ludo", "1.10.0"), g("ludo", "1.9.0"), g("chinchon", "1.0.0")]);
  expect(groups.map((v) => [gameKey(v[0]), v.map((x) => x.version)])).toEqual([
    ["ana/ludo", ["1.10.0", "1.9.0"]],
    ["ana/chinchon", ["1.0.0"]],
  ]);
});

test("texto de jugadores", () => {
  expect(playersText({ min: 2, max: 4 })).toBe("2 a 4 jugadores");
  expect(playersText({ min: 2, max: 2 })).toBe("2 jugadores");
});
