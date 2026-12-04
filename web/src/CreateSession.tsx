import { useRef, useState } from "react";
import * as Label from "@radix-ui/react-label";
import { ArrowRight } from "lucide-react";
import { Dialog, DialogContent } from "./ui/dialog";
import { api, providerOnline, useStore, type Project, type Provider } from "./state";

export function CreateSession({
  projects,
  project,
  providers,
  choose,
  setOpen,
  initial,
  initialWorkspace,
  openProviderSettings,
}: {
  projects: Project[];
  project: string;
  providers: Provider[];
  choose: (id: string, project?: string) => void;
  setOpen: (v: boolean) => void;
  initial: string;
  initialWorkspace: string;
  openProviderSettings: () => void;
}) {
  const [target, setTarget] = useState(
    project || projects.find((p) => p.id === "demo")?.id || projects[0]?.id || "",
  );
  const online = providers.filter(providerOnline);
  function lastUsed(target: string): { id?: string; agent?: string; model?: string; workspace?: string } {
    try { return JSON.parse(localStorage.getItem("ez.create:" + target) ?? "{}") ?? {}; }
    catch { return {}; }
  }
  function choices(target: string, preferred: string) {
    const defaults = projects.find((project) => project.id === target);
    const last = lastUsed(target);
    const id = preferred || defaults?.defaultProvider || online.find(item => item.id === last.id)?.id || online[0]?.id || "";
    const provider = providers.find((provider) => provider.id === id);
    const useDefaults = id === defaults?.defaultProvider;
    return {
      id,
      agent: (useDefaults && defaults?.defaultAgent) || (id === last.id && last.agent && provider?.agents?.includes(last.agent) && last.agent) || provider?.agents?.[0] || "",
      model: (useDefaults && defaults?.defaultModel) || (id === last.id && last.model && provider?.models?.includes(last.model) && last.model) || provider?.models?.[0] || "",
    };
  }
  const [{ id, agent, model }, setOptions] = useState(() => choices(target, initial));
  function recentWorkspace(target: string) {
    const previous = lastUsed(target).workspace;
    return projects.find(p => p.id===target)?.workspaces.find(w=>w.id===previous)?.id ?? "";
  }
  const [workspace, setWorkspace] = useState(() => initialWorkspace || recentWorkspace(target));
  const paths = projects.find((p) => p.id === target)?.workspaces ?? [];
  const work = workspace ? paths.find((w) => w.id === workspace) : paths[0];
  const p = online.find((p) => p.id === id);
  const [title, setTitle] = useState(""),
    [err, setErr] = useState(""),
    [saving, setSaving] = useState(false);
  const opener = useRef(document.activeElement);
  const restoreOpener = useRef(true);
  const validModel = !!p?.models?.includes(model);
  const validAgent = !!p?.agents?.includes(agent);
  const showSettings = () => {
    restoreOpener.current = false;
    openProviderSettings();
  };
  return (
    <Dialog open onOpenChange={setOpen}>
      <DialogContent
        title="새 세션"
        className="modal create-session-modal"
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          if (restoreOpener.current && opener.current instanceof HTMLElement && opener.current.isConnected)
            opener.current.focus();
        }}
      >
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            if (!p || !work || !validModel || !validAgent || saving) return;
            const current = useStore
              .getState()
              .providers.find((provider) => provider.id === id);
            if (
              !providerOnline(current) ||
              current.epoch !== p.epoch ||
              !current.models?.includes(model) ||
              !current.agents?.includes(agent)
            ) {
              setErr(
                "Provider 상태가 바뀌었습니다. Provider와 옵션을 확인하세요.",
              );
              return;
            }
            setSaving(true);
            try {
              const res = await api<{ key: string }>("/api/sessions", {
                provider: id,
                project: target,
                workspace: work?.id,
                agent,
                model,
                title,
              });
              try { localStorage.setItem("ez.create:" + target, JSON.stringify({id, agent, model, workspace: work.id})); } catch { /* Session already created. */ }
              restoreOpener.current = false;
              choose(res.key, target);
              setOpen(false);
            } catch (e) {
              setErr(String(e));
            } finally {
              setSaving(false);
            }
          }}
        >
          <label>
            <span id="session-project-label">프로젝트</span>
            <select
              aria-labelledby="session-project-label"
              value={target}
              onChange={(e) => {
                setTarget(e.target.value);
                setWorkspace(recentWorkspace(e.target.value));
                setOptions(choices(e.target.value, initial));
                setErr("");
              }}
            >
              {projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} · {p.directory}
                </option>
              ))}
            </select>
          </label>
          <label>
            <span id="session-workspace-label">작업 경로 (Workspace)</span>
            <select
              aria-labelledby="session-workspace-label"
              value={work?.id ?? ""}
              onChange={(e) => setWorkspace(e.target.value)}
            >
              {!work && <option value="">등록된 작업 경로를 선택하세요</option>}
              {paths.map((w) => (
                <option key={w.id} value={w.id}>
                  {w.directory}
                </option>
              ))}
            </select>
          </label>
          <Label.Root htmlFor="session-title">세션 이름</Label.Root>
          <input
            id="session-title"
            maxLength={80}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            placeholder="새 세션"
          />
          <label>
            Provider
            <select
              aria-label="Provider"
              value={p?.id ?? ""}
              disabled={!online.length}
              onChange={(e) => {
                setOptions(choices(target, e.target.value));
                setErr("");
              }}
            >
              {!p && (
                <option value="" disabled>
                  {online.length ? "Provider 선택" : "실행 중인 Provider 없음"}
                </option>
              )}
              {online.map((v) => (
                <option key={v.id} value={v.id}>
                  {v.name}
                </option>
              ))}
            </select>
          </label>
          {p && (
            <div className="fields">
              <label>
                모델
                <select
                  value={validModel ? model : ""}
                  onChange={(e) => setOptions((before) => ({ ...before, model: e.target.value }))}
                >
                  {!validModel && (
                    <option value="" disabled>
                      모델 선택
                    </option>
                  )}
                  {p.models?.map((m) => (
                    <option key={m}>{m}</option>
                  ))}
                </select>
              </label>
              <label>
                Agent 모드
                <select
                  value={validAgent ? agent : ""}
                  onChange={(e) => setOptions((before) => ({ ...before, agent: e.target.value }))}
                >
                  {!validAgent && (
                    <option value="" disabled>
                      모드 선택
                    </option>
                  )}
                  {p.agents?.map((a) => (
                    <option key={a}>{a}</option>
                  ))}
                </select>
              </label>
            </div>
          )}
          {!online.length ? (
            <div className="provider-create-notice" role="status">
              <p>새 세션을 만들려면 Provider를 시작하세요.</p>
              <button type="button" onClick={showSettings}>
                Provider 설정 열기 <ArrowRight size={14} />
              </button>
            </div>
          ) : !p && id ? (
            <div className="provider-create-notice" role="status">
              <p>선택한 Provider가 오프라인입니다. 시작하거나 사용 가능한 Provider를 선택하세요.</p>
              <button type="button" onClick={showSettings}>
                Provider 설정 열기 <ArrowRight size={14} />
              </button>
            </div>
          ) : p && (!p.models?.length || !p.agents?.length) ? (
            <div className="provider-create-notice" role="status">
              <p>
                이 Provider에서 사용 가능한 모델과 Agent 모드를 확인할 수
                없습니다.
              </p>
              <button type="button" onClick={showSettings}>
                Provider 설정 열기 <ArrowRight size={14} />
              </button>
            </div>
          ) : p && (!validModel || !validAgent) ? (
            <p role="status">
              저장된 모델 또는 Agent 모드를 사용할 수 없습니다. 사용할 옵션을 다시 선택하세요.
            </p>
          ) : null}
          {err && <p role="alert">{err}</p>}
          <button
            className="primary"
            disabled={saving || !work || !p || !validModel || !validAgent}
          >
            {saving ? "생성 중…" : "세션 만들기"}
            <ArrowRight size={15} />
          </button>
        </form>
      </DialogContent>
    </Dialog>
  );
}
