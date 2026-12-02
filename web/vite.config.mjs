// The page's dev server (ADR 0021). It proxies /v1 to the API, so the page and the API share an
// origin and the API needs no CORS; uploads go straight to the object store's signed URLs.
import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  server: {
    host: true,
    port: 5173,
    strictPort: true,
    proxy: { "/v1": process.env.API_PROXY_TARGET ?? "http://localhost:8080" },
    // A bind mount from Windows sends no file events into the container, so poll there.
    watch: process.env.VITE_POLL ? { usePolling: true, interval: 500 } : undefined,
  },
});
