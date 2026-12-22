// Copiado de boardgame-sdk@1a97f4a (version.ts) por scripts/sync-protocol.sh. No editar acá.
/**
 * Versión del protocolo host↔juego. Es el valor de `hostApi` en el manifest:
 * el host rechaza instalar un juego que pida una versión que no entiende.
 * Se sube solo con cambios incompatibles; agregar campos opcionales no la cambia.
 */
export const HOST_API = "1" as const;
export type HostApi = typeof HOST_API;
