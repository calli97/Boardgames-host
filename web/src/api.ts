// Llamadas a la API REST del host (/api). Las cookies de sesión viajan solas.

import type { SavedMatch } from "./protocol";

export interface User {
  id: number;
  username: string;
  displayName: string;
  role: "admin" | "player" | "guest";
  disabled: boolean;
  createdAt: string;
}

export interface Invite {
  id: string;
  expiresAt?: string;
  maxUses: number;
  uses: number;
  usable: boolean;
  createdAt: string;
}

export interface CreatedInvite {
  invite: Invite;
  token: string;
  path: string;
  url: string;
}

export interface InstalledGame {
  id: number;
  owner: string;
  repo: string;
  tag: string;
  version: string;
  sha256: string;
  installedAt: string;
  name: string;
  inUse: boolean;
  players: { min: number; max: number } | null;
  /** Partidas sin terminar que se pierden si se borra esta versión. */
  matches: SavedMatch[];
  /** La que se está jugando ahora, si es una de ellas. */
  live?: number;
}

export interface Endpoint {
  url: string;
  status: "alcanzable" | "no-alcanzable" | "sin-probar";
  error?: string;
}

export interface NetInfo {
  port: number;
  local: string[];
  ipv4?: Endpoint;
  ipv6?: Endpoint;
  verdict?: string;
  suggestion?: string;
  checkedAt?: string;
  pending?: boolean;
  disabled?: boolean;
  relay?: { addr: string; url?: string; connected: boolean; error?: string };
  https?: { url?: string; state: "esperando" | "obteniendo" | "ok" | "error" | "no-disponible"; notAfter?: string; error?: string };
}

export class ApiError extends Error {
  constructor(public status: number, public code: string, message: string) {
    super(message);
  }
}

const messages: Record<number, string> = {
  401: "tenés que entrar de nuevo",
  403: "no tenés permiso para eso",
  404: "no existe",
  410: "el link ya no sirve (venció o se usó)",
  429: "demasiados intentos; esperá unos minutos",
};

export async function api<T = unknown>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch("/api" + path, {
    method,
    headers: body === undefined ? {} : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
    credentials: "same-origin",
  });
  if (res.status === 204) return undefined as T;
  let data: any = null;
  try {
    data = await res.json();
  } catch {
    /* sin cuerpo */
  }
  if (!res.ok) {
    const msg = (data && typeof data.message === "string" && data.message) || messages[res.status] || `error ${res.status}`;
    throw new ApiError(res.status, (data && data.error) || String(res.status), msg);
  }
  return data as T;
}

export async function getMe(): Promise<User | null> {
  try {
    return (await api<{ user: User }>("GET", "/me")).user;
  } catch (e) {
    if (e instanceof ApiError && e.status === 401) return null;
    throw e;
  }
}

/** Entra de nuevo como el invitado dueño del código. */
export async function returnAs(code: string): Promise<User> {
  return (await api<{ user: User }>("POST", "/return", { code })).user;
}

export interface UpdateInfo {
  current: string;
  latest: string;
  available: boolean;
}
