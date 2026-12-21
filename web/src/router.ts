import { useEffect, useState } from "react";

// Ruteo mínimo con la History API: el host solo tiene un puñado de rutas.

export function navigate(to: string, replace = false) {
  if (replace) history.replaceState(null, "", to);
  else history.pushState(null, "", to);
  window.dispatchEvent(new PopStateEvent("popstate"));
}

export function usePath(): string {
  const [path, setPath] = useState(location.pathname);
  useEffect(() => {
    const on = () => setPath(location.pathname);
    window.addEventListener("popstate", on);
    return () => window.removeEventListener("popstate", on);
  }, []);
  return path;
}

/** Token de /join/TOKEN, o null. */
export function joinToken(path: string): string | null {
  const m = /^\/join\/([A-Za-z0-9_-]{10,200})\/?$/.exec(path);
  return m ? m[1] : null;
}

/** Código de /volver/CODIGO, o null. */
export function returnCode(path: string): string | null {
  const m = /^\/volver\/([A-Za-z0-9-]{8,60})\/?$/.exec(path);
  return m ? m[1] : null;
}
