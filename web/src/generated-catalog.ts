import type { GeneratedEntry } from "./use-session-surfaces";
export { generatedEntry, type GeneratedEntry } from "./use-session-surfaces";
import { boundedJSON } from "./bounded-json";
import { z } from "zod";
import {
  choiceProps,
  panelModel,
  create,
  envelope,
  ezTableComponent,
  table,
  type WorkMessage,
} from "./WorkSurface";

const id = z.string().min(1).max(240);
const field = z
  .string()
  .regex(/^[A-Za-z][A-Za-z0-9_-]{0,31}$/)
  .refine(
    (value) => !["constructor", "prototype"].includes(value.toLowerCase()),
  );
const text = z
  .object({
    id,
    component: z.literal("Text"),
    variant: z.enum(["h2", "h3", "caption"]),
    text: z.string().min(1).max(4096),
  })
  .strict();
const root = z
  .object({
    id: z.literal("root"),
    component: z.literal("Column"),
    children: z.array(id).min(2).max(25),
  })
  .strict();
const binding = z
  .object({ "@path": z.string().startsWith("/values/").max(40) })
  .strict();
const input = z
  .object({
    id,
    component: z.literal("TextField"),
    label: z.string().min(1).max(240),
    value: binding,
  })
  .strict();
const choice = choiceProps
  .extend({ id, component: z.literal("EzChoice") })
  .strict();
const submit = z
  .object({
    id: z.literal("submit"),
    component: z.literal("Button"),
    child: z.literal("submit_label"),
    action: z
      .object({
        event: z
          .object({
            name: z.literal("submit"),
            context: z.record(field, binding),
          })
          .strict(),
      })
      .strict(),
  })
  .strict();
const components = envelope
  .extend({
    updateComponents: z
      .object({
        surfaceId: id,
        components: z
          .array(z.union([root, text, input, choice, submit, ezTableComponent]))
          .min(3)
          .max(27),
      })
      .strict(),
  })
  .strict();
const model = envelope
  .extend({
    updateDataModel: z
      .object({ surfaceId: id, path: z.literal("/table"), value: table })
      .strict(),
  })
  .strict();
const values = envelope
  .extend({
    updateDataModel: z
      .object({
        surfaceId: id,
        path: z.literal("/values"),
        value: z.record(field, z.enum(["", "false"])),
      })
      .strict(),
  })
  .strict();

const panelItem = z
  .object({
    id: z.string().regex(/^block_(?:[0-9]|1[01])$/),
    component: z.literal("EzDisplay"),
    block: z
      .object({ "@path": z.string().regex(/^\/blocks\/(?:[0-9]|1[01])$/) })
      .strict(),
  })
  .strict();
const layout = z
  .object({
    id: z.literal("layout"),
    component: z.enum(["Row", "Column"]),
    children: z.array(panelItem.shape.id).min(1).max(12),
  })
  .strict();
const panelComponents = envelope
  .extend({
    updateComponents: z
      .object({
        surfaceId: id,
        components: z
          .array(z.union([root, text, layout, panelItem]))
          .min(4)
          .max(15),
      })
      .strict(),
  })
  .strict();
export function panelMessages(
  payload: unknown[],
  entry: Pick<GeneratedEntry, "id" | "session" | "title" | "state">,
  owner: string,
): WorkMessage[] {
  if (
    payload.length !== 3 ||
    owner !== entry.session ||
    entry.state !== "ready"
  )
    throw Error("화면 소유 범위가 다릅니다.");
  const first = create.parse(payload[0]),
    second = panelComponents.parse(payload[1]),
    third = panelModel.parse(payload[2]);
  const [column, heading, row, ...items] = second.updateComponents.components;
  const rootColumn = root.parse(column),
    title = text.parse(heading),
    group = layout.parse(row);
  if (
    first.createSurface.surfaceId !== entry.id ||
    second.updateComponents.surfaceId !== entry.id ||
    third.updateDataModel.surfaceId !== entry.id ||
    rootColumn.children.join(",") !== "title,layout" ||
    rootColumn.children.length !== 2 ||
    title.id !== "title" ||
    title.variant !== "h2" ||
    title.text !== entry.title ||
    group.children.length !== items.length ||
    items.length !== third.updateDataModel.value.length ||
    !items.every((v, i) => {
      const c = panelItem.parse(v);
      return (
        c.id === "block_" + i &&
        group.children[i] === c.id &&
        c.block["@path"] === "/blocks/" + i
      );
    })
  )
    throw Error("구성 요소와 데이터 경로가 다릅니다.");
  return [first, second, third];
}
export function generatedMessages(
  entry: GeneratedEntry,
  owner: string,
): { messages: WorkMessage[]; fields: string[] } {
  const require = (condition: unknown) => {
    if (!condition) throw Error("유효하지 않은 세션 화면");
  };
  const { id, kind, state, title, fallback } = entry;
  const payload = z
    .array(z.unknown())
    .min(2)
    .max(3)
    .parse(boundedJSON(entry.messages, { values: 4096, depth: 12 }));
  if (kind === "panel")
    return { messages: panelMessages(payload, entry, owner), fields: [] };
  const createMessage = create.parse(payload[0]);
  const updateMessage = components.parse(payload[1]);
  const [column, heading, ...rest] = updateMessage.updateComponents.components;
  const retiredFallback =
    kind === "form" && state !== "pending" ? rest.pop() : undefined;
  const children = updateMessage.updateComponents.components
    .slice(1)
    .filter((item) => item.id !== "submit_label");
  require(
    entry.session === owner &&
      createMessage.createSurface.surfaceId === id &&
      updateMessage.updateComponents.surfaceId === id &&
      column.component === "Column" &&
      column.children.length === children.length &&
      column.children.every((child, index) => child === children[index].id) &&
      new Set(updateMessage.updateComponents.components.map((item) => item.id))
        .size === updateMessage.updateComponents.components.length &&
      heading.component === "Text" &&
      heading.id === "title" &&
      heading.variant === "h2" &&
      heading.text === title &&
      (!(kind === "form" && state !== "pending") ||
        (retiredFallback?.component === "Text" &&
          retiredFallback.id === "fallback" &&
          retiredFallback.variant === "caption" &&
          retiredFallback.text === fallback)) &&
      (state === "ready" || kind === "form"),
  );
  const messages: WorkMessage[] = [createMessage, updateMessage];
  const active = kind === "form" && state === "pending";
  require(payload.length === (kind === "table" || active ? 3 : 2));
  if (kind === "table") {
    const data = model.parse(payload[2]);
    require(
      rest.length === 1 &&
        rest[0].component === "EzTable" &&
        rest[0].id === "table" &&
        data.updateDataModel.surfaceId === id,
    );
    require(
      data.updateDataModel.value.columns.length <= 8 &&
        data.updateDataModel.value.rows.length > 0 &&
        data.updateDataModel.value.rows.length <= 24,
    );
    messages.push(data);
  }
  if (kind === "review") {
    require(rest.length >= 2 && rest.length <= 24 && rest.length % 2 === 0);
    rest.forEach((item, index) => {
      const title = index % 2 === 0;
      const position = Math.floor(index / 2);
      require(
        item.component === "Text" &&
          item.variant === (title ? "h3" : "caption") &&
          item.id === (title ? "section_title_" : "section_text_") + position,
      );
    });
  }
  if (kind === "form" && !active) require(rest.length === 0);
  const fields: string[] = [];
  if (active) {
    require(entry.version && rest.length >= 3 && rest.length <= 10);
    const button = submit.parse(rest.pop());
    const label = text.parse(rest.pop());
    require(
      label.id === "submit_label" &&
        label.variant === "caption" &&
        label.text === "보내기",
    );
    for (const item of rest) {
      const parsed =
        item.component === "EzChoice" ? choice.parse(item) : input.parse(item);
      const key = field.parse(parsed.value["@path"].slice("/values/".length));
      require(
        parsed.id === "field_" + fields.length &&
          parsed.value["@path"] === "/values/" + key,
      );
      require(!fields.includes(key));
      if (parsed.component === "EzChoice")
        require(
          parsed.field === key &&
            (parsed.type === "checkbox"
              ? !parsed.options.length
              : parsed.options.length &&
                new Set(parsed.options).size === parsed.options.length),
        );
      fields.push(key);
    }
    const data = values.parse(payload[2]);
    rest.forEach((control, i) =>
      require(
        data.updateDataModel.value[fields[i]] ===
          (control.component === "EzChoice" && control.type === "checkbox"
            ? "false"
            : ""),
      ),
    );
    const context = button.action.event.context;
    require(
      data.updateDataModel.surfaceId === id &&
        Object.keys(data.updateDataModel.value).length === fields.length &&
        Object.keys(context).length === fields.length &&
        fields.every(
          (key) =>
            Object.hasOwn(data.updateDataModel.value, key) &&
            context[key]?.["@path"] === "/values/" + key,
        ),
    );
    messages.push(data);
  }
  return { messages, fields };
}
