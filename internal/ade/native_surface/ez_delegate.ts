// Managed by ez-code Native Surface integration.
import { tool } from "@opencode-ai/plugin";
import { callDelegationBroker } from "../ez-code-surface/transport.mjs";

export default tool({
  description: "Request a task for an already approved target selector. Supply only the context approved for that target.",
  args: {
    target: tool.schema.string().min(1).max(128),
    goal: tool.schema.string().min(1).max(2400),
    summary: tool.schema.string().max(8192).optional(),
    files: tool.schema.array(tool.schema.string().max(1024)).max(12).optional(),
  },
  execute(document, context) {
    const native = context as typeof context & { callID?: string };
    return callDelegationBroker({
      session: native.sessionID,
      message: native.messageID,
      directory: native.directory,
      call: native.callID,
    }, document, native.abort);
  },
});
