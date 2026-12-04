import { Reference, relativeReference } from "./WorkspaceReference";
import { z } from "zod";
import { LocalMarkdown } from "./LocalMarkdown";

const label = z.string().trim().min(1).max(240);
const body = z.string().max(4096);
const sample = z
  .object({ label, value: z.number().finite().min(0).max(1e12) })
  .strict();
const seriesBlock = z.object({kind:z.literal("series"),label,unit:label,series:z.array(z.object({
  label,points:z.array(sample).min(1).max(24)
}).strict()).min(1).max(4)}).strict().refine(b=>new Set(b.series.map(s=>s.label)).size===b.series.length && b.series.every(s=>
  s.points.length===b.series[0].points.length && s.points.every((p,i)=>p.label===b.series[0].points[i].label)));
export const blockSchema = z.union([
  seriesBlock,
  z
    .object({
      kind: z.enum([
        "heading",
        "text",
        "markdown",
        "card",
        "badge",
        "status",
        "metric",
        "finding",
        "tool",
        "workflow",
      ]),
      label,
      text: body.optional(),
    })
    .strict(),
  z
    .object({
      kind: z.literal("progress"),
      label,
      value: z.number().min(0).max(100),
    })
    .strict(),
  z
    .object({
      kind: z.enum(["bar", "line", "pie", "comparison"]),
      label,
      points: z.array(sample).min(1).max(24),
    })
    .strict(),
  z
    .object({
      kind: z.literal("checklist"),
      label,
      items: z
        .array(z.object({ label, done: z.boolean() }).strict())
        .min(1)
        .max(24),
    })
    .strict(),
  z
    .object({
      kind: z.enum(["file", "diff", "code"]),
      label,
      path: z.string().refine((p) => !!relativeReference(p)),
    })
    .strict(),
]);
type Block = z.infer<typeof blockSchema>;
function Plot({
  kind,
  points,
}: {
  kind: "bar" | "line" | "pie" | "comparison";
  points: z.infer<typeof sample>[];
}) {
  const maximum = Math.max(...points.map((p) => p.value), 1);
  const total = points.reduce((sum, p) => sum + p.value, 0);
  const width = 240,
    height = 80;
  const x = (i: number) =>
    4 + ((width - 8) * i) / Math.max(1, points.length - 1);
  const y = (value: number) => height - 4 - ((height - 8) * value) / maximum;
  let offset = 0;
  return (
    <>
      <svg
        aria-hidden="true"
        viewBox={"0 0 " + width + " " + height}
        className={"catalog-plot plot-" + kind}
      >
        {kind === "line" ? (
          <>
            <polyline
              points={points.map((p, i) => x(i) + "," + y(p.value)).join(" ")}
              fill="none"
              stroke="currentColor"
              strokeWidth="2"
            />
            {points.map((p, i) => (
              <circle
                key={i}
                cx={x(i)}
                cy={y(p.value)}
                r="2.5"
                fill="currentColor"
              />
            ))}
          </>
        ) : kind === "pie" ? (
          points.map((p, i) => {
            const length = total ? (100 * p.value) / total : 0;
            const start = offset;
            offset += length;
            return (
              <circle
                key={i}
                cx="120"
                cy="40"
                r="26"
                pathLength="100"
                fill="none"
                strokeWidth="22"
                stroke={"var(--series-" + (i % 6) + ")"}
                strokeDasharray={length + " " + (100 - length)}
                strokeDashoffset={-start}
                transform="rotate(-90 120 40)"
              />
            );
          })
        ) : (
          points.map((p, i) => (
            <rect
              key={i}
              x={(i * width) / points.length + 1}
              width={Math.max(1, width / points.length - 2)}
              y={y(p.value)}
              height={height - 4 - y(p.value)}
              fill={"var(--series-" + (i % 6) + ")"}
            />
          ))
        )}
      </svg>
      <dl className="plot-values">
        {points.map((p, i) => (
          <div key={i}>
            <dt>{p.label}</dt>
            <dd>{p.value.toLocaleString("ko-KR")}</dd>
          </div>
        ))}
      </dl>
    </>
  );
}
export function DisplayBlock({ block }: { block: Block }) {
  if (block.kind==="series") {
    const maximum=Math.max(...block.series.flatMap(s=>s.points.map(p=>p.value)),1);
    return <figure className="catalog-chart"><figcaption>{block.label} · {block.unit}</figcaption>
      <svg aria-hidden="true" viewBox="0 0 240 80">{block.series.map((s,n)=><polyline key={s.label}
        points={s.points.map((p,i)=>(4+232*i/Math.max(1,s.points.length-1))+","+(76-72*p.value/maximum)).join(" ")}
        fill="none" stroke={"var(--series-"+n+")"} strokeWidth="2"/>)}</svg>
      <table><caption>{block.unit}</caption><thead><tr><th scope="col">항목</th>{block.series.map((s,n)=><th key={s.label} scope="col"><i style={{backgroundColor:"var(--series-"+n+")"}} className="series-key"/>{s.label}</th>)}</tr></thead>
      <tbody>{block.series[0].points.map((p,i)=><tr key={i}><th scope="row">{p.label}</th>{block.series.map(s=><td key={s.label}>{s.points[i].value}</td>)}</tr>)}</tbody></table></figure>;
  }
  if ("points" in block)
    return (
      <figure className="catalog-chart">
        <figcaption>{block.label}</figcaption>
        <Plot kind={block.kind} points={block.points} />
      </figure>
    );
  if ("items" in block)
    return (
      <section>
        <h3>{block.label}</h3>
        <ul className="catalog-checklist">
          {block.items.map((item, i) => (
            <li key={i}>
              <span aria-label={item.done ? "완료" : "미완료"}>
                {item.done ? "☑" : "☐"}
              </span>{" "}
              {item.label}
            </li>
          ))}
        </ul>
      </section>
    );
  if ("path" in block)
    return (
      <Reference
        path={block.path}
        diff={block.kind === "diff"}
        label={block.label + " · " + block.path}
      />
    );
  if ("value" in block)
    return (
      <label className="catalog-progress">
        {block.label} <strong>{block.value}%</strong>
        <progress max={100} value={block.value} />
      </label>
    );
  if (block.kind === "heading") return <h3>{block.label}</h3>;
  if (block.kind === "markdown")
    return (
      <section>
        <h3>{block.label}</h3>
        <LocalMarkdown mode="conversation" text={block.text ?? ""} />
      </section>
    );
  if (block.kind === "metric")
    return (
      <dl className="catalog-metric">
        <dt>{block.label}</dt>
        <dd>{block.text}</dd>
      </dl>
    );
  return (
    <section className={"catalog-" + block.kind}>
      <strong>{block.label}</strong>
      {block.text && <p>{block.text}</p>}
    </section>
  );
}
