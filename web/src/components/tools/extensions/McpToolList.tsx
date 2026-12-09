import { useState } from "react";
import { ChevronRight, Wrench } from "lucide-react";
import { schemaFields, type McpTool } from "../../../lib/extensions";
import { cn } from "../../../lib/utils";

export function McpToolList({ tools, dense = false }: { tools: McpTool[]; dense?: boolean }) {
  if (tools.length === 0) {
    return <p className="px-1 py-2 text-[12px] text-faint">이 서버는 도구를 제공하지 않습니다.</p>;
  }
  return (
    <ul className={cn("divide-y divide-border rounded-md border border-border bg-bg/60", dense && "max-h-64 overflow-y-auto")}>
      {tools.map((tool, i) => (
        <ToolRow key={`${tool.name}-${i}`} tool={tool} />
      ))}
    </ul>
  );
}

function ToolRow({ tool }: { tool: McpTool }) {
  const [open, setOpen] = useState(false);
  const fields = schemaFields(tool.inputSchema);
  return (
    <li className="px-2.5 py-2">
      <div className="flex items-start gap-2">
        <Wrench size={12} className="mt-[3px] shrink-0 text-faint" aria-hidden />
        <div className="min-w-0 flex-1">
          <div className="flex flex-wrap items-baseline gap-x-2">
            <span className="font-mono text-[12px] font-medium text-text break-all">{tool.name}</span>
            {tool.title && tool.title !== tool.name && <span className="text-[11.5px] text-dim">{tool.title}</span>}
          </div>
          {tool.description && <p className="mt-0.5 text-[11.5px] leading-snug text-dim line-clamp-3">{tool.description}</p>}
          {fields.length > 0 && (
            <button
              type="button"
              aria-expanded={open}
              onClick={() => setOpen((v) => !v)}
              className="mt-1 inline-flex items-center gap-1 rounded text-[11px] text-faint hover:text-text cursor-pointer"
            >
              <ChevronRight size={11} className={cn("transition-transform", open && "rotate-90")} aria-hidden />
              입력 {fields.length}개
            </button>
          )}
          {open && (
            <dl className="mt-1 space-y-1 border-l border-border2 pl-2.5">
              {fields.map((field) => (
                <div key={field.name} className="text-[11.5px]">
                  <dt className="flex flex-wrap items-baseline gap-1.5">
                    <span className="font-mono text-text">{field.name}</span>
                    <span className="font-mono text-cyan">{field.type}</span>
                    {field.required && <span className="text-warning">필수</span>}
                  </dt>
                  {field.description && <dd className="text-faint leading-snug">{field.description}</dd>}
                </div>
              ))}
            </dl>
          )}
        </div>
      </div>
    </li>
  );
}
