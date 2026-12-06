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
      description: "Display a table, review, form, or panel of charts, metrics, checklists and workspace references in the local app. Include a plain-text fallback. A form waits for the user's answer.",
      input: shape({
        kind: { type: "string", enum: ["table", "review", "form", "panel"] },
        title: text(120, 1),
        layout: { type: "string", enum: ["row", "column"] },
        blocks: list(shape({
          kind: { type: "string", enum: ["heading", "text", "markdown", "card", "badge", "status", "metric", "progress", "bar", "line", "series", "pie", "comparison", "checklist", "file", "diff", "code", "finding", "tool", "workflow"] },
          label: text(240, 1),
          text: text(4096),
          path: text(1024),
          value: { type: "number", minimum: 0, maximum: 100 },
          unit: text(240, 1),
          labels: list(text(240, 1), 24),
          series: list(shape({ label: text(240, 1), values: list({ type: "number", minimum: 0, maximum: 1e12 }, 24) }, ["label", "values"]), 4),
          points: list(shape({ label: text(240, 1), value: { type: "number", minimum: 0, maximum: 1e12 } }, ["label", "value"]), 24),
          items: list(shape({ label: text(240, 1), done: { type: "boolean" } }, ["label", "done"]), 24),
        }, ["kind", "label"]), 12),
        columns: list(text(120), 12),
        rows: list(list(text(1024), 12), 80),
        sections: list(shape({ title: text(120, 1), text: text(4096) }, ["title", "text"]), 16),
        fields: list(shape({ id: text(64, 1), label: text(120, 1), type: { type: "string", enum: ["text", "radio", "select", "checkbox"] }, options: list(text(240, 1), 12) }, ["id", "label"]), 16),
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
