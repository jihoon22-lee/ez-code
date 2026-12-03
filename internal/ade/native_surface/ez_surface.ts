// Managed by ez-code Native Surface integration.
import { tool } from "@opencode-ai/plugin";
import { callSurfaceBroker } from "../ez-code-surface/transport.mjs";

const z = tool.schema;

export default tool({
  description: "Display a table, review, or form in the local app. Include a plain-text fallback. A form waits for the user's answer.",
  args: {
    kind: z.enum(["table", "review", "form"]),
    title: z.string().min(1).max(120),
    columns: z.array(z.string().max(120)).max(12).optional(),
    rows: z.array(z.array(z.string().max(1024)).max(12)).max(80).optional(),
    sections: z.array(z.object({
      title: z.string().min(1).max(120),
      text: z.string().max(4096),
    }).strict()).max(16).optional(),
    fields: z.array(z.object({
      id: z.string().min(1).max(64),
      label: z.string().min(1).max(120),
    }).strict()).max(16).optional(),
    fallback: z.string().min(1).max(8192),
  },
  execute(document, context) {
    const native = context as typeof context & { callID?: string };
    return callSurfaceBroker({
      session: native.sessionID,
      message: native.messageID,
      directory: native.directory,
      call: native.callID,
    }, document, native.abort);
  },
});
