import { ProviderPaths } from "./ProviderPaths";
import { useState } from "react";
import {
  ArrowLeft,
  FileCode2,
  FileTerminal,
  Play,
  Plus,
  RotateCw,
  Settings,
  Square,
  Trash2,
} from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { distributionNotice, treatAsChoices, versionWith } from "../../lib/provider-distribution";
import { lifecycleToast } from "../../lib/provider-lifecycle";
import { autoRestartNotice, autoRestartWaiting } from "../../lib/provider-restart";
import type { Provider } from "../../lib/types";
import { cn, formatRelativeTime } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Modal } from "../../ui/dialog";
import { Badge, Button, Input, Select, Switch } from "../../ui/primitives";
import { ProjectScopeLine, SavedGrantRows } from "../ProjectBoundary";
import { projectScopeView } from "../../lib/project-boundary";

const TODO_TOOL = "에이전트가 할 일 목록을 만들어, 세션마다 3/7처럼 진행 단계가 보입니다.";

export function ProviderManagerView() {
  const hasPaths = useAppStore((s) => s.features.includes("provider-paths-v1") && s.features.includes("session-storage-v1") && s.features.includes("session-store-requests-v1"));
  const [env, setEnv] = useState<Record<string, string>>({});
  const providers = useAppStore((s) => s.providers);
  const openOverview = useUI((s) => s.openOverview);

  const [busyId, setBusyId] = useState("");
  const [formOpen, setFormOpen] = useState(false);
  const [editTarget, setEditTarget] = useState<Provider | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<Provider | null>(null);
  const [logModal, setLogModal] = useState<{ title: string; logs: string } | null>(null);
  const [configModal, setConfigModal] = useState<{
    provider: Provider;
    file: string;
    format: "json" | "yaml";
    path: string;
    content: string;
    error: string;
    saving: boolean;
  } | null>(null);
  const [impactConfirm, setImpactConfirm] = useState<{
    provider: Provider;
    action: "restart" | "stop";
    token: string;
    message: string;
    affected: { project?: string; title?: string; key?: string; reason?: string }[];
  } | null>(null);

  // Add/Edit form fields
  const [id, setId] = useState("");
  const [name, setName] = useState("");
  const [protocol, setProtocol] = useState("v2");
  const [management, setManagement] = useState("external");
  const [profilePath, setProfilePath] = useState("");
  const [executable, setExecutable] = useState("");
  const [nativeConfig, setNativeConfig] = useState("");
  const [allowEnv, setAllowEnv] = useState("");
  const [startupPolicy, setStartupPolicy] = useState("auto");
  const [inheritPath, setInheritPath] = useState(true);
  const [enableProjectConfig, setEnableProjectConfig] = useState(true);
  const [todoTool, setTodoTool] = useState(true);
  const [treatAs, setTreatAs] = useState("");
  const [saving, setSaving] = useState(false);

  function protocolLabel(proto?: string) {
    if (proto === "omp-acp") return "OMP · ACP";
    if (proto === "pi-rpc") return "Pi · RPC";
    return "OpenCode";
  }

  function openAdd() {
    setEditTarget(null);
    setId("");
    setName("");
    setProtocol("v2");
    setManagement("external");
    setProfilePath("");
    setExecutable("");
    setNativeConfig("");
    setAllowEnv("");
    setEnv({});
    setStartupPolicy("auto");
    setInheritPath(true);
    setEnableProjectConfig(true);
    setTodoTool(true);
    setTreatAs("");
    setFormOpen(true);
  }

  function openEdit(p: Provider) {
    setEditTarget(p);
    setId(p.id);
    setName(p.name);
    setProtocol(p.protocol || "v2");
    setManagement(p.management || "external");
    setProfilePath(p.profile ?? "");
    setEnv(p.env ?? {});
    setExecutable(p.executable ?? "");
    setNativeConfig(p.nativeConfig ?? "");
    setAllowEnv((p.allowEnv ?? []).join(", "));
    setStartupPolicy(p.startupPolicy || "auto");
    setInheritPath(p.inheritPath ?? true);
    setEnableProjectConfig(p.enableProjectConfig ?? true);
    setTreatAs(p.distribution?.treatAs ?? "");
    setFormOpen(true);
  }

  async function lifecycleAction(p: Provider, action: "start" | "restart" | "stop", confirmation?: string) {
    setBusyId(p.id);
    try {
      const answer = await api(`/api/providers/${encodeURIComponent(p.id)}/${action}`, {
        method: "POST",
        body: { epoch: p.epoch, confirmation: confirmation ?? "" },
      });
      const done = lifecycleToast(p.name, action, answer);
      toast(done.title, done.kind, done.detail);
    } catch (err) {
      if (err instanceof ApiError && err.status === 409 && err.payload && typeof err.payload === "object" && "confirmation" in err.payload) {
        const payload = err.payload as {
          confirmation: string;
          message?: string;
          affected?: { project?: string; title?: string; key?: string; reason?: string }[];
        };
        if (action !== "start") {
          setImpactConfirm({
            provider: p,
            action,
            token: String(payload.confirmation),
            message: payload.message || "영향을 받는 활성 작업이 있습니다. 계속 진행할까요?",
            affected: payload.affected ?? [],
          });
          return;
        }
      }
      toast("Provider 제어 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusyId("");
    }
  }

  async function switchTodoTool(p: Provider, on: boolean) {
    setBusyId(p.id);
    try {
      await api(`/api/providers/${encodeURIComponent(p.id)}`, { method: "PATCH", body: { todoTool: on } });
      toast(p.lifecycle === "running" ? `저장했습니다. Provider를 재시작하면 할 일 도구가 ${on ? "켜집니다" : "꺼집니다"}.` : "저장했습니다.", "success");
    } catch (err) {
      toast("저장 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusyId("");
    }
  }

  async function viewLogs(p: Provider) {
    try {
      const res = await api<{ logs: string; error?: string }>(`/api/providers/${encodeURIComponent(p.id)}/logs`);
      setLogModal({ title: `${p.name} 진단 로그`, logs: res.logs || res.error || "(출력된 로그가 없습니다)" });
    } catch (err) {
      toast("로그를 불러올 수 없습니다", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function openConfigEditor(p: Provider, file?: string) {
    try {
      const qs = file ? `?file=${encodeURIComponent(file)}` : "";
      const res = await api<{ path: string; content: string; format?: "json" | "yaml" }>(
        `/api/providers/${encodeURIComponent(p.id)}/config${qs}`,
      );
      const format = res.format === "yaml" ? "yaml" : "json";
      const fileName = file || (p.protocol === "omp-acp" ? "models.yml" : p.protocol === "pi-rpc" ? "models.json" : "opencode.json");
      setConfigModal({
        provider: p,
        file: fileName,
        format,
        path: res.path,
        content: res.content || (format === "yaml" ? "" : "{}\n"),
        error: "",
        saving: false,
      });
    } catch (err) {
      toast("설정 파일을 불러올 수 없습니다", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function saveConfigEditor(restartAfter: boolean) {
    if (!configModal || configModal.saving) return;
    if (configModal.format === "json") {
      try {
        const parsed = JSON.parse(configModal.content);
        if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
          setConfigModal((m) => (m ? { ...m, error: "최상위 값은 JSON 객체({})여야 합니다." } : null));
          return;
        }
      } catch (e) {
        setConfigModal((m) => (m ? { ...m, error: `JSON 문법 오류: ${e instanceof Error ? e.message : String(e)}` } : null));
        return;
      }
    }
    setConfigModal((m) => (m ? { ...m, saving: true, error: "" } : null));
    try {
      await api(`/api/providers/${encodeURIComponent(configModal.provider.id)}/config`, {
        method: "PUT",
        body: { file: configModal.file, content: configModal.content },
      });
      const target = configModal.provider;
      const savedFile = configModal.file;
      setConfigModal(null);
      if (restartAfter && target.lifecycle === "running") {
        toast(`${savedFile} 저장 완료 — Provider를 재시작합니다`, "info");
        await lifecycleAction(target, "restart");
      } else {
        toast(`${savedFile}을(를) 저장했습니다. Provider 재시작 시 적용됩니다.`, "success");
      }
    } catch (err) {
      setConfigModal((m) =>
        m ? { ...m, saving: false, error: err instanceof ApiError ? err.message : "설정을 저장하지 못했습니다." } : null,
      );
    }
  }

  const pinChoices = treatAsChoices(editTarget, providers);

  async function saveProvider(e: React.FormEvent) {
    e.preventDefault();
    setSaving(true);
    const envList = allowEnv
      .split(/[,\s]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    try {
      if (editTarget) {
        await api(`/api/providers/${encodeURIComponent(editTarget.id)}`, {
          method: "PATCH",
          body: {
            name: name.trim(),
            executable: executable.trim(),
            nativeConfig: nativeConfig.trim(),
            ...(hasPaths ? { env } : {}),
            allowEnv: envList,
            startupPolicy,
            inheritPath,
            enableProjectConfig,
            // Sent only when the form offered it (a Daemon before v0.9.0 does not).
            ...(pinChoices.length > 0 ? { treatAs } : {}),
          },
        });
        toast("Provider 설정을 저장했습니다. 재시작하면 적용됩니다.", "success");
      } else {
        const created = await api<{ lifecycle: string; error?: string }>("/api/providers", {
          method: "POST",
          body: {
            id: id.trim(),
            name: name.trim(),
            protocol,
            management,
            ...(profilePath.trim() ? { profile: profilePath.trim() } : {}),
            executable: executable.trim(),
            ...(protocol === "v2" && nativeConfig.trim() ? { nativeConfig: nativeConfig.trim() } : {}),
            ...(hasPaths ? { env } : {}),
            allowEnv: envList,
            startupPolicy,
            inheritPath,
            enableProjectConfig,
            ...(protocol === "v2" ? { todoTool } : {}),
            ...(protocol === "v2" && pinChoices.length > 0 && treatAs ? { treatAs } : {}),
            startNow: true,
          },
        });
        if (created?.lifecycle === "failed") toast("Provider를 등록했지만 시작하지 못했습니다.", "error", created.error);
        else toast(`새 ${protocolLabel(protocol)} Provider를 등록했습니다`, "success");
      }
      setFormOpen(false);
    } catch (err) {
      toast("저장 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setSaving(false);
    }
  }

  async function confirmDelete() {
    if (!deleteTarget) return;
    try {
      await api(`/api/providers/${encodeURIComponent(deleteTarget.id)}`, { method: "DELETE" });
      toast(`${deleteTarget.name} 등록을 삭제했습니다`, "info");
    } catch (err) {
      toast("삭제 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  return (
    <div className="h-full overflow-y-auto px-5 py-6">
      <div className="max-w-4xl mx-auto space-y-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2.5">
            <Button size="sm" variant="ghost" onClick={openOverview}>
              <ArrowLeft size={14} /> 돌아가기
            </Button>
            <div>
              <h1 className="text-[20px] font-bold text-text">Provider 관리</h1>
              <p className="text-[12px] text-dim">
                OpenCode V2, OMP(ACP), Pi(RPC) 바이너리와 각자의 프로필·설정을 독립적으로 등록하고 실행합니다.
              </p>
            </div>
          </div>
          <Button variant="primary" onClick={openAdd}>
            <Plus size={14} /> Provider 추가
          </Button>
        </div>

        <div className="grid grid-cols-1 md:grid-cols-2 gap-3.5">
          {providers.map((p) => {
            const running = p.lifecycle === "running";
            // Waiting out an automatic restart's back-off is not a transition
            // in progress: the user may start it now or stop it.
            const waiting = autoRestartWaiting(p);
            const restartNotice = autoRestartNotice(p);
            const notice = distributionNotice(p);
            const busy = busyId === p.id || p.lifecycle === "starting" || (p.lifecycle === "restarting" && !waiting) || p.lifecycle === "stopping";
            const lifecycleBadge =
              p.lifecycle === "running"
                ? "text-success bg-success/12 border-success/35"
                : p.lifecycle === "failed"
                  ? "text-danger bg-danger/12 border-danger/35"
                  : p.lifecycle === "starting" || p.lifecycle === "restarting"
                    ? "text-status-running bg-status-running/12 border-status-running/35"
                    : "text-dim bg-panel2 border-border";

            return (
              <div key={p.id} className="rounded-xl bg-panel border border-border p-4 flex flex-col gap-3">
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex items-center gap-2">
                      <span className="font-semibold text-[15px] text-text truncate">{p.name}</span>
                      <Badge className="font-mono">{protocolLabel(p.protocol)}</Badge>
                      <Badge className="font-mono">{p.version}</Badge>
                    </div>
                    <div className="text-[12px] font-mono text-faint mt-0.5 truncate">{p.id}</div>
                  </div>
                  <Badge className={lifecycleBadge}>
                    {p.lifecycle === "running" ? "실행 중" : p.lifecycle === "failed" ? "오류" : p.lifecycle === "stopped" ? "정지됨" : "전환 중…"}
                  </Badge>
                </div>

                <div className="text-[12px] text-dim space-y-1 bg-panel2/50 rounded-lg p-2.5 border border-border">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-faint">기본 모델</span>
                    <span className="font-mono text-text truncate">{p.defaultModel || p.models?.[0] || "없음"}</span>
                  </div>
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-faint">사용 가능 모델</span>
                    <span className="font-mono tabular-nums text-text">{p.models?.length ?? 0}개 · 에이전트 {p.agents?.length ?? 0}개</span>
                  </div>
                  {p.sessionPath && (
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-faint shrink-0">세션 저장소</span>
                      <span className="font-mono text-text truncate" title={p.sessionPath}>{p.sessionPath}</span>
                    </div>
                  )}
                  {p.nativeConfig && (
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-faint">설정 파일</span>
                      <span className="font-mono text-text truncate max-w-[220px]" title={p.nativeConfig}>{p.nativeConfig}</span>
                    </div>
                  )}
                  {notice && (
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-faint shrink-0">배포 확인</span>
                      <span className={cn("truncate", notice.tone === "warn" ? "text-warning" : "text-text")} title={notice.detail}>{notice.label}</span>
                    </div>
                  )}
                  {running && <ProjectScopeLine provider={p} />}
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-faint">연결 상태</span>
                    <span className="text-text">
                      API {p.health?.api ? "정상" : "끊김"} · 이벤트 {p.health?.stream ? "정상" : "대기"}
                      {p.lastSeen ? ` · ${formatRelativeTime(p.lastSeen)}` : ""}
                    </span>
                  </div>
                </div>

                {p.protocol === "v2" && (
                  <div className="rounded-lg border border-border px-2.5 py-2">
                    <Switch
                      checked={p.todoTool || Boolean(p.capabilities.todoToolFixed)}
                      disabled={p.capabilities.todoToolFixed}
                      onChange={(on) => { if (!busy) void switchTodoTool(p, on); }}
                      label="할 일 도구"
                      description={p.capabilities.reasons.todoTool ?? TODO_TOOL}
                    />
                  </div>
                )}

                {/* A saved grant opens another Project: revoked from here. */}
                {running && projectScopeView(p)?.state === "open" && <SavedGrantRows provider={p.id} />}

                {restartNotice && (
                  <div className="text-[12px] text-status-running bg-status-running/10 border border-status-running/30 rounded-md px-2.5 py-2 break-words">
                    {restartNotice}
                  </div>
                )}

                {p.error && (
                  <div className="text-[12px] text-danger bg-danger/10 border border-danger/30 rounded-md px-2.5 py-2 break-words">
                    {p.error}
                  </div>
                )}

                <div className="flex flex-wrap items-center gap-1.5 pt-1">
                  {!running ? (
                    <>
                      <Button size="xs" variant="primary" disabled={busy || p.protocol === "v1"} onClick={() => void lifecycleAction(p, "start")}>
                        <Play size={12} /> 시작
                      </Button>
                      {waiting && (
                        <Button size="xs" variant="secondary" disabled={busy} onClick={() => void lifecycleAction(p, "stop")}>
                          <Square size={11} /> 종료
                        </Button>
                      )}
                    </>
                  ) : (
                    <>
                      <Button size="xs" variant="secondary" disabled={busy} onClick={() => void lifecycleAction(p, "restart")}>
                        <RotateCw size={12} /> 재시작
                      </Button>
                      <Button size="xs" variant="secondary" disabled={busy} onClick={() => void lifecycleAction(p, "stop")}>
                        <Square size={11} /> 종료
                      </Button>
                    </>
                  )}
                  <Button size="xs" variant="ghost" onClick={() => void viewLogs(p)}>
                    <FileTerminal size={12} /> 로그
                  </Button>
                  {(p.protocol === "v2" || !p.protocol) && (
                    <Button size="xs" variant="ghost" onClick={() => void openConfigEditor(p)}>
                      <FileCode2 size={12} /> opencode.json
                    </Button>
                  )}
                  {p.protocol === "omp-acp" && (
                    <>
                      <Button size="xs" variant="ghost" onClick={() => void openConfigEditor(p, "models.yml")}>
                        <FileCode2 size={12} /> models.yml
                      </Button>
                      <Button size="xs" variant="ghost" onClick={() => void openConfigEditor(p, "config.yml")}>
                        <FileCode2 size={12} /> config.yml
                      </Button>
                    </>
                  )}
                  {p.protocol === "pi-rpc" && (
                    <>
                      <Button size="xs" variant="ghost" onClick={() => void openConfigEditor(p, "models.json")}>
                        <FileCode2 size={12} /> models.json
                      </Button>
                      <Button size="xs" variant="ghost" onClick={() => void openConfigEditor(p, "settings.json")}>
                        <FileCode2 size={12} /> settings.json
                      </Button>
                      <Button size="xs" variant="ghost" onClick={() => void openConfigEditor(p, "mcp.json")}>
                        <FileCode2 size={12} /> mcp.json
                      </Button>
                    </>
                  )}
                  <Button size="xs" variant="ghost" onClick={() => openEdit(p)}>
                    <Settings size={12} /> 편집
                  </Button>
                  {!running && (
                    <Button size="xs" variant="ghost" className="ml-auto text-danger hover:text-danger" onClick={() => setDeleteTarget(p)}>
                      <Trash2 size={12} />
                    </Button>
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </div>

      {/* Add / Edit Provider Modal */}
      <Modal
        open={formOpen}
        onOpenChange={setFormOpen}
        title={editTarget ? `${editTarget.name} 설정 편집` : "Provider 추가"}
        description="OpenCode V2, OMP(ACP) 또는 Pi(RPC) 실행 파일과 프로필 방식을 지정하세요."
      >
        <form onSubmit={saveProvider} className="space-y-3">
          {!editTarget && (
            <>
              <div className="grid grid-cols-2 gap-2.5">
                <div className="space-y-1">
                  <label htmlFor="provider-protocol" className="text-[12px] font-medium text-dim">에이전트 프로토콜</label>
                  <Select id="provider-protocol" value={protocol} onChange={(e) => { setProtocol(e.target.value); setEnv({}); setProfilePath(""); }} className="w-full">
                    <option value="v2">OpenCode (V2)</option>
                    <option value="omp-acp">OMP (ACP)</option>
                    <option value="pi-rpc">Pi (RPC)</option>
                  </Select>
                </div>
                <div className="space-y-1">
                  <label htmlFor="provider-management" className="text-[12px] font-medium text-dim">프로필 방식</label>
                  <Select id="provider-management" value={management} onChange={(e) => setManagement(e.target.value)} className="w-full">
                    <option value="external">기존 사용자 프로필 공유</option>
                    <option value="managed">격리 프로필 새로 생성</option>
                  </Select>
                </div>
              </div>
              <div className="space-y-1">
                <label className="text-[12px] font-medium text-dim">Provider ID</label>
                <Input value={id} onChange={(e) => setId(e.target.value)} placeholder={protocol === "omp-acp" ? "예: omp-local" : protocol === "pi-rpc" ? "예: pi-local" : "예: team-opencode"} required />
              </div>
            </>
          )}
          <div className="space-y-1">
            <label className="text-[12px] font-medium text-dim">표시 이름</label>
            <Input value={name} onChange={(e) => setName(e.target.value)} placeholder={protocol === "omp-acp" ? "예: OMP" : protocol === "pi-rpc" ? "예: Pi" : "예: OpenCode 2.5.1 (사내)"} />
          </div>
          <div className="space-y-1">
            <label className="text-[12px] font-medium text-dim">실행 파일 절대 경로</label>
            <Input value={executable} onChange={(e) => setExecutable(e.target.value)} placeholder={protocol === "omp-acp" ? "/home/user/.local/bin/omp" : protocol === "pi-rpc" ? "/home/user/.local/bin/pi" : "/usr/local/bin/opencode"} className="font-mono" required />
          </div>
          {!editTarget && (protocol === "omp-acp" || protocol === "pi-rpc") && (
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-dim">에이전트 프로필 경로 (선택)</label>
              <Input
                value={profilePath}
                onChange={(e) => setProfilePath(e.target.value)}
                placeholder={management === "external" ? (protocol === "omp-acp" ? "비우면 ~/.omp/agent 사용" : "비우면 ~/.pi/agent 사용") : "비우면 ez-code 격리 프로필 자동 생성"}
                className="font-mono"
              />
            </div>
          )}
          {(protocol === "v2" || (!editTarget && !protocol)) && (
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-dim">설정 파일 (opencode.json) 경로 (선택)</label>
              <Input value={nativeConfig} onChange={(e) => setNativeConfig(e.target.value)} placeholder="/opt/team/config/opencode.json" className="font-mono" />
              <p className="text-[12px] text-faint">
                .json 또는 .jsonc 파일의 절대 경로, 또는 이 Provider 프로필의 config 폴더 안에 있는 파일 이름을 입력합니다.
              </p>
            </div>
          )}
          {hasPaths && (
            <ProviderPaths input={{ id: id.trim(), protocol, management, profile: profilePath.trim(), executable: executable.trim(), env }} onChange={setEnv} />
          )}
          <div className="grid grid-cols-2 gap-2.5">
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-dim">허용 환경변수 (쉼표 구분)</label>
              <Input value={allowEnv} onChange={(e) => setAllowEnv(e.target.value)} placeholder="HTTPS_PROXY, TEAM_API_KEY" className="font-mono" />
            </div>
            <div className="space-y-1">
              <label className="text-[12px] font-medium text-dim">시작 정책</label>
              <Select value={startupPolicy} onChange={(e) => setStartupPolicy(e.target.value)} className="w-full">
                <option value="auto">자동 시작</option>
                <option value="manual">수동 시작</option>
              </Select>
            </div>
          </div>
          {pinChoices.length > 0 && (
            <div className="space-y-1">
              <label htmlFor="provider-treat-as" className="text-[12px] font-medium text-dim">고정 버전과 같게 취급</label>
              <Select id="provider-treat-as" value={treatAs} onChange={(e) => setTreatAs(e.target.value)} className="w-full">
                <option value="">취급하지 않음</option>
                {pinChoices.map((pin) => (
                  <option key={pin} value={pin}>OpenCode {versionWith(pin)} 같게</option>
                ))}
              </Select>
              <p className="text-[12px] text-faint">
                공식 배포 파일이 아닌 실행 파일(직접 빌드, 확인하지 않은 버전)에서 대화 압축과 백그라운드 전환을 켭니다. 시작할 때 이 Provider의 API를 고른 버전과 비교해, 빠진 것이 없을 때만 적용합니다. 읽기 전용 리뷰는 공식 파일에서만 켜집니다.
              </p>
            </div>
          )}
          <div className="space-y-2.5 pt-1">
            <Switch
              checked={inheritPath}
              onChange={setInheritPath}
              label="호스트 개발 도구 PATH 전달"
              description="에이전트가 go, node, pnpm, python 등 사용자 개발 도구를 실행할 수 있도록 PATH를 전달합니다."
            />
            <Switch
              checked={enableProjectConfig}
              onChange={setEnableProjectConfig}
              label="프로젝트 설정 (opencode.json · MCP) 허용"
              description="각 프로젝트 루트의 opencode.json, MCP 서버, 플러그인 설정을 활성화합니다."
            />
            {!editTarget && protocol === "v2" && (
              <Switch checked={todoTool} onChange={setTodoTool} label="할 일 도구" description={`${TODO_TOOL} OpenCode 설정 파일은 바꾸지 않습니다.`} />
            )}
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" onClick={() => setFormOpen(false)}>취소</Button>
            <Button type="submit" variant="primary" disabled={saving}>
              {saving ? "저장 중…" : editTarget ? "저장" : "등록 및 시작"}
            </Button>
          </div>
        </form>
      </Modal>

      {/* Provider Config Editor Modal */}
      <Modal
        open={Boolean(configModal)}
        onOpenChange={(o) => { if (!o) setConfigModal(null); }}
        title={`${configModal?.provider.name ?? ""} ${configModal?.file ?? "opencode.json"} 편집`}
        description={configModal?.path}
        className="max-w-2xl"
      >
        {configModal && (
          <div className="space-y-3">
            <textarea
              rows={16}
              spellCheck={false}
              value={configModal.content}
              onChange={(e) => setConfigModal((m) => (m ? { ...m, content: e.target.value, error: "" } : null))}
              className="w-full rounded-lg bg-code-bg border border-border px-3 py-2.5 text-[12px] font-mono text-text outline-none focus:border-accent leading-relaxed"
            />
            {configModal.error && (
              <div role="alert" className="text-[12px] text-danger bg-danger/10 border border-danger/30 rounded-md px-2.5 py-2">
                {configModal.error}
              </div>
            )}
            <div className="flex flex-wrap items-center justify-between gap-2">
              {configModal.format === "json" ? (
                <Button
                  size="xs"
                  variant="ghost"
                  onClick={() => {
                    try {
                      const formatted = JSON.stringify(JSON.parse(configModal.content), null, 2) + "\n";
                      setConfigModal((m) => (m ? { ...m, content: formatted, error: "" } : null));
                    } catch (e) {
                      setConfigModal((m) =>
                        m ? { ...m, error: `JSON 문법 오류: ${e instanceof Error ? e.message : String(e)}` } : null,
                      );
                    }
                  }}
                >
                  JSON 포맷 정리
                </Button>
              ) : (
                <div className="flex items-center gap-2">
                  <span className="text-[12px] text-faint font-mono">YAML</span>
                  {configModal.provider.protocol === "omp-acp" && configModal.file === "models.yml" && (
                    <Button
                      size="xs"
                      variant="ghost"
                      onClick={() => {
                        const snippet = [
                          "# 사내 게이트웨이 프롬프트 캐시·확장 헤더 예시 (OMP 19.8+ compat)",
                          "# providers:",
                          "#   pics:",
                          "#     compat:",
                          "#       sessionHeader: X-Session-Id",
                          "#       promptCacheSessionHeader: X-Prompt-Cache-Key",
                          "#       extraBody:",
                          "#         cache_control: ephemeral",
                          "",
                        ].join("\n");
                        setConfigModal((m) =>
                          m
                            ? {
                                ...m,
                                content: (m.content.endsWith("\n") || !m.content ? m.content : `${m.content}\n`) + snippet,
                                error: "",
                              }
                            : null,
                        );
                        toast("OMP compat 캐시 헤더 예시 스니펫을 추가했습니다", "info");
                      }}
                    >
                      사내 캐시 헤더 스니펫 삽입
                    </Button>
                  )}
                </div>
              )}
              <div className="flex items-center gap-2">
                <Button variant="ghost" onClick={() => setConfigModal(null)}>취소</Button>
                <Button variant="secondary" disabled={configModal.saving} onClick={() => void saveConfigEditor(false)}>
                  저장
                </Button>
                {configModal.provider.lifecycle === "running" && (
                  <Button variant="primary" disabled={configModal.saving} onClick={() => void saveConfigEditor(true)}>
                    <RotateCw size={12} /> 저장 후 재시작
                  </Button>
                )}
              </div>
            </div>
          </div>
        )}
      </Modal>

      {/* Diagnostic Logs Modal */}
      <Modal
        open={Boolean(logModal)}
        onOpenChange={(o) => { if (!o) setLogModal(null); }}
        title={logModal?.title ?? "진단 로그"}
        className="max-w-2xl"
      >
        <pre className="p-3 rounded-lg bg-code-bg border border-border text-[12px] font-mono text-text overflow-x-auto max-h-[60dvh] whitespace-pre-wrap break-all">
          {logModal?.logs}
        </pre>
      </Modal>

      <ConfirmDialog
        open={Boolean(deleteTarget)}
        onOpenChange={(o) => { if (!o) setDeleteTarget(null); }}
        title="Provider 등록 삭제"
        description={`"${deleteTarget?.name ?? ""}" 등록을 제거합니다. 기존 OpenCode 바이너리와 대화 이력 파일은 삭제되지 않습니다.`}
        confirmLabel="등록 삭제"
        danger
        onConfirm={confirmDelete}
      />

      {/* Active-work 409 Impact Confirmation Modal */}
      <Modal
        open={Boolean(impactConfirm)}
        onOpenChange={(o) => { if (!o) setImpactConfirm(null); }}
        title={`${impactConfirm?.provider.name ?? ""} ${impactConfirm?.action === "stop" ? "종료" : "재시작"} 확인`}
        description={impactConfirm?.message}
      >
        <div className="space-y-3">
          {impactConfirm && impactConfirm.affected.length > 0 && (
            <div className="max-h-48 overflow-y-auto space-y-1.5 rounded-lg border border-warning/35 bg-warning/8 p-2.5">
              {impactConfirm.affected.map((item, idx) => (
                <div key={item.key || idx} className="flex items-center justify-between gap-2 text-[12px]">
                  <span className="truncate text-text font-medium">
                    {item.project ? `${item.project} · ` : ""}{item.title || item.key || "활성 작업"}
                  </span>
                  <Badge className="text-[12px] text-warning border-warning/35 shrink-0">{item.reason || "진행 중"}</Badge>
                </div>
              ))}
            </div>
          )}
          <div className="flex justify-end gap-2 pt-1">
            <Button variant="ghost" onClick={() => setImpactConfirm(null)}>취소</Button>
            <Button
              variant="danger"
              disabled={busyId !== ""}
              onClick={() => {
                if (!impactConfirm) return;
                const { provider: target, action: act, token } = impactConfirm;
                setImpactConfirm(null);
                void lifecycleAction(target, act, token);
              }}
            >
              확인하고 {impactConfirm?.action === "stop" ? "종료" : "재시작"}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  );
}
