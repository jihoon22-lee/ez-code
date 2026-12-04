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
      description: "Display a table, review, form, or panel of charts, metrics, checklists and workspace references in the local app. Include a plain-text fallback. A form waits for the user's answer.",
      input: shape({
        kind: { type: "string", enum: ["table", "review", "form", "panel"] },
        title: text(120, 1),
        layout: {type:"string",enum:["row","column"]},
        blocks:list(shape({kind:{type:"string",enum:["heading","text","markdown","card","badge","status","metric","progress","bar","line","series","pie","comparison","checklist","file","diff","code","finding","tool","workflow"]},label:text(240,1),text:text(4096),path:text(1024),value:{type:"number",minimum:0,maximum:100},
          unit:text(240,1),series:list(shape({label:text(240,1),points:list(shape({label:text(240,1),value:{type:"number",minimum:0,maximum:1e12}},["label","value"]),24)},["label","points"]),4),
      points:list(shape({label:text(240,1),value:{type:"number",minimum:0,maximum:1e12}},["label","value"]),24),
          items:list(shape({label:text(240,1),done:{type:"boolean"}},["label","done"]),24)
        },["kind","label"]),12),
        columns: list(text(120), 12),
        rows: list(list(text(1024), 12), 80),
        sections: list(shape({ title: text(120, 1), text: text(4096) }, ["title", "text"]), 16),
        fields: list(shape({ id: text(64, 1), label: text(120, 1), type:{type:"string",enum:["text","radio","select","checkbox"]},options:list(text(240,1),12) }, ["id", "label"]), 16),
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
