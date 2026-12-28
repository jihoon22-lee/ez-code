// What an open task is tied to besides sessions: a Workspace, issues, pull
// requests and notes.
import { useMemo, useState, type FormEvent, type ReactNode } from "react";
import { CircleDot, ExternalLink, FolderGit2, GitPullRequest, Plus, StickyNote, X } from "lucide-react";
import type { Task, TaskLink } from "../../lib/work";
import { useGitHubHosts } from "../../store/github-hosts";
import { useAppStore } from "../../store/app-store";
import { useUI } from "../../store/ui-store";
import { useWork } from "../../store/work";
import { Button, Input, Select } from "../../ui/primitives";
import { Section, Trouble } from "./detail-parts";
import { readRepoItem, repoItemAddress } from "./link-target";
import type { Outcome, TaskEditor } from "./task-editor";
import { LINK_KIND } from "./task-history";

const ICON = { workspace: FolderGit2, issue: CircleDot, pr: GitPullRequest, note: StickyNote } as const;
type LinkKind = keyof typeof ICON;
type ShownLink = TaskLink & { kind: LinkKind };

const said = (outcome: Outcome<unknown>) => ("problem" in outcome ? outcome.problem : "");

export function TaskLinks({ task, editor, project }: { task: Task; editor: TaskEditor; project: string }) {
  const [adding, setAdding] = useState(false);
  const [problem, setProblem] = useState("");
  const links = task.links.filter((l): l is ShownLink => l.kind in ICON);
  return (
    <Section
      title="연결"
      extra={
        !adding && (
          <Button size="xs" variant="ghost" className="touch-hit" onClick={() => setAdding(true)}>
            <Plus size={12} aria-hidden /> 연결 추가
          </Button>
        )
      }
    >
      {links.length > 0 && (
        <ul>
          {links.map((link) => (
            <LinkRow key={`${link.kind} ${link.target}`} link={link} project={project} onRemove={async () => setProblem(said(await editor.unlink(link)))} />
          ))}
        </ul>
      )}
      {links.length === 0 && !adding && <p className="text-[12.5px] text-faint">작업을 맡길 때 함께 볼 메모, 이슈, PR을 연결하세요.</p>}
      {problem && <Trouble text={problem} />}
      {adding && <AddLink project={project} links={links} editor={editor} onClose={() => setAdding(false)} />}
    </Section>
  );
}

function LinkRow({ link, project, onRemove }: { link: ShownLink; project: string; onRemove: () => void }) {
  const Icon = ICON[link.kind];
  const { name, open } = useLinkTarget(link, project);
  const look = "flex-1 min-w-0 flex items-center gap-2 rounded-md px-2 py-1.5 pointer-coarse:min-h-11 text-left";
  const inner: ReactNode = (
    <>
      <Icon size={14} className="shrink-0 text-faint" aria-hidden />
      <span className="shrink-0 text-dim">{LINK_KIND[link.kind]}</span>
      <span className="truncate text-text" title={link.kind === "workspace" ? link.target : name}>
        {name}
      </span>
    </>
  );
  return (
    <li className="flex items-center text-[12.5px]">
      {typeof open === "function" ? (
        <button type="button" onClick={open} className={`${look} hover:bg-panel2 cursor-pointer`}>
          {inner}
        </button>
      ) : open ? (
        <a href={open} target="_blank" rel="noopener noreferrer" data-native-menu="" className={`${look} hover:bg-panel2`}>
          {inner}
          <ExternalLink size={12} className="shrink-0 text-faint" aria-hidden />
        </a>
      ) : (
        <span className={look}>
          {inner}
          <span className="shrink-0 text-faint">{link.kind === "note" ? "삭제됨" : link.kind === "workspace" ? "등록되지 않음" : "서버 확인 필요"}</span>
        </span>
      )}
      <button type="button" aria-label={`${LINK_KIND[link.kind]} ${name} 연결 끊기`} title="연결 끊기" onClick={onRemove} className="touch-hit h-7 w-7 shrink-0 inline-flex items-center justify-center text-faint hover:text-danger cursor-pointer">
        <X size={13} />
      </button>
    </li>
  );
}

/** What a link is called now, and what opens it: a step in the app, an address, or nothing when it is gone. */
function useLinkTarget(link: ShownLink, project: string): { name: string; open?: (() => void) | string } {
  const workspace = useAppStore((s) => (link.kind === "workspace" ? s.projects.find((p) => p.id === project)?.workspaces.find((w) => w.directory === link.target) : undefined));
  const note = useWork((s) => (link.kind === "note" ? s.notes.find((n) => n.id === link.target) : undefined));
  const loaded = useWork((s) => s.loaded);
  const { data: hosts } = useGitHubHosts((link.kind === "pr" || link.kind === "issue") && link.target.split("/").length === 3);
  const name = link.label || link.target;
  switch (link.kind) {
    case "workspace":
      return workspace ? { name: workspace.branch || name, open: () => useUI.getState().openToolFor(project, workspace.id, "files") } : { name };
    case "note":
      return !note && loaded ? { name } : { name: note?.title ?? name, open: () => useUI.getState().showWorkItem({ kind: "note", project, id: link.target }) };
    default:
      return { name: link.target, open: repoItemAddress(link.kind, link.target, hosts) };
  }
}

function AddLink({ project, links, editor, onClose }: { project: string; links: readonly ShownLink[]; editor: TaskEditor; onClose: () => void }) {
  const all = useWork((s) => s.projects[project]?.notes);
  const notes = useMemo(() => (all ?? []).filter((n) => !links.some((l) => l.target === n.id)), [all, links]);
  const [kind, setKind] = useState<"note" | "issue" | "pr">(notes.length ? "note" : "issue");
  const [note, setNote] = useState("");
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState("");
  const { data: hosts } = useGitHubHosts(kind !== "note");
  const chosen = notes.some((n) => n.id === note) ? note : (notes[0]?.id ?? "");

  async function add(e: FormEvent) {
    e.preventDefault();
    if (busy) return;
    const item = kind === "note" ? { kind, target: chosen } : readRepoItem(text, hosts ?? []);
    if (!item?.target) return setProblem(kind === "note" ? "연결할 메모가 없습니다." : "등록된 GitHub 주소나 owner/name#12 형식으로 적으세요.");
    setBusy(true);
    const outcome = await editor.link({ kind: item.kind ?? kind, target: item.target });
    setBusy(false);
    if (outcome.ok) onClose();
    else setProblem(said(outcome));
  }

  return (
    <form onSubmit={(e) => void add(e)} className="space-y-2">
      <div className="flex flex-wrap gap-2">
        <Select
          aria-label="연결할 것"
          autoFocus
          value={kind}
          onChange={(e) => {
            setKind(e.target.value as typeof kind);
            setProblem("");
          }}
        >
          <option value="note">메모</option>
          <option value="issue">이슈</option>
          <option value="pr">PR</option>
        </Select>
        <div className="flex-1 min-w-44">
          {kind !== "note" ? (
            <Input
              aria-label={`${LINK_KIND[kind]} 주소`}
              placeholder="주소 또는 owner/name#12"
              value={text}
              onChange={(e) => {
                setText(e.target.value);
                setProblem("");
                const found = readRepoItem(e.target.value)?.kind;
                if (found) setKind(found);
              }}
            />
          ) : notes.length ? (
            <Select aria-label="메모" className="w-full" value={chosen} onChange={(e) => setNote(e.target.value)}>
              {notes.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.title}
                </option>
              ))}
            </Select>
          ) : (
            <p className="leading-8 text-[12.5px] text-dim">이 프로젝트에 연결할 메모가 없습니다.</p>
          )}
        </div>
        <Button type="submit" variant="primary" disabled={busy || (kind === "note" ? !chosen : !text.trim())}>
          연결
        </Button>
        <Button variant="ghost" onClick={onClose}>
          취소
        </Button>
      </div>
      {problem && <Trouble text={problem} />}
    </form>
  );
}
