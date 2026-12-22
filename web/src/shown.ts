import { useCallback, useEffect, useRef, useState } from "react";
import type { GameStatus } from "./protocol";
import type { MatchState } from "./useRoom";

/** Si el juego no avisa en este tiempo, se muestra el estado nuevo igual. */
const MAX_WAIT_MS = 20000;

/** ¿El juego ya muestra `seq`? null = no avisa (o recién carga): no se espera. */
export function caughtUp(shownSeq: number | null, seq: number): boolean {
  return shownSeq === null || shownSeq >= seq;
}

/**
 * El status que corresponde a lo que se ve en el juego: mientras anima una
 * jugada sigue siendo el anterior, para no adelantar el turno ni el resultado.
 */
export function useShownStatus(match: MatchState | null): { status: GameStatus | undefined; onShown: (seq: number | null) => void } {
  const [shownSeq, onShown] = useState<number | null>(null);
  const [late, setLate] = useState<number | null>(null);
  const last = useRef<GameStatus | undefined>(undefined);
  const seq = match?.seq ?? null;
  const ok = seq === null || caughtUp(shownSeq, seq) || late === seq;
  useEffect(() => {
    if (ok || seq === null) return;
    const t = setTimeout(() => setLate(seq), MAX_WAIT_MS);
    return () => clearTimeout(t);
  }, [ok, seq]);
  useEffect(() => {
    if (ok) last.current = match?.status;
  }, [ok, match]);
  return { status: ok ? match?.status : last.current, onShown: useCallback((s) => onShown(s), []) };
}
