import { useCallback, useEffect, useRef, useState } from "react";
import { getMe } from "./api";
import type { ClientMessage, GameStatus, Json, Member, MoveError, PlayerID, RoomState, ServerMessage } from "./protocol";
import { RoomSocket, wsURL, type SocketStatus } from "./socket";

export interface ChatLine {
  /** Crece con cada mensaje, también después de reconectar. */
  id: number;
  from: string;
  text: string;
  at: string;
}

export interface MatchState {
  me: PlayerID | null;
  view: Json;
  status: GameStatus;
  seq: number;
}

export interface Notice {
  id: number;
  code: string;
  message: string;
  author?: string;
}

export type MoveResultListener = (moveId: string, ok: boolean, error?: MoveError) => void;

const MAX_CHAT = 200;

/** Estado de la sala por /ws, con reconexión. */
export function useRoom(onLoggedOut: () => void) {
  const [status, setStatus] = useState<SocketStatus>("connecting");
  const [retryIn, setRetryIn] = useState<number | undefined>();
  const [you, setYou] = useState<Member | null>(null);
  const [room, setRoom] = useState<RoomState | null>(null);
  const [chat, setChat] = useState<ChatLine[]>([]);
  const [match, setMatch] = useState<MatchState | null>(null);
  const [notices, setNotices] = useState<Notice[]>([]);
  const sock = useRef<RoomSocket | null>(null);
  const moveListeners = useRef(new Set<MoveResultListener>());
  const noticeId = useRef(0);
  const chatId = useRef(0);
  const loggedOut = useRef(onLoggedOut);
  loggedOut.current = onLoggedOut;

  useEffect(() => {
    const s = new RoomSocket({
      url: wsURL(),
      onStatus: (st, ms) => {
        setStatus(st);
        setRetryIn(ms);
      },
      beforeRetry: async () => {
        try {
          if (await getMe()) return true;
          loggedOut.current();
          return false;
        } catch {
          return true; // el host no contesta: seguir probando
        }
      },
      onMessage: (m: ServerMessage) => {
        switch (m.t) {
          case "welcome":
            setYou(m.you);
            setChat([]); // el host no guarda historial: se arranca de cero
            break;
          case "room":
            setRoom(m.room);
            if (m.room.phase !== "playing" && m.room.phase !== "results") setMatch(null);
            break;
          case "chat": {
            const id = ++chatId.current;
            setChat((c) => [...c.slice(-(MAX_CHAT - 1)), { id, from: m.from, text: m.text, at: m.at }]);
            break;
          }
          case "match.state":
            setMatch((cur) => (cur && cur.seq > m.seq ? cur : { me: m.me, view: m.view, status: m.status, seq: m.seq }));
            break;
          case "match.moveResult":
            moveListeners.current.forEach((l) => l(m.moveId, m.ok, m.error));
            break;
          case "error": {
            const id = ++noticeId.current;
            setNotices((n) => [...n.filter((x) => x.code !== m.code), { id, code: m.code, message: m.message, author: m.author }]);
            if (m.code !== "new_author") setTimeout(() => setNotices((n) => n.filter((x) => x.id !== id)), 6000);
            break;
          }
        }
      },
    });
    sock.current = s;
    const onVisible = () => document.visibilityState === "visible" && s.retryNow();
    document.addEventListener("visibilitychange", onVisible);
    window.addEventListener("online", onVisible);
    return () => {
      document.removeEventListener("visibilitychange", onVisible);
      window.removeEventListener("online", onVisible);
      s.stop();
    };
  }, []);

  const send = useCallback((m: ClientMessage) => sock.current?.send(m) ?? false, []);
  const onMoveResult = useCallback((l: MoveResultListener) => {
    moveListeners.current.add(l);
    return () => void moveListeners.current.delete(l);
  }, []);
  const dismiss = useCallback((id: number) => setNotices((n) => n.filter((x) => x.id !== id)), []);

  return { status, retryIn, you, room, chat, match, notices, send, onMoveResult, dismiss };
}

export type RoomApi = ReturnType<typeof useRoom>;
