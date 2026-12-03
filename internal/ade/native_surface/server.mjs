// Managed by ez-code Native Surface integration.
import { callSurfaceBroker, callReviewBroker, callDelegationBroker } from "./transport.mjs";

const text = (maxLength, minLength = 0) => ({ type: "string", minLength, maxLength });
const list = (items, maxItems) => ({ type: "array", items, maxItems });
const shape = (properties, required) => ({ type: "object", properties, required, additionalProperties: false });

export default {
  id: "ez-code-native-surface-kit",
  async setup(host) {
    if (process.env.EZ_NATIVE_WORKFLOW_TOOLS === "1") {
      const add = (name, description, input, broker) => host.tool.transform(editor => editor.add({
        name, description, input,
        options: { codemode: false },
        async execute(document, context) {
          return { content: await broker({
            session: context.sessionID,
            message: context.messageID,
            directory: host.location.directory,
            call: context.id,
          }, document, context.signal) };
        },
      }));
      await add("ez_review", "List, read, or search the approved local workspace. Search matches literal text and takes a directory path.", shape({
        operation: { type: "string", enum: ["list", "read", "search"] },
        path: text(1024),
        query: text(160),
      }, ["operation"]), callReviewBroker);
      await add("ez_delegate", "Request a task for an already approved target selector. Supply only the context approved for that target.", shape({
        target: text(128, 1), goal: text(2400, 1), summary: text(8192), files: list(text(1024), 12),
      }, ["target", "goal"]), callDelegationBroker);
    }
    await host.tool.transform(editor => editor.add({
      name: "ez_surface",
      description: "Display a table, review, or form in the local app. Include a plain-text fallback. A form waits for the user's answer.",
      input: shape({
        kind: { type: "string", enum: ["table", "review", "form"] },
        title: text(120, 1),
        columns: list(text(120), 12),
        rows: list(list(text(1024), 12), 80),
        sections: list(shape({ title: text(120, 1), text: text(4096) }, ["title", "text"]), 16),
        fields: list(shape({ id: text(64, 1), label: text(120, 1) }, ["id", "label"]), 16),
        fallback: text(8192, 1),
      }, ["kind", "title", "fallback"]),
      options: { codemode: false },
      async execute(document, context) {
        const content = await callSurfaceBroker({
          session: context.sessionID,
          message: context.messageID,
          directory: host.location.directory,
          call: context.id,
        }, document, context.signal);
        return { content };
      },
    }));
  },
};
