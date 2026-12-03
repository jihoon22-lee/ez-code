import { defineConfig } from "vite";
import tailwindcss from "@tailwindcss/vite";
export default defineConfig({
  plugins: [tailwindcss()],
  build: { license: { fileName: "web-third-party-licenses.txt" } },
  esbuild: { jsx: "automatic" },
});
