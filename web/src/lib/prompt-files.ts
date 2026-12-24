import type { Provider } from "./types";

const images = ["image/png", "image/jpeg", "image/gif", "image/webp"];
const sound = ["audio/wav", "audio/x-wav", "audio/mpeg", "audio/mp3"];
const docs = ["text/plain", "text/markdown", "application/json"];

export function attachmentMime(file: Pick<File, "name" | "type">) {
  if (file.type && file.type !== "application/octet-stream") {
    return file.type === "text/x-markdown" ? "text/markdown" : file.type;
  }
  const ext = file.name.split(".").pop()?.toLowerCase();
  switch (ext) {
    case "md":
    case "markdown":
      return "text/markdown";
    case "json":
      return "application/json";
    case "txt":
      return "text/plain";
    case "pdf":
      return "application/pdf";
    default:
      return file.type || "application/octet-stream";
  }
}

export function attachmentOptions(
  provider: Pick<Provider, "protocol" | "agentFiles" | "defaultModel"> | undefined,
  model: string | undefined,
  features: readonly string[],
) {
  // An adapter of the Daemon's stands between the page and the CLI.
  const agent = Boolean(provider) && provider!.protocol !== "v2";
  // Earlier agent adapters accepted text files but never sent their contents.
  if (agent && !features.includes("agent-dispatch-v1")) {
    return { accept: "", types: [], hint: "첨부 파일 전송을 위해 Daemon을 업데이트하세요." };
  }
  const media = provider?.agentFiles?.[model || provider.defaultModel || ""];
  const types = [...docs];
  const formats = ["TXT", "MD", "JSON"];
  if (!agent) {
    types.push("application/pdf");
    formats.push("PDF");
  }
  if (!agent || media?.image) {
    types.push(...images);
    formats.push("이미지");
  }
  if (agent && media?.audio) {
    types.push(...sound);
    formats.push("WAV", "MP3");
  }
  return { accept: [...types, ".txt", ".md", ".json"].join(","), types, hint: `첨부 가능 파일 · ${formats.join(", ")}` };
}
