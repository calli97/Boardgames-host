// Copiado de boardgame-sdk@1a97f4a (manifest.ts) por scripts/sync-protocol.sh. No editar acá.
import { HOST_API } from "./version.js";

/**
 * Contenido de `boardgame.json`, en la raíz del zip que publica cada juego
 * en su GitHub Release (D-12).
 */
export interface Manifest {
  /** Identificador del juego: minúsculas, números y guiones (p. ej. "chinchon"). */
  id: string;
  /** Nombre para mostrar. */
  name: string;
  /** Versión semver del juego; coincide con el tag del release sin la "v". */
  version: string;
  /** Versión del protocolo que usa el juego (ver HOST_API). */
  hostApi: string;
  players: { min: number; max: number };
  /** Ruta, dentro del zip, del bundle de reglas que corre en el host con goja (D-11). */
  logic: string;
  /** Ruta, dentro del zip, del HTML de la UI que se carga en el iframe sandbox. */
  client: string;
  /** Carpeta de recursos estáticos (imágenes, sonidos), opcional. */
  assets?: string;
  description?: string;
  authors?: string[];
  /** Opciones que el admin elige antes de empezar. */
  options?: GameOption[];
  /** Colores ofrecidos para elegir en la configuración, opcional. */
  colors?: string[];
}

export type GameOption =
  | { id: string; label: string; type: "bool"; default: boolean }
  | { id: string; label: string; type: "int"; default: number; min?: number; max?: number }
  | { id: string; label: string; type: "choice"; default: string; choices: { value: string; label: string }[] };

/** Valores elegidos para las opciones, por id. */
export type OptionValues = Record<string, boolean | number | string>;

const ID_RE = /^[a-z0-9][a-z0-9-]{0,63}$/;
const SEMVER_RE = /^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$/;

/** Ruta relativa segura dentro del zip: sin "..", sin raíz absoluta, sin "\\". */
function isSafePath(p: unknown): p is string {
  if (typeof p !== "string" || p === "" || p.startsWith("/") || p.includes("\\")) return false;
  return p.split("/").every((seg) => seg !== ".." && seg !== "");
}

/**
 * Valida un manifest leído de JSON. Devuelve la lista de problemas (vacía si
 * está bien). El host hace la misma validación en Go; esto sirve para que el
 * autor del juego la vea antes de publicar.
 */
export function validateManifest(m: unknown, hostApi: string = HOST_API): string[] {
  const errs: string[] = [];
  if (typeof m !== "object" || m === null || Array.isArray(m)) return ["el manifest debe ser un objeto JSON"];
  const o = m as Record<string, unknown>;

  if (typeof o.id !== "string" || !ID_RE.test(o.id)) errs.push("id: minúsculas, números y guiones, hasta 64");
  if (typeof o.name !== "string" || o.name.trim() === "") errs.push("name: obligatorio");
  if (typeof o.version !== "string" || !SEMVER_RE.test(o.version)) errs.push("version: debe ser semver (1.2.0)");
  if (o.hostApi !== hostApi) errs.push(`hostApi: este host entiende "${hostApi}", el juego pide ${JSON.stringify(o.hostApi)}`);

  const p = o.players as Record<string, unknown> | undefined;
  if (
    typeof p !== "object" || p === null ||
    !Number.isInteger(p.min) || !Number.isInteger(p.max) ||
    (p.min as number) < 1 || (p.max as number) < (p.min as number) || (p.max as number) > 32
  ) {
    errs.push("players: {min, max} enteros con 1 ≤ min ≤ max ≤ 32");
  }
  if (!isSafePath(o.logic)) errs.push("logic: ruta relativa dentro del paquete");
  if (!isSafePath(o.client)) errs.push("client: ruta relativa dentro del paquete");
  if (o.assets !== undefined && !isSafePath(o.assets)) errs.push("assets: ruta relativa dentro del paquete");

  if (o.options !== undefined) {
    if (!Array.isArray(o.options)) {
      errs.push("options: debe ser una lista");
    } else {
      const seen = new Set<string>();
      o.options.forEach((opt: unknown, i: number) => {
        const e = validateOption(opt);
        if (e) errs.push(`options[${i}]: ${e}`);
        const id = (opt as { id?: unknown })?.id;
        if (typeof id === "string") {
          if (seen.has(id)) errs.push(`options[${i}]: id repetido "${id}"`);
          seen.add(id);
        }
      });
    }
  }
  return errs;
}

function validateOption(opt: unknown): string | null {
  if (typeof opt !== "object" || opt === null) return "debe ser un objeto";
  const o = opt as Record<string, unknown>;
  if (typeof o.id !== "string" || !/^[a-zA-Z0-9_-]{1,64}$/.test(o.id)) return "id inválido";
  if (typeof o.label !== "string") return "falta label";
  switch (o.type) {
    case "bool":
      return typeof o.default === "boolean" ? null : "default debe ser booleano";
    case "int":
      if (!Number.isInteger(o.default)) return "default debe ser entero";
      if (o.min !== undefined && (o.default as number) < (o.min as number)) return "default menor que min";
      if (o.max !== undefined && (o.default as number) > (o.max as number)) return "default mayor que max";
      return null;
    case "choice": {
      if (!Array.isArray(o.choices) || o.choices.length === 0) return "choices vacío";
      const values = o.choices.map((c: { value?: unknown }) => c?.value);
      return values.includes(o.default) ? null : "default no está entre las choices";
    }
    default:
      return `type desconocido ${JSON.stringify(o.type)}`;
  }
}

/** Completa las opciones con sus valores por defecto. */
export function defaultOptions(m: Pick<Manifest, "options">): OptionValues {
  const out: OptionValues = {};
  for (const o of m.options ?? []) out[o.id] = o.default;
  return out;
}
