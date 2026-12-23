// Managed by ez-code Native Surface integration.
import projectTools from "./tools.mjs";
import { callProjectTool, callSurfaceBroker, callSurfaceRemove } from "./transport.mjs";

const text = (maxLength, minLength = 0) => ({ type: "string", minLength, maxLength });
const list = (items, maxItems) => ({ type: "array", items, maxItems });
const shape = (properties, required) => ({ type: "object", properties, required, additionalProperties: false });
const slot = text(48, 1);

const cardAction = shape({
  id: text(64, 1),
  label: text(120, 1),
  mode: { type: "string", enum: ["send", "queue", "prefill"] },
  text: text(2048),
  variant: { type: "string", enum: ["primary", "secondary", "destructive"] },
}, ["id", "label"]);

const blockShape = {
  type: "object",
  properties: {
    kind: {
      type: "string",
      enum: [
        "heading", "text", "markdown", "card", "badge", "status", "metric", "progress",
        "bar", "line", "series", "pie", "comparison", "checklist", "file", "diff", "code",
        "finding", "tool", "workflow", "mermaid", "tabs", "details", "grid",
        "slider", "choice", "toggle", "editable_table", "plan", "decision", "actions",
      ],
    },
    label: text(240, 1),
    text: text(16384),
    expr: text(512),
    bind: text(64, 1),
    tone: { type: "string", enum: ["neutral", "good", "warn", "bad", "info"] },
    severity: { type: "string", enum: ["critical", "high", "medium", "low", "info"] },
    path: text(1024),
    line: { type: "integer", minimum: 0, maximum: 1000000 },
    code: text(16384),
    language: text(64, 1),
    fix: text(4096),
    value: { type: "number", minimum: 0, maximum: 100 },
    min: { type: "number" },
    max: { type: "number" },
    step: { type: "number" },
    unit: text(240, 1),
    options: list(text(240, 1), 12),
    multiselect: { type: "boolean" },
    keys: list(text(64, 1), 8),
    criteria: list(text(240, 1), 8),
    decisionOptions: list(shape({
      name: text(240, 1),
      scores: list({ type: "number", minimum: 1, maximum: 5 }, 8),
      pros: list(text(240, 1), 8),
      cons: list(text(240, 1), 8),
    }, ["name", "scores"]), 8),
    planSteps: list(shape({
      title: text(240, 1),
      detail: text(1024),
      files: list(text(1024, 1), 12),
      risk: { type: "string", enum: ["low", "medium", "high"] },
      estimate: text(64),
    }, ["title"]), 16),
    actions: list(cardAction, 8),
    submitLabel: text(120, 1),
    labels: list(text(240, 1), 24),
    series: list(shape({ label: text(240, 1), values: list({ type: "number", minimum: 0, maximum: 1e12 }, 24) }, ["label", "values"]), 4),
    points: list(shape({ label: text(240, 1), value: { type: "number", minimum: 0, maximum: 1e12 } }, ["label", "value"]), 24),
    items: list(shape({ label: text(240, 1), done: { type: "boolean" } }, ["label", "done"]), 24),
    steps: list(shape({ title: text(240, 1), detail: text(1024), status: { type: "string", enum: ["done", "current", "running", "blocked", "pending"] } }, ["title"]), 24),
    tabs: list({ type: "object", properties: { label: text(240, 1), blocks: { type: "array", items: { type: "object" } } }, required: ["label", "blocks"] }, 8),
    blocks: { type: "array", items: { type: "object" } },
    open: { type: "boolean" },
    columns: { type: "integer", minimum: 1, maximum: 4 },
  },
  required: ["kind", "label"],
  additionalProperties: false,
};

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
      description: "Display an interactive A2UI table, review, blocking form, or rich panel (SVG charts, metrics, findings, workflows, mermaid diagrams, tabs/details/grid, reactive $state sliders/choices/editable tables, plans, weighted decisions) in ez-code. Include a plain-text fallback. For non-blocking inline cards in normal chat prose, fenced ```a2ui JSON and ```mermaid blocks also render directly. Use scope=\"workspace\" or \"project\" with slot to pin/update a Workspace or Project panel.",
      input: shape({
        scope: { type: "string", enum: ["session", "workspace", "project"] },
        slot,
        kind: { type: "string", enum: ["table", "review", "form", "panel"] },
        title: text(120, 1),
        layout: { type: "string", enum: ["row", "column", "grid"] },
        state: { type: "object" },
        blocks: list(blockShape, 24),
        columns: list(text(120), 12),
        rows: list(list(text(1024), 12), 80),
        sections: list(shape({ title: text(120, 1), text: text(4096) }, ["title", "text"]), 16),
        fields: list(shape({
          id: text(64, 1),
          label: text(120, 1),
          type: { type: "string", enum: ["text", "textarea", "radio", "select", "multiselect", "checkbox", "slider"] },
          options: list(text(240, 1), 12),
          min: { type: "number" },
          max: { type: "number" },
          step: { type: "number" },
          required: { type: "boolean" },
        }, ["id", "label"]), 16),
        actions: list(shape({ id: text(64, 1), label: text(120, 1), mode: { type: "string", enum: ["send", "queue", "prefill"] }, text: text(2048), variant: { type: "string", enum: ["primary", "secondary", "destructive"] } }, ["id", "label"]), 8),
        fallback: text(8192, 1),
      }, ["kind", "title", "fallback"]),
      options: { codemode: false },
      async execute(input, context) {
        // Where the surface goes is not part of the document the app shows.
        const { scope, slot: name, actions, ...document } = input;
        const scoped = scope === "workspace" || scope === "project";
        if (!scoped && actions) document.actions = actions;
        const scopedActions = scoped && Array.isArray(actions)
          ? actions.slice(0, 4).map(({ id, label }) => ({ id, label }))
          : undefined;
        const content = await callSurfaceBroker(origin(context, { scope, slot: name, ...(scopedActions ? { actions: scopedActions } : {}) }), document, context.signal);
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
    // The tasks and notes of the Project: tools.mjs is written by the Daemon,
    // from the one definition all its ways to agents share.
    for (const { name, description, input: schema } of projectTools) {
      await host.tool.transform(editor => editor.add({
        name,
        description,
        input: schema,
        options: { codemode: false },
        async execute(input, context) {
          return { content: await callProjectTool(origin(context, { tool: name, input }), context.signal) };
        },
      }));
    }
  },
};
