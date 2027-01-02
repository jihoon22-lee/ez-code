// The folders of a Project: each with what can be opened in it, and one more.
import { useState } from "react";
import { MoreHorizontal } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { wideRefusal, withTrustAnswer } from "../../lib/project-trust";
import type { Project } from "../../lib/types";
import { workspaceLabel } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { editorBuffers } from "../../store/editor-buffers";
import { workspaceMenu } from "../../store/project-menu";
import { changedRemoval, lookAtRemoval, unregister } from "../../store/project-removal";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { refusalText } from "../../store/work-actions";
import { ActionMenu } from "../../ui/action-menu";
import { Button, IconButton, Input } from "../../ui/primitives";
import { RegisterButtons, TrustAsked, WideNotice } from "../ProjectTrust";
import { Group, Row } from "./SettingsFrame";

export function ProjectPaths({ project }: { project: Project }) {
  return (
    <>
      <Registered project={project} />
      <AddPath project={project} />
    </>
  );
}

/** Takes a folder out. Asks only where something is in the way or would be lost. */
async function takeOut(project: string, workspace: string) {
  const of = { project, workspace };
  const here = () => {
    const { mainView, projectShown } = useUI.getState();
    return mainView === "project" && projectShown.id === project;
  };
  // What could not be read is read again, and told, in the dialog.
  let look = await lookAtRemoval(of).catch(() => undefined);
  if (!here()) return;
  const unsaved = editorBuffers.dirty().some((file) => file.workspace === workspace);
  if (look && !look.blocks.length && !look.clears.length && !look.grants && !unsaved) {
    try {
      return await unregister(of, look);
    } catch (err) {
      look = changedRemoval(err);
      if (!look || !here()) return toast("연결을 해제하지 못했습니다", "error", refusalText(err));
    }
  }
  useUI.getState().setFlowDialog({ kind: "removal", ...of, look });
}

function Registered({ project }: { project: Project }) {
  /** The one that is looked at, or taken out. */
  const [leaving, setLeaving] = useState("");

  function detach(id: string) {
    if (leaving) return;
    setLeaving(id);
    void takeOut(project.id, id).finally(() => setLeaving(""));
  }

  return (
    <Group
      title="등록한 경로"
      action={
        <Button size="24" onClick={() => useUI.getState().setFlowDialog({ kind: "worktrees", project: project.id })}>
          Worktree 목록
        </Button>
      }
    >
      {project.workspaces.map((ws) => (
        <Row key={ws.id} title={workspaceLabel(ws)} detail={<span className="font-mono">{ws.directory}</span>}>
          <div className="ml-auto flex shrink-0 items-center gap-3">
            {project.workspaces.length > 1 && (
              <Button
                size="24"
                aria-label={`${workspaceLabel(ws)} 연결 해제`}
                aria-busy={leaving === ws.id || undefined}
                disabled={leaving !== "" && leaving !== ws.id}
                onClick={() => detach(ws.id)}
              >
                {leaving === ws.id ? "확인하는 중…" : "연결 해제"}
              </Button>
            )}
            <ActionMenu
              items={() => workspaceMenu(project.id, ws)}
              header={ws.directory}
              trigger={<IconButton aria-label={`${workspaceLabel(ws)} 메뉴`}><MoreHorizontal size={14} /></IconButton>}
            />
          </div>
        </Row>
      ))}
    </Group>
  );
}

function AddPath({ project }: { project: Project }) {
  const [directory, setDirectory] = useState("");
  /** The Daemon's sentence after it called the path wide: adding it once more then says so. */
  const [wide, setWide] = useState("");
  /** It is not a Worktree of this repository: it can only be a Project of its own. */
  const [separate, setSeparate] = useState(false);
  const [busy, setBusy] = useState(false);
  const path = directory.trim();

  function start(next: string) {
    setDirectory(next);
    setWide("");
    setSeparate(false);
  }

  /** `trust`: the answer of a Project of its own. A Worktree follows the one it belongs to. */
  async function add(trust?: boolean) {
    if (busy || !path) return;
    setBusy(true);
    const { features, projects } = useAppStore.getState();
    try {
      const body = withTrustAnswer(features, { directory: path }, { trust, confirmWide: Boolean(wide) });
      const to = separate ? "/api/projects" : `/api/projects/${encodeURIComponent(project.id)}/workspaces`;
      const saved = await api<Project>(to, { method: "POST", body });
      if (!saved?.id || !saved.workspaces?.length) throw new Error("등록 결과 확인 필요");
      const before = projects.find((p) => p.id === saved.id)?.workspaces;
      const added = saved.workspaces.find((ws) => ws.directory === path) ?? saved.workspaces.find((ws) => !before?.some((b) => b.id === ws.id));
      toast(saved.id === project.id ? "작업 경로를 추가했습니다" : `‘${saved.name}’에 별도 등록했습니다`, "success", added?.directory ?? path);
      start("");
    } catch (err) {
      if (err instanceof ApiError && err.code === "workspace-separate-project") return setSeparate(true);
      const sentence = wideRefusal(features, err);
      if (sentence) return setWide(sentence);
      toast("작업 경로를 추가하지 못했습니다", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Group title="경로 추가" note="같은 저장소의 Worktree는 이 프로젝트에 더하고, 다른 폴더는 별도 프로젝트로 등록할 수 있습니다.">
      <form className="flex gap-2 px-3.5 py-3" onSubmit={(e) => { e.preventDefault(); if (!separate) void add(); }}>
        <Input
          aria-label="추가할 작업 경로"
          readOnly={busy}
          value={directory}
          onChange={(e) => start(e.target.value)}
          placeholder="절대 경로"
          autoComplete="off"
          spellCheck={false}
          className="min-w-0 flex-1 font-mono"
        />
        {!separate && (
          <Button type="submit" disabled={busy || !path}>
            {wide ? "그대로 추가" : "추가"}
          </Button>
        )}
      </form>
      {wide && !separate && <div className="px-3.5 py-3"><WideNotice sentence={wide} /></div>}
      {separate && (
        <div className="space-y-3 px-3.5 py-3">
          <p className="text-13 text-text [overflow-wrap:anywhere]">
            {path}는 {project.name}과 같은 Git 저장소의 Worktree가 아닙니다. 별도 프로젝트로 등록할 수 있습니다. 이미 등록한 저장소라면 해당 프로젝트에 추가됩니다.
          </p>
          <TrustAsked />
          {wide && <WideNotice sentence={wide} />}
          <div className="flex flex-wrap justify-end gap-2 touch:gap-y-[12px]">
            <Button variant="ghost" disabled={busy} onClick={() => start(directory)}>취소</Button>
            <RegisterButtons busy={busy} wide={Boolean(wide)} onAnswer={(trust) => void add(trust)} />
          </div>
        </div>
      )}
    </Group>
  );
}
