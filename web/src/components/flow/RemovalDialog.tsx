// Taking a Project, or one Workspace of it, off the list: all that holds it back
// at once, with the way to where each ends, and all that goes along.
import { useEffect, useEffectEvent, useState, type ReactNode } from "react";
import { RefreshCw, Unplug } from "lucide-react";
import { ApiError } from "../../lib/api";
import { blockingTrust } from "../../lib/project-trust";
import type { Project, Provider, Workspace } from "../../lib/types";
import { cn, workspaceLabel } from "../../lib/utils";
import type { ProjectRemoval, RemovalBlock, RemovalClear } from "../../lib/wire.gen";
import { useAppStore } from "../../store/app-store";
import { useDirtyEditors } from "../../store/editor-buffers";
import { changedRemoval, unregister, unregistered, useRemoval, type Leaving } from "../../store/project-removal";
import { providerOfSessionKey } from "../../store/session-storage";
import { useUI } from "../../store/ui-store";
import { refusalText } from "../../store/work-actions";
import { DialogActions, DialogText, Modal } from "../../ui/dialog";
import { FormError } from "../../ui/form";
import { Button } from "../../ui/primitives";
import { useSettled } from "../approval/use-approval-keys";
import { ProjectTrustNotice } from "../ProjectTrust";
import { Section, Trouble } from "../work/detail-parts";
import { Reading } from "./form-parts";
import { leaveTo } from "./leave-to";

/** `look`: what was just found, when that is why it is opened. */
export function RemovalDialog({ project: id, workspace, look: first, onClose }: { project: string; workspace?: string; look?: ProjectRemoval; onClose: () => void }) {
  const listed = useAppStore((s) => s.projects.find((p) => p.id === id));
  const [opened] = useState(listed);
  const project = listed ?? opened;
  const folder = opened?.workspaces.find((w) => w.id === workspace);
  const gone = !listed || (folder !== undefined && !listed.workspaces.some((w) => w.id === workspace));

  const of = { project: id, workspace };
  const { look, error: unread, loading, again, found } = useRemoval(of, first);
  const [at, setAt] = useState<"asking" | "sending" | "unsure" | "done">("asking");
  const [error, setError] = useState("");
  // What goes along can grow while the hand is on its way to the button.
  const settled = useSettled(look ? ["shown", ...look.clears.map((item) => item.id)].join(" ") : "");
  const blocked = look !== undefined && look.blocks.length > 0;
  const words = workspace ? { title: "작업 경로 연결 해제", act: "연결 해제" } : { title: "프로젝트 등록 해제", act: "등록 해제" };

  // The list can lose it before the answer is here, and another browser can take it off.
  const over = gone || at === "done";
  const close = useEffectEvent(() => {
    if (gone && at === "unsure") unregistered(of, project?.name ?? "");
    onClose();
  });
  useEffect(() => {
    if (over) close();
  }, [over]);

  async function confirm(shown: ProjectRemoval) {
    if (at === "sending" || !settled) return;
    setAt("sending");
    setError("");
    try {
      await unregister(of, shown);
      setAt("done");
    } catch (err) {
      const now = changedRemoval(err);
      if (now) found(now);
      else again();
      setAt(err instanceof ApiError && err.status === 0 ? "unsure" : "asking");
      setError(refusalText(err, "응답을 받지 못했습니다. 등록이 해제되면 이 창이 닫힙니다."));
    }
  }

  if (!project) return null;
  return (
    <Modal open onOpenChange={() => at !== "sending" && onClose()} title={words.title} description={folder ? `${project.name} · ${workspaceLabel(folder)}` : project.name}>
      <div className="space-y-4">
        <DialogText>
          {folder
            ? "폴더와 파일, 에이전트의 대화 기록은 그대로 남습니다."
            : "로컬 폴더와 Git 저장소, 에이전트의 대화 기록은 그대로 남습니다. 작업과 메모는 같은 폴더를 다시 등록하면 다시 보입니다."}
        </DialogText>
        {look ? (
          <>
            {blocked && <Blocks project={project} of={of} blocks={look.blocks} />}
            <Losses project={project} leaving={folder ? [folder] : project.workspaces} whole={!folder} look={look} />
          </>
        ) : (
          loading && <Reading>실행 중인 것과 함께 없어지는 것을 확인하는 중…</Reading>
        )}
        {unread !== undefined && (
          <Trouble text={unread instanceof ApiError && unread.status === 404 ? "이미 등록이 해제되었습니다." : `지금 상태를 확인하지 못했습니다. ${refusalText(unread)}`} />
        )}
        <FormError>{error}</FormError>
        <DialogActions>
          {(blocked || unread !== undefined) && (
            <Button variant="ghost" className="mr-auto" onClick={() => !loading && again()}>
              <RefreshCw size={13} aria-hidden /> {loading ? "확인하는 중…" : "다시 확인"}
            </Button>
          )}
          <Button variant="ghost" disabled={at === "sending"} onClick={onClose}>
            취소
          </Button>
          <Button
            variant="danger"
            disabled={!look || blocked}
            aria-disabled={at === "sending" || !settled || undefined}
            className="aria-disabled:opacity-60"
            onClick={() => look && void confirm(look)}
          >
            <Unplug size={13} aria-hidden /> {at === "sending" ? "해제하는 중…" : words.act}
          </Button>
        </DialogActions>
      </div>
    </Modal>
  );
}

function Item({ title, mono, detail, action, children }: { title: string; mono?: boolean; detail?: ReactNode; action?: ReactNode; children?: ReactNode }) {
  return (
    <li className="space-y-2 py-2.5">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 touch:gap-y-[12px]">
        <div className="min-w-0 flex-1 basis-56 space-y-0.5 [overflow-wrap:anywhere]">
          <p title={title} className={cn("line-clamp-2 text-13 text-text", mono && "font-mono")}>
            {title}
          </p>
          {detail && <div className="text-12 text-dim">{detail}</div>}
        </div>
        {action}
      </div>
      {children}
    </li>
  );
}

const SHOWN = 3;

/** Some of them by name, each once. */
function Names({ of }: { of: string[] }) {
  const names = [...new Set(of.filter(Boolean))];
  return (
    <ul>
      {names.slice(0, SHOWN).map((name) => (
        <li key={name} title={name} className="line-clamp-2">
          {name}
        </li>
      ))}
      {names.length > SHOWN && <li>외 {names.length - SHOWN}개</li>}
    </ul>
  );
}

function ShowProvider({ id, name }: { id: string; name: string }) {
  return (
    <Button size="24" aria-label={`${name} Provider 보기`} onClick={() => leaveTo(() => useUI.getState().openProviders(id))}>
      Provider 보기
    </Button>
  );
}

function Blocks({ project, of, blocks }: { project: Project; of: Leaving; blocks: RemovalBlock[] }) {
  const kind = (is: RemovalBlock["kind"]) => blocks.filter((block) => block.kind === is);
  const trees = kind("worktree");
  return (
    <Section title="먼저 끝내야 하는 것">
      <ul className="divide-y divide-border border-t border-border">
        {kind("session").map((block) => (
          <AtWork key={block.session} block={block} />
        ))}
        {kind("command").map((block, i) => (
          <OfProvider key={i} block={block} />
        ))}
        {trees.length > 0 && (
          <Item
            title={`정리하지 않은 Worktree ${trees.length}개`}
            detail={<Names of={trees.map((tree) => tree.title)} />}
            action={
              <Button size="24" onClick={() => useUI.getState().setFlowDialog({ kind: "worktrees", project: project.id, then: { kind: "removal", ...of } })}>
                Worktree 목록
              </Button>
            }
          />
        )}
        <Untrusted project={project} blocks={kind("trust")} />
        {[...kind("provider"), ...kind("unread")].map((block, i) => (
          <OfProvider key={i} block={block} />
        ))}
      </ul>
    </Section>
  );
}

function AtWork({ block: { title, reason, session = "" } }: { block: RemovalBlock }) {
  const listed = useAppStore((s) => s.sessions.some((row) => row.key === session));
  const name = title || "제목 없는 세션";
  return (
    <Item
      title={name}
      detail={reason}
      action={
        listed ? (
          <Button size="24" aria-label={`${name} 열기`} onClick={() => leaveTo(() => useUI.getState().openSession(session))}>
            열기
          </Button>
        ) : (
          <ShowProvider id={providerOfSessionKey(session)} name={name} />
        )
      }
    />
  );
}

/** What a Provider does that no session shows, or why nobody can say what it does. */
function OfProvider({ block }: { block: RemovalBlock }) {
  const provider = useAppStore((s) => s.providers.find((p) => p.id === block.provider));
  const way = wayOut(block.kind, provider);
  return (
    <Item
      title={block.title}
      mono={block.kind === "command"}
      detail={
        <>
          <p>{block.reason}</p>
          {way && <p>{way}</p>}
        </>
      }
      action={provider && <ShowProvider id={provider.id} name={provider.name} />}
    />
  );
}

/** How that ends. While a Provider starts or stops there is nothing to do: it is looked at again afterwards. */
function wayOut(kind: RemovalBlock["kind"], provider?: Provider): string {
  const ended = provider?.lifecycle === "stopped" || provider?.lifecycle === "failed";
  if (kind === "command") return ended ? "터미널에서 이 프로세스를 끝내세요." : "Provider를 멈추면 함께 끝납니다.";
  if (ended) return "남은 프로세스를 끝내거나 Provider를 시작한 뒤 다시 확인하세요.";
  return provider?.lifecycle === "running" ? "Provider를 멈추면 해제할 수 있습니다." : "";
}

/** Providers that cannot be asked before a Project above is trusted. It is asked about here, once for all of them. */
function Untrusted({ project, blocks }: { project: Project; blocks: RemovalBlock[] }) {
  const features = useAppStore((s) => s.features);
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const groups = new Map<string, { names: string[]; block: RemovalBlock; wait: ReturnType<typeof blockingTrust> }>();
  for (const block of blocks) {
    const wait = blockingTrust(features, projects, project, block.workspace, providers.find((p) => p.id === block.provider), providers);
    const key = wait ? `${wait.project.id} ${wait.question}` : block.title;
    const same = groups.get(key);
    if (same) same.names.push(block.title);
    else groups.set(key, { names: [block.title], block, wait });
  }
  return [...groups].map(([key, { names, block, wait }]) => {
    const name = names.join(", ");
    return (
      <Item
        key={key}
        title={name}
        detail={wait ? "이 폴더에서 무엇을 하는지 물을 수 없습니다. 아래 설정을 신뢰하거나 Provider를 멈추면 해제할 수 있습니다." : block.reason}
        action={block.provider && <ShowProvider id={block.provider} name={name} />}
      >
        {wait && <ProjectTrustNotice project={wait.project} question={wait.question} above={"above" in wait ? { ...wait.above, provider: name, alternative: false } : undefined} />}
      </Item>
    );
  });
}

const GOES: { kind: RemovalClear["kind"]; says: (n: number) => string }[] = [
  { kind: "schedule", says: (n) => `예약 ${n}개를 지웁니다` },
  { kind: "prompt", says: (n) => `보내지 않은 메시지 ${n}개를 지웁니다` },
  { kind: "terminal", says: (n) => `터미널 ${n}개를 닫습니다` },
  { kind: "run", says: (n) => `실행 중인 명령 ${n}개를 멈춥니다` },
];

function Losses({ project, leaving, whole, look }: { project: Project; leaving: Workspace[]; whole: boolean; look: ProjectRemoval }) {
  // Only this browser knows of these.
  const unsaved = useDirtyEditors().flatMap((file) => {
    const place = leaving.find((w) => w.id === file.workspace);
    return place ? [project.workspaces.length > 1 && whole ? `${file.path} (${workspaceLabel(place)})` : file.path] : [];
  });
  const goes = GOES.flatMap(({ kind, says }) => {
    const items = look.clears.filter((item) => item.kind === kind);
    return items.length > 0 ? [{ kind, title: says(items.length), names: items.map((item) => item.title ?? "") }] : [];
  });
  if (!whole && !goes.length && !unsaved.length && !look.grants) return null;
  return (
    <Section title={whole ? "등록을 해제하면" : "연결을 해제하면"}>
      <ul className="divide-y divide-border border-t border-border">
        {goes.map(({ kind, title, names }) => (
          <Item key={kind} title={title} detail={<Names of={names} />} />
        ))}
        {unsaved.length > 0 && <Item title={`저장하지 않은 수정 ${unsaved.length}개를 버립니다`} detail={<Names of={unsaved} />} />}
        {look.grants > 0 && <Item title={`다른 프로젝트를 쓰도록 한 허락 ${look.grants}건을 지웁니다`} detail="다시 등록하면 처음처럼 묻습니다." />}
        {whole && <Item title="저장소 설정의 신뢰와 등록한 명령 등 이 프로젝트의 설정을 지웁니다" />}
      </ul>
    </Section>
  );
}
