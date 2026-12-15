// Managed by ez-code Native Surface integration.
import { callSurfaceBroker, callSurfaceRemove } from "./transport.mjs";

const text = (maxLength, minLength = 0) => ({ type: "string", minLength, maxLength });
const list = (items, maxItems) => ({ type: "array", items, maxItems });
const shape = (properties, required) => ({ type: "object", properties, required, additionalProperties: false });
const slot = text(48, 1);

export default {
  id: "ez-code-native-surface-kit",
  async setup(host) {
    const origin = (context, place) => ({
      session: context.sessionID,
      message: context.messageID,
      directory: host.location.directory,
      call: context.id,
      ...place,
    });
    await host.tool.transform(editor => editor.add({
      name: "ez_surface",
      description: "Display a table, review, form, or panel of charts, metrics, checklists and workspace references in the local app. Include a plain-text fallback. A form waits for the user's answer. It shows in this session unless scope is \"workspace\" or \"project\": then it fills the named slot of this Workspace's or Project's panel (a later write to the slot replaces it), and its actions are buttons that send this session a prompt.",
      input: shape({
        scope: { type: "string", enum: ["session", "workspace", "project"] },
        slot,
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
        actions: list(shape({ id: text(64, 1), label: text(120, 1) }, ["id", "label"]), 4),
        fallback: text(8192, 1),
      }, ["kind", "title", "fallback"]),
      options: { codemode: false },
      async execute(input, context) {
        // Where the surface goes is not part of the document the app shows.
        const { scope, slot: name, actions, ...document } = input;
        const content = await callSurfaceBroker(origin(context, { scope, slot: name, actions }), document, context.signal);
        return { content };
      },
    }));
    await host.tool.transform(editor => editor.add({
      name: "ez_surface_remove",
      description: "Remove the surface shown in a slot of this Workspace's or Project's panel in the local app.",
      input: shape({
        scope: { type: "string", enum: ["workspace", "project"] },
        slot,
      }, ["scope", "slot"]),
      options: { codemode: false },
      async execute(input, context) {
        const content = await callSurfaceRemove(origin(context, { scope: input.scope, slot: input.slot }), undefined, context.signal);
        return { content };
      },
    }));
  },
};
