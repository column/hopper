import tailwindcss from "@tailwindcss/vite";
import { defineConfig } from "vite";

const dir = (path: string) => new URL(path, import.meta.url).pathname;

export default defineConfig({
  plugins: [tailwindcss()],
  resolve: {
    alias: { "@": dir("./src/ui"), "~": dir("./src") },
  },
  build: {
    outDir: "../internal/web/dist/page",
    emptyOutDir: true,
    modulePreload: { polyfill: false },
  },
});
