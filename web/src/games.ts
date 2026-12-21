import type { InstalledGame } from "./api";

/** "owner/repo", igual que RoomState.game.repo. */
export const gameKey = (g: InstalledGame) => `${g.owner}/${g.repo}`;

/** Junta las versiones de cada juego, en el orden en que las manda el host (la más nueva primero). */
export function groupGames(games: InstalledGame[]): InstalledGame[][] {
  const by = new Map<string, InstalledGame[]>();
  for (const g of games) {
    const versions = by.get(gameKey(g));
    if (versions) versions.push(g);
    else by.set(gameKey(g), [g]);
  }
  return [...by.values()];
}

export function playersText({ min, max }: { min: number; max: number }): string {
  if (min === max) return `${min} ${min === 1 ? "jugador" : "jugadores"}`;
  return `${min} a ${max} jugadores`;
}
