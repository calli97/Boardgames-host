import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// En desarrollo: `npm run dev` y el servidor Go corriendo aparte
// (BGH_TARGET, por defecto http://localhost:8080). Sin changeOrigin: así el
// Host que ve Go es el de Vite, coincide con el Origin del navegador (lo
// chequea /ws) y la CSP de /games nombra el origen correcto.
const target = process.env.BGH_TARGET ?? "http://localhost:8080";

export default defineConfig({
  plugins: [react()],
  build: { outDir: "dist", emptyOutDir: true, sourcemap: false },
  server: {
    proxy: {
      "/api": { target },
      "/games": { target },
      "/ws": { target, ws: true },
      "/.well-known": { target },
    },
  },
  test: { environment: "node", include: ["src/**/*.test.ts"] },
});
