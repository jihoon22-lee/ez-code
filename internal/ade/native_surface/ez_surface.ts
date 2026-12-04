// Managed by ez-code Native Surface integration.
import { tool } from "@opencode-ai/plugin";
import { callSurfaceBroker } from "../ez-code-surface/transport.mjs";

const z = tool.schema;

export default tool({
  description: "Display a table, review, form, or panel of charts, metrics, checklists and workspace references in the local app. Include a plain-text fallback. A form waits for the user's answer.",
  args: {
    kind: z.enum(["table", "review", "form", "panel"]),
    title: z.string().min(1).max(120),
    layout: z.enum(["row","column"]).optional(),
    blocks: z.array(z.object({
      kind:z.enum(["heading","text","markdown","card","badge","status","metric","progress","bar","line","series","pie","comparison","checklist","file","diff","code","finding","tool","workflow"]), label:z.string().min(1).max(240), text:z.string().max(4096).optional(),
      path:z.string().max(1024).optional(), value:z.number().min(0).max(100).optional(),
      unit:z.string().max(240).optional(),labels:z.array(z.string()).min(1).max(24).optional(),series:z.array(z.object({label:z.string(),values:z.array(z.number().min(0).max(1e12)).min(1).max(24)}).strict()).min(1).max(4).optional(),
      points:z.array(z.object({label:z.string(),value:z.number().min(0).max(1e12)}).strict()).max(24).optional(),
      items:z.array(z.object({label:z.string(),done:z.boolean()}).strict()).max(24).optional(),
    }).strict()).min(1).max(12).optional(),
    columns: z.array(z.string().max(120)).max(12).optional(),
    rows: z.array(z.array(z.string().max(1024)).max(12)).max(80).optional(),
    sections: z.array(z.object({
      title: z.string().min(1).max(120),
      text: z.string().max(4096),
    }).strict()).max(16).optional(),
    fields: z.array(z.object({
      id: z.string().min(1).max(64),
      label: z.string().min(1).max(120),
      type:z.enum(["text","radio","select","checkbox"]).optional(),options:z.array(z.string().min(1).max(240)).max(12).optional(),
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
