import { resolve } from "node:path";
import { fileURLToPath } from "node:url";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

// Builds the two design prototypes for review. They are not part of the product
// build (vite.config.ts), so the production bundle embedded in the Go binary is
// unchanged. The output is git-ignored and is served by `vite preview` for the
// prototype visual review project only.
const root = fileURLToPath(new URL(".", import.meta.url));

export default defineConfig({
  plugins: [react()],
  base: "/",
  build: {
    // Each prototype's index.html lands at <outDir>/a/index.html or .../b/index.html,
    // so the served paths are /a/ and /b/ and a spec can reach each one directly.
    outDir: "prototypes-dist",
    emptyOutDir: true,
    sourcemap: false,
    rollupOptions: {
      input: {
        a: resolve(root, "prototypes/a/index.html"),
        b: resolve(root, "prototypes/b/index.html"),
      },
    },
  },
  // vite preview serves the built output, with the same base path as the build.
  preview: {
    port: 4179,
    strictPort: true,
    host: "127.0.0.1",
  },
});
