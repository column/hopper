import { defineConfig } from "vite";

export default defineConfig({
  build: {
    outDir: "../internal/web/dist/page",
    emptyOutDir: true,
    modulePreload: { polyfill: false },
  },
});
