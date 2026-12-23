import type { Member, RoomState, SavedMatch } from "./protocol";

type Seats = NonNullable<RoomState["seats"]>;

/** "Ana, Beto y Caro": con esto y la fecha se reconoce una partida guardada. */
export function namesText(names: string[]): string {
  if (names.length < 2) return names.join("");
  return `${names.slice(0, -1).join(", ")} y ${names[names.length - 1]}`;
}

/** Lo que hay que mandar para aceptar que se borren esas partidas. */
export const deleteMatchesQuery = (ms: SavedMatch[]) => (ms.length ? `?deleteMatches=${ms.map((m) => m.id).join(",")}` : "");

/** Qué falta para seguir la partida guardada; null si ya se puede. */
export function missingToResume(saved: SavedMatch, seats: Seats, members: Member[]): string | null {
  // Los que el admin sacó ya no hacen falta.
  const playing = seats.filter((s) => !s.left);
  const n = saved.players.filter((p) => !p.left).length;
  const free = n - playing.length;
  if (free > 0) return `Esta partida se sigue con ${n} jugadores: ${free === 1 ? "falta ocupar 1 lugar" : `faltan ocupar ${free} lugares`}.`;
  const online = new Set(members.filter((m) => m.online).map((m) => m.userId));
  const away = playing.filter((s) => !online.has(s.userId)).map((s) => s.name);
  return away.length > 0 ? `Tienen que estar todos conectados. Falta: ${namesText(away)}.` : null;
}
