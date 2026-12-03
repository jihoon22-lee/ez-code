import { boundedJSON } from "./bounded-json";
import { z } from "zod";
import { basicCatalog } from "@a2ui/web_core/catalogs/basic/v1";

const id = z.string().min(1).max(200);
const text = z
  .object({
    id: z.literal("root"),
    component: z.literal("Text"),
    text: z.object({ "@path": z.literal("/status") }).strict(),
  })
  .strict();
const envelope = z.object({ version: z.literal("1.0") });
const schema = z
  .array(
    z.union([
      envelope
        .extend({
          createSurface: z
            .object({ surfaceId: id, catalogId: z.literal(basicCatalog.id) })
            .strict(),
        })
        .strict(),
      envelope
        .extend({
          updateComponents: z
            .object({ surfaceId: id, components: z.array(text).length(1) })
            .strict(),
        })
        .strict(),
      envelope
        .extend({
          updateDataModel: z
            .object({
              surfaceId: id,
              path: z.literal("/status"),
              value: z.string().max(200),
            })
            .strict(),
        })
        .strict(),
    ]),
  )
  .max(3);
export function statusEnvelopes(input: unknown, owner: string, delta: boolean) {
  const values = schema.parse(boundedJSON(input, { collection: 3, values: 64, depth: 8 }));
  const commands = values.map((v) =>
    "createSurface" in v
      ? "createSurface"
      : "updateComponents" in v
        ? "updateComponents"
        : "updateDataModel",
  );
  const expected = delta
    ? ["updateDataModel"]
    : ["createSurface", "updateComponents", "updateDataModel"];
  if (
    commands.join() !== expected.join() ||
    values.some(
      (v) =>
        ("createSurface" in v
          ? v.createSurface
          : "updateComponents" in v
            ? v.updateComponents
            : v.updateDataModel
        ).surfaceId !==
        "status-" + owner,
    )
  )
    throw new Error("유효하지 않은 상태 화면");
  return values;
}
