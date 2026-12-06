import { defineConfig } from "vite";
import tailwindcss from "@tailwindcss/vite";

export default defineConfig({
  plugins: [tailwindcss()],
  build: {
    license: { fileName: "web-third-party-licenses.txt" },
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes("node_modules")) return;
          if (id.includes("/react/") || id.includes("/react-dom/") || id.includes("/scheduler/") || id.includes("/zustand/")) {
            return "react-vendor";
          }
          if (id.includes("/@radix-ui/") || id.includes("/cmdk/")) {
            return "radix-ui";
          }
          if (id.includes("/markdown-it/") || id.includes("/linkify-it/") || id.includes("/mdurl/") || id.includes("/uc.micro/")) {
            return "markdown";
          }
          if (id.includes("/react-resizable-panels/") || id.includes("/@tanstack/react-virtual/")) {
            return "layout-vendor";
          }
        },
      },
    },
  },
  esbuild: { jsx: "automatic" },
});
