import { z } from "zod";

const id = z.string().min(1).max(512);
const detail = z.string().max(64_000);
const length = (value: string) => new TextEncoder().encode(value).length;
export const fileRef = z.object({ workspace: id, path: z.string().min(1).max(4096) }).strict();
export const step = z.object({ workspace: id, provider: id, model: id, agent: id }).strict();
const nodeKey = z.string().regex(/^[a-z][a-z0-9-]{0,23}$/);
const delegate = step.extend({ alias: nodeKey }).strict();
const node = step.extend({
  key: nodeKey, mode: z.enum(["write", "review"]), after: z.array(nodeKey).max(7),
  delegates: z.array(delegate).max(2),
}).strict();
const draftBase = z.object({
  source: id, goal: z.string().trim().min(1).refine((value) => length(value) <= 900),
  summary: z.string().trim().refine((value) => length(value) <= 4096), files: z.array(fileRef).max(6),
});
export const workflowDraft = draftBase.extend({ steps: z.array(step).min(1).max(4) }).strict();
export const workflowGraphDraft = draftBase.extend({ dag: z.array(node).min(1).max(8) }).strict();
export type GraphNode = z.infer<typeof node>;
export type Delegate = z.infer<typeof delegate>;
export type Draft = z.input<typeof workflowDraft>;
export type Destination = z.infer<typeof step>;
export type FileRef = z.infer<typeof fileRef>;

export const sessionScope = z.object({ session: id, project: id, workspace: id, provider: id, title: z.string() });
const snapshot = fileRef.extend({
  project: id, size: z.number().int().min(0).max(8192), sha256: z.string().regex(/^[a-f0-9]{64}$/), text: z.string().max(8192),
});
const selected = step.extend({
  index: z.number().int().min(0).max(8), project: id, directory: z.string(),
  crossProject: z.boolean(), usesPreviousResult: z.boolean(), returnRequiresApproval: z.boolean(),
  key: nodeKey.optional(), mode: z.enum(["write", "review"]).optional(), after: z.array(nodeKey).optional(),
  delegates: z.array(z.object({ alias: nodeKey, destination: step.extend({ project: id, directory: z.string() }).strip() })).optional(),
});
const previewBase = z.object({ preview: id, expiresAt: z.number(), crossProject: z.boolean() });
const result = z.object({ id, role: z.string(), text: detail });
export const previewSchema = previewBase.extend({
  scope: z.object({
    source: sessionScope, goal: detail, summary: detail, files: z.array(snapshot).max(6), steps: z.array(selected).min(1).max(8),
  }),
});
export const returnPreviewSchema = previewBase.extend({
  scope: z.object({ source: sessionScope, destination: sessionScope, result, truncated: z.boolean().optional() }),
});
const taskSchema = z.object({
  id, index: z.number(), destination: selected, session: id.optional(), status: z.string(),
  stage: z.string().optional(), evidence: z.string().optional(), result: result.optional(),
  truncated: z.boolean().optional(), returnRequired: z.boolean().optional(), returned: z.boolean().optional(),
});
const proposal = z.object({ id, task: id, goal: detail, destination: selected, approved: z.boolean() });
export const workflowSchema = z.object({
  id, source: sessionScope, goal: detail, status: z.string(), created: z.number(), updated: z.number(),
  tasks: z.array(taskSchema).max(8),
  parallel: z.boolean().optional(),
  composed: z.array(z.object({ task: id, key: nodeKey, status: z.string(), result: result.optional(), truncated: z.boolean().optional() })).optional(),
  proposals: z.array(proposal).optional(),
});
export const workflowList = z.object({ workflows: z.array(workflowSchema).max(128) });
export const workflowOutcome = z.object({ workflow: workflowSchema });
export type Preview = z.infer<typeof previewSchema>;
export type ReturnPreview = z.infer<typeof returnPreviewSchema>;
export type Workflow = z.infer<typeof workflowSchema>;
export type WorkflowTask = z.infer<typeof taskSchema>;
export type Proposal = z.infer<typeof proposal>;
