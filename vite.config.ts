import { defineConfig } from "vite";

// The Tauri shell loads http://127.0.0.1:1420 in dev and the built assets in
// release. Keep the port fixed: the Go sidecar whitelists this origin for CORS.
export default defineConfig({
  clearScreen: false,
  server: {
    port: 1420,
    strictPort: true,
    host: "127.0.0.1",
  },
  build: {
    target: "chrome110",
    outDir: "dist-web",
    emptyOutDir: true,
    minify: "esbuild",
  },
});
