// The folders of a Project: each with what can be opened in it, and one more.
import { useState } from "react";
import { MoreHorizontal } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { WIDE_CONFIRM_ADD_LABEL, wideRefusal, withTrustAnswer } from "../../lib/project-trust";
import type { Project } from "../../lib/types";
import { workspaceLabel } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { editorBuffers, unsavedLossNotice } from "../../store/editor-buffers";
import { workspaceMenu } from "../../store/project-menu";
import { removalImpact, removalNote } from "../../store/removal-impact";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ActionMenu } from "../../ui/action-menu";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Button, IconButton, Input } from "../../ui/primitives";
import { TrustAnswerField, WideNotice } from "../ProjectTrust";
import { Group, Row } from "./SettingsFrame";

export function ProjectPaths({ project }: { project: Project }) {
  return (
    <>
      <Registered project={project} />
      <AddPath project={project} />
    </>
  );
}

function Registered({ project }: { project: Project }) {
  const [asking, setAsking] = useState("");
  // What it says stays while the dialog closes.
  const [target, setTarget] = useState<{ id: string; label: string; loss: string }>();
  const [open, setOpen] = useState(false);

  /** Asks first only where something would be lost. */
  async function requestDetach(id: string, label: string) {
    if (asking) return;
    setAsking(id);
    let note: string;
    try {
      note = removalNote(await removalImpact({ project: project.id, workspace: id }));
    } catch {
      note = "관련된 허락 건수를 확인하지 못했습니다." + removalNote();
    } finally {
      setAsking("");
    }
    const { mainView, projectShown } = useUI.getState();
    if (mainView !== "project" || projectShown.id !== project.id) return;
    const loss = unsavedLossNotice(editorBuffers.dirty(), [id]) + note;
    if (!loss) return detach(id);
    setTarget({ id, label, loss });
    setOpen(true);
  }

  async function detach(id: string) {
    try {
      await api(`/api/projects/${encodeURIComponent(project.id)}/workspaces/${encodeURIComponent(id)}`, { method: "DELETE" });
      toast("작업 경로의 연결을 해제했습니다", "info");
    } catch (err) {
      toast("연결을 해제하지 못했습니다", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  return (
    <Group
      title="등록한 경로"
      action={
        <Button size="24" className="touch-hit" onClick={() => useUI.getState().setFlowDialog({ kind: "worktrees", project: project.id })}>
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
                className="touch-hit"
                aria-label={`${workspaceLabel(ws)} 연결 해제`}
                disabled={asking !== ""}
                onClick={() => void requestDetach(ws.id, workspaceLabel(ws))}
              >
                연결 해제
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
      <ConfirmDialog
        open={open}
        onOpenChange={setOpen}
        title="작업 경로 연결 해제"
        description={`"${target?.label ?? ""}" 작업 경로의 연결을 해제합니다. 폴더와 파일은 그대로 남습니다.\n\n${target?.loss ?? ""}`}
        confirmLabel="연결 해제"
        danger
        onConfirm={() => (target ? detach(target.id) : undefined)}
      />
    </Group>
  );
}

function AddPath({ project }: { project: Project }) {
  const [directory, setDirectory] = useState("");
  /** The Daemon's sentence after it called the path wide: adding it once more then says so. */
  const [wide, setWide] = useState("");
  /** It is not a Worktree of this repository: it can only be a Project of its own. */
  const [separate, setSeparate] = useState(false);
  const [trust, setTrust] = useState(false);
  const [busy, setBusy] = useState(false);
  const path = directory.trim();

  function start(next: string) {
    setDirectory(next);
    setWide("");
    setSeparate(false);
    setTrust(false);
  }

  async function add() {
    if (busy || !path) return;
    setBusy(true);
    const { features, projects } = useAppStore.getState();
    try {
      // A Worktree follows the Project it belongs to. Only one registered apart has an answer of its own about the repository's settings.
      const body = withTrustAnswer(features, { directory: path }, { confirmWide: Boolean(wide), ...(separate && { trust }) });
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
          size="32"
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
          <Button type="submit" size="32" className="touch-hit" disabled={busy || !path} data-project-wide={wide ? "confirm" : undefined}>
            {wide ? WIDE_CONFIRM_ADD_LABEL : "추가"}
          </Button>
        )}
      </form>
      {wide && !separate && <div className="px-3.5 py-3"><WideNotice sentence={wide} /></div>}
      {separate && (
        <div className="space-y-3 px-3.5 py-3">
          <p className="text-13 text-text break-keep [overflow-wrap:anywhere]">
            {path}는 {project.name}과 같은 Git 저장소의 Worktree가 아닙니다. 별도 프로젝트로 등록할 수 있습니다. 이미 등록한 저장소라면 해당 프로젝트에 추가됩니다.
          </p>
          {wide && <WideNotice sentence={wide} />}
          <TrustAnswerField checked={trust} onChange={setTrust} disabled={busy} />
          <div className="flex flex-wrap gap-x-2 gap-y-3">
            <Button size="32" className="touch-hit" disabled={busy} onClick={() => void add()} data-project-wide={wide ? "confirm" : undefined}>별도 프로젝트로 등록</Button>
            <Button size="32" variant="ghost" className="touch-hit" disabled={busy} onClick={() => start(directory)}>취소</Button>
          </div>
        </div>
      )}
    </Group>
  );
}
