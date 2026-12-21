import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// Code-split console, admin, and auth routes into lazy chunks while keeping
// zero inline scripts so cmod serves dist/ under a strict CSP.
export default defineConfig({
  plugins: [react()],
  build: {
    outDir: "dist",
    emptyOutDir: true,
    modulePreload: false,
    assetsInlineLimit: 0,
    sourcemap: false,
  },
  server: { proxy: { "/api": "http://127.0.0.1:8080", "/.well-known": "http://127.0.0.1:8080" } },
  test: { environment: "jsdom", include: ["src/**/*.test.{ts,tsx}"] },
});
