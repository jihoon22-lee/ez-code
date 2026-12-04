import { boundedJSON } from "./bounded-json";
import { createContext, useContext, useEffect, useId, useRef, useState } from "react";
import {
  A2uiSurface,
  useSignalValue,
  createComponentImplementation,
} from "@a2ui/react";
import { MessageProcessor, STRICT_VALIDATION } from "@a2ui/web_core";
import { basicCatalog } from "@a2ui/web_core/catalogs/basic/v1";
import { z } from "zod";
import { DisplayBlock, blockSchema } from "./DisplayBlock";
import { LocalMarkdown } from "./LocalMarkdown";

const workCatalogID = "urn:ez-code:a2ui:catalog:v1";
export const table = z
  .object({
    columns: z.array(z.string().max(240)).min(1).max(12),
    rows: z.array(z.array(z.string().max(2048)).max(12)).max(80),
  })
  .strict()
  .refine(({ columns, rows }) =>
    rows.every((row) => row.length === columns.length),
  );
const path = <S extends string>(value: S) =>
  z.object({ "@path": z.literal(value) }).strict();
const ezTable = createComponentImplementation(
  {
    name: "EzTable",
    schema: z
      .object({
        columns: z.union([
          table.innerType().shape.columns,
          path("/table/columns"),
        ]),
        rows: z.union([table.innerType().shape.rows, path("/table/rows")]),
      })
      .strict(),
  },
  ({ props }) => {
    const result = table.safeParse({
      columns: props.columns,
      rows: props.rows,
    });
    if (!result.success) return null;
    const { columns, rows } = result.data;
    return (
      <div
        className="work-surface-table"
        tabIndex={0}
        role="region"
        aria-label="표"
      >
        <table>
          <thead>
            <tr>
              {columns.map((column, index) => (
                <th scope="col" key={index}>
                  {column}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((row, index) => (
              <tr key={index}>
                {row.map((cell, col) => (
                  <td key={col}>{cell}</td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    );
  },
);
const ReviewText = createContext(false);
const catalogText = createComponentImplementation(
  {
    name: "Text",
    schema: z
      .object({ text: z.string(), variant: z.enum(["h2", "h3", "caption"]) })
      .strict(),
  },
  ({ props }) => {
    const review = useContext(ReviewText);
    const value = typeof props.text === "string" ? props.text : "";
    if (props.variant === "h2") return <h2>{value}</h2>;
    if (props.variant === "h3") return <h3>{value}</h3>;
    if (review) return <LocalMarkdown text={value} mode="review" />;
    return <p className="work-surface-fallback">{value}</p>;
  },
);
const blockBinding = z
  .object({ "@path": z.string().regex(/^\/blocks\/(?:[0-9]|1[01])$/) })
  .strict();
const display = createComponentImplementation(
  {
    name: "EzDisplay",
    schema: z.object({ block: z.union([blockBinding, blockSchema]) }).strict(),
  },
  ({ props }) => {
    const parsed = blockSchema.safeParse(props.block);
    return parsed.success ? <DisplayBlock block={parsed.data} /> : null;
  },
);
export const choiceProps = z
  .object({
    label: z.string().min(1).max(240),
    field: z.string().regex(/^[A-Za-z][A-Za-z0-9_-]{0,31}$/),
    type: z.enum(["radio", "select", "checkbox"]),
    options: z.array(z.string().min(1).max(240)).max(12),
    value: z
      .object({
        "@path": z.string().regex(/^\/values\/[A-Za-z][A-Za-z0-9_-]{0,31}$/),
      })
      .strict(),
  })
  .strict();
const choice = createComponentImplementation(
  { name: "EzChoice", schema: choiceProps },
  ({ props, context }) => {
    const { label, field, type, options } = props;
    const groupName = useId();
    const value =
      useSignalValue(
        context.dataContext.dataModel.getSignal<string>("/values/" + field),
      ) ?? "";
    const set = (v: string) => context.dataContext.set("/values/" + field, v);
    if (type === "checkbox")
      return (
        <label>
          <input
            type="checkbox"
            checked={value === "true"}
            onChange={(e) => set(String(e.target.checked))}
          />{" "}
          {label}
        </label>
      );
    if (type === "radio")
      return (
        <fieldset className="catalog-options">
          <legend>{label}</legend>
          {options.map((o: string) => (
            <label key={o}>
              <input
                type="radio"
                name={groupName}
                checked={value === o}
                onChange={() => set(o)}
              />{" "}
              {o}
            </label>
          ))}
        </fieldset>
      );
    return (
      <label>
        {label}
        <select value={value} onChange={(e) => set(e.target.value)}>
          <option value="">선택하세요</option>
          {options.map((o: string) => (
            <option key={o}>{o}</option>
          ))}
        </select>
      </label>
    );
  },
);
const catalog = basicCatalog.derive({
  catalogId: workCatalogID,
  components: [
    "Column",
    "Row",
    display,
    choice,
    catalogText,
    "Button",
    "TextField",
    ezTable,
  ],
  functions: [],
});
const id = z.string().min(1).max(240);
export const envelope = z.object({ version: z.literal("1.0") });
export const panelModel = envelope
  .extend({
    updateDataModel: z
      .object({
        surfaceId: id,
        path: z.literal("/blocks"),
        value: z.array(blockSchema).min(1).max(12),
      })
      .strict(),
  })
  .strict();
export const create = envelope
  .extend({
    createSurface: z
      .object({ surfaceId: id, catalogId: z.literal(workCatalogID) })
      .strict(),
  })
  .strict();
export const ezTableComponent = z
  .object({
    id: z.enum(["root", "table"]),
    component: z.literal("EzTable"),
    columns: path("/table/columns"),
    rows: path("/table/rows"),
  })
  .strict();
const tableComponents = envelope
  .extend({
    updateComponents: z
      .object({ surfaceId: id, components: z.tuple([ezTableComponent]) })
      .strict(),
  })
  .strict();
const tableModel = envelope
  .extend({
    updateDataModel: z
      .object({ surfaceId: id, path: z.literal("/table"), value: table })
      .strict(),
  })
  .strict();
const tableDelta = envelope
  .extend({
    updateDataModel: z
      .object({
        surfaceId: id,
        path: z.literal("/table/rows"),
        value: table.innerType().shape.rows,
      })
      .strict(),
  })
  .strict();

export type WorkMessage = import("@a2ui/web_core").ProcessableMessage;
export function tableMessages(
  input: unknown,
  owner: string,
  previous?: readonly WorkMessage[],
): WorkMessage[] {
  if (!Array.isArray(input) || input.length !== (previous ? 1 : 3))
    throw Error("표 화면이 올바르지 않습니다.");
  boundedJSON(input, { values: 4096, depth: 12 });
  const base = previous ?? input;
  const first = create.parse(base[0]);
  const second = tableComponents.parse(base[1]);
  const third = tableModel.parse(base[2]);
  if (
    [
      first.createSurface.surfaceId,
      second.updateComponents.surfaceId,
      third.updateDataModel.surfaceId,
    ].some((id) => id !== owner)
  ) {
    throw Error("화면 소유 범위가 다릅니다.");
  }
  if (second.updateComponents.components[0].id !== "root")
    throw Error("표 화면의 루트가 올바르지 않습니다.");
  if (!previous) return [first, second, third];
  const { updateDataModel: delta } = tableDelta.parse(input[0]);
  if (delta.surfaceId !== owner) throw Error("화면 소유 범위가 다릅니다.");
  return [
    first,
    second,
    tableModel.parse({
      ...third,
      updateDataModel: {
        ...third.updateDataModel,
        value: { ...third.updateDataModel.value, rows: delta.value },
      },
    }),
  ];
}

function changedModel(
  before: readonly WorkMessage[],
  after: readonly WorkMessage[],
): WorkMessage[] | undefined {
  if (
    before.length !== after.length ||
    JSON.stringify(before.slice(0, 2)) !== JSON.stringify(after.slice(0, 2))
  )
    return;
  const changes: WorkMessage[] = [];
  for (let i = 2; i < after.length; i++) {
    if (JSON.stringify(before[i]) === JSON.stringify(after[i])) continue;
    const oldPanel = panelModel.safeParse(before[i]),
      newPanel = panelModel.safeParse(after[i]);
    if (oldPanel.success && newPanel.success) {
      const old = oldPanel.data.updateDataModel,
        next = newPanel.data.updateDataModel;
      if (
        old.surfaceId !== next.surfaceId ||
        old.value.length !== next.value.length
      )
        return;
      next.value.forEach((block, index) => {
        if (JSON.stringify(block) !== JSON.stringify(old.value[index]))
          changes.push({
            version: "1.0",
            updateDataModel: {
              surfaceId: next.surfaceId,
              path: "/blocks/" + index,
              value: block,
            },
          });
      });
      continue;
    }
    const oldTable = tableModel.safeParse(before[i]);
    const nextTable = tableModel.safeParse(after[i]);
    if (!oldTable.success || !nextTable.success) return;
    const oldData = oldTable.data.updateDataModel;
    const data = nextTable.data.updateDataModel;
    if (
      data.surfaceId !== oldData.surfaceId ||
      JSON.stringify(data.value.columns) !==
        JSON.stringify(oldData.value.columns)
    )
      return;
    changes.push(
      tableDelta.parse({
        version: "1.0",
        updateDataModel: {
          surfaceId: data.surfaceId,
          path: "/table/rows",
          value: data.value.rows,
        },
      }),
    );
  }
  return changes;
}

type Processor = MessageProcessor<import("@a2ui/react").ReactCatalogComponent>;
type WorkAction = ConstructorParameters<typeof MessageProcessor>[1];
type InstalledSurface = {
  id: string;
  processor: Processor;
  messages: readonly WorkMessage[];
  action?: WorkAction;
};

export function WorkSurface({
  id,
  messages,
  fallback,
  onAction,
  draft,
  review = false,
}: {
  id: string;
  messages: readonly WorkMessage[];
  fallback: string;
  review?: boolean;
  draft?: { key: string; version?: string; fields: readonly string[] };
  onAction?: WorkAction;
}) {
  const installed = useRef<InstalledSurface | undefined>(undefined);
  const [current, setCurrent] = useState<InstalledSurface>();
  const [failed, setFailed] = useState(false);
  useEffect(
    () => () => {
      installed.current?.processor.dispose();
      installed.current = undefined;
    },
    [],
  );
  useEffect(() => {
    const previous = installed.current;
    const changes =
      previous?.id === id && previous.action === onAction
        ? changedModel(previous.messages, messages)
        : undefined;
    if (previous && changes !== undefined) {
      const errors = previous.processor.processMessagesWithErrors(changes);
      if (errors.length === 0) {
        previous.messages = messages;
        return;
      }
    }
    previous?.processor.dispose();
    installed.current = undefined;
    const processor = new MessageProcessor([catalog], onAction, {
      validationConfig: { ...STRICT_VALIDATION, targetVersion: "1.0" },
    });
    try {
      const errors = processor.processMessagesWithErrors(messages);
      if (errors.length || !processor.getSurface(id))
        throw Error("화면을 열 수 없습니다.");
      const next = { id, messages, processor, action: onAction };
      installed.current = next;
      setCurrent(next);
      setFailed(false);
    } catch {
      processor.dispose();
      setCurrent(undefined);
      setFailed(true);
    }
  }, [id, messages, onAction]);
  const surface =
    current?.id === id && current.action === onAction
      ? current.processor.getSurface(id)
      : undefined;
  useEffect(() => {
    if (!surface || !draft) return;
    const { key, version, fields } = draft;
    if (!version) {
      try {
        sessionStorage.removeItem(key);
      } catch {}
      return;
    }
    const model = surface.dataModel;
    const saved: Record<string, string> = Object.create(null);
    try {
      const raw = sessionStorage.getItem(key);
      const stored = raw && raw.length <= 40000 ? JSON.parse(raw) : undefined;
      if (
        stored?.version === version &&
        stored.values &&
        typeof stored.values === "object"
      ) {
        for (const field of fields) {
          const value = stored.values[field];
          if (
            typeof value === "string" &&
            new TextEncoder().encode(value).length <= 1024
          )
            model.set("/values/" + field, value);
        }
      }
    } catch {
      /* Storage is optional in private browsing. */
    }
    for (const field of fields)
      saved[field] = String(model.get("/values/" + field) ?? "");
    const subscriptions = fields.map((field) =>
      model.subscribe<string>("/values/" + field, (value) => {
        if (
          typeof value === "string" &&
          new TextEncoder().encode(value).length <= 1024
        )
          saved[field] = value;
        else delete saved[field];
        try {
          sessionStorage.setItem(
            key,
            JSON.stringify({ version, values: saved }),
          );
        } catch {}
      }),
    );
    return () =>
      subscriptions.forEach((subscription) => subscription.unsubscribe());
  }, [surface, draft?.key, draft?.version, draft?.fields]);
  return surface ? (
    <ReviewText.Provider value={review}>
      <A2uiSurface surface={surface} />
    </ReviewText.Provider>
  ) : (
    <p className="work-surface-fallback">{failed ? fallback : "불러오는 중"}</p>
  );
}
