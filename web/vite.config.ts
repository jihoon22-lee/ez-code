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
          if (id.includes("/@radix-ui/")) {
            return "radix-ui";
          }
          if (id.includes("/markdown-it/") || id.includes("/linkify-it/") || id.includes("/mdurl/") || id.includes("/uc.micro/")) {
            return "markdown";
          }
          if (id.includes("/react-resizable-panels/") || id.includes("/@tanstack/react-virtual/")) {
            return "layout-vendor";
          }
          if (id.includes("/@codemirror/") || id.includes("/@lezer/") || id.includes("/crelt/") || id.includes("/style-mod/") || id.includes("/w3c-keyname/")) {
            return "codemirror-vendor";
          }
          if (id.includes("/@xterm/")) {
            return "xterm-vendor";
          }
          if (id.includes("/@shikijs/core/") || id.includes("/@shikijs/engine-javascript/") || id.includes("/@shikijs/vscode-textmate/") || id.includes("/@shikijs/types/")) {
            return "shiki-core";
          }
          if (
            id.includes("mermaid") ||
            id.includes("cytoscape") ||
            id.includes("dagre") ||
            id.includes("/d3-") ||
            id.includes("/d3/") ||
            id.includes("/khroma/") ||
            id.includes("/stylis/") ||
            id.includes("/dompurify/") ||
            id.includes("/elkjs/") ||
            id.includes("/katex/") ||
            id.includes("/lodash-es/") ||
            id.includes("/langium/") ||
            id.includes("/chevrotain") ||
            id.includes("/roughjs/") ||
            id.includes("/cose-bilkent/") ||
            id.includes("/layout-base/") ||
            id.includes("/avsdf-base/") ||
            id.includes("/dayjs/") ||
            id.includes("/marked/") ||
            id.includes("/delaunator/") ||
            id.includes("/robust-predicates/") ||
            id.includes("/vscode-jsonrpc/") ||
            id.includes("/vscode-languageserver-types/") ||
            id.includes("/ohash/") ||
            id.includes("/beautiful-mermaid/") ||
            id.includes("/elk-")
          ) {
            return "mermaid-vendor";
          }
        },
      },
    },
  },
});
