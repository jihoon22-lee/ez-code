// Managed by ez-code Native Surface integration.
import { callSurfaceBroker } from "./transport.mjs";

const text = (maxLength, minLength = 0) => ({ type: "string", minLength, maxLength });
const list = (items, maxItems) => ({ type: "array", items, maxItems });
const shape = (properties, required) => ({ type: "object", properties, required, additionalProperties: false });

export default {
  id: "ez-code-native-surface-kit",
  async setup(host) {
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
