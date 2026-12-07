import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// Development: run `pc dash serve` (http://127.0.0.1:8080) and
// `bun run dev`; the dev server proxies /api and /login to it. The proxy
// rewrites Origin so the dashboard's Origin check accepts dev requests.
const target = "http://127.0.0.1:8080";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  build: {
    outDir: "../../internal/dashboard/web/dist",
    emptyOutDir: true,
    sourcemap: false,
    chunkSizeWarningLimit: 400,
  },
  server: {
    proxy: {
      "/api": {
        target,
        changeOrigin: true,
        headers: { origin: target },
      },
      "/login": { target, changeOrigin: true },
      "/pair": { target, changeOrigin: true },
    },
  },
  test: {
    environment: "happy-dom",
    include: ["src/**/*.test.{ts,tsx}"],
  },
});
