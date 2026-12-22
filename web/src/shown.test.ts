import { expect, it } from "vitest";
import { caughtUp } from "./shown";

it("espera solo si el juego avisa y viene atrasado", () => {
  expect(caughtUp(null, 7)).toBe(true); // juego sin avisos
  expect(caughtUp(6, 7)).toBe(false);
  expect(caughtUp(7, 7)).toBe(true);
});
