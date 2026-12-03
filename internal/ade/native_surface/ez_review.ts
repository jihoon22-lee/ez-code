// Managed by ez-code Native Surface integration.
import { tool } from "@opencode-ai/plugin";
import { callReviewBroker } from "../ez-code-surface/transport.mjs";

export default tool({
  description: "List, read, or search the approved local workspace. Search matches literal text and takes a directory path.",
  args: {
    operation: tool.schema.enum(["list", "read", "search"]),
    path: tool.schema.string().max(1024).optional(),
    query: tool.schema.string().max(160).optional(),
  },
  execute(document, context) {
    const native = context as typeof context & { callID?: string };
    return callReviewBroker({
      session: native.sessionID,
      message: native.messageID,
      directory: native.directory,
      call: native.callID,
    }, document, native.abort);
  },
});
