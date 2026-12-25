import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type Ref } from "react";
import { AlertTriangle, Bot, Lock, Plug, Plus, Puzzle, RefreshCw, RotateCw, Search, Sparkles, TerminalSquare } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { applySummary, matchesQuery, pluginSourceLabel, skillOriginLabel, type ApplyResult, type SkillDetail } from "../../lib/extensions";
import { postWithConfirmation, providerPath, sendWithConfirmation, watchMcpChanges } from "../../lib/extensions-api";
import type { AgentExtensionItem, ExtensionItem, ExtensionsResponse } from "../../lib/types";
import type { McpDefinitionView } from "../../lib/extensions";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { ConfirmDialog } from "../../ui/confirm-dialog";
import { Badge, Button, EmptyState, Select } from "../../ui/primitives";
import { useImpactDialog } from "./extensions/ImpactDialog";
import { McpServerCard } from "./extensions/McpServerCard";
import { McpServerDialog, type McpChange } from "./extensions/McpServerDialog";
import { SkillEditDialog, SkillViewDialog } from "./extensions/SkillDialogs";

const catalogPollDelay = 3000;
const mcpPollLimit = 10;
const skillPollLimit = 2;

type Section = "mcp" | "skills" | "agents" | "commands" | "plugins";

const SECTIONS: { id: Section; label: string; icon: React.ReactNode }[] = [
  { id: "mcp", label: "MCP 서버", icon: <Plug size={13} /> },
  { id: "skills", label: "스킬", icon: <Sparkles size={13} /> },
  { id: "agents", label: "에이전트", icon: <Bot size={13} /> },
  { id: "commands", label: "명령", icon: <TerminalSquare size={13} /> },
  { id: "plugins", label: "플러그인", icon: <Puzzle size={13} /> },
];

export function ExtensionsPanel({
  sessionKey,
  workspaceId,
  providerId,
}: {
  sessionKey?: string;
  workspaceId?: string;
  providerId?: string;
}) {
  const providers = useAppStore((s) => s.providers);
  const [chosen, setChosen] = useState("");
  const selectedId = providers.some(p => p.id === chosen) ? chosen : providerId || providers[0]?.id || "";
  const [section, setSection] = useState<Section>("mcp");
  const [query, setQuery] = useState("");
  const panel = useRef<HTMLDivElement>(null);
  const focusPicker = useRef(false);
  useLayoutEffect(() => {
    if (focusPicker.current) panel.current?.querySelector<HTMLSelectElement>("header select")?.focus();
    focusPicker.current = false;
  }, [selectedId]);

  if (!sessionKey && !workspaceId) {
    return <div className="p-4 text-[12.5px] text-faint">세션이나 프로젝트를 선택하면 MCP 서버와 스킬을 관리할 수 있습니다.</div>;
  }

  // Retain the user's filter, not pending actions, dialogs or provider
  // data. Replies to a previous mount cannot change the current controls.
  return (
    <ProviderExtensions
      key={JSON.stringify([workspaceId, selectedId])}
      panel={panel}
      workspaceId={workspaceId}
      selectedId={selectedId}
      setChosen={(id) => { focusPicker.current = true; setChosen(id); }}
      section={section}
      setSection={setSection}
      query={query}
      setQuery={setQuery}
    />
  );
}

function ProviderExtensions({
  panel, workspaceId, selectedId, setChosen, section, setSection, query, setQuery,
}: {
  panel: Ref<HTMLDivElement>;
  workspaceId?: string;
  selectedId: string;
  setChosen: (id: string) => void;
  section: Section;
  setSection: (section: Section) => void;
  query: string;
  setQuery: (query: string) => void;
}) {
  const providers = useAppStore((s) => s.providers);
  const agentExtensions = useAppStore((s) => s.features.includes("provider-ux-v101"));
  const provider = providers.find((p) => p.id === selectedId);
  const isOmpProvider = provider?.protocol === "omp-acp";
  const [ompExts, setOmpExts] = useState<AgentExtensionItem[]>([]);
  const [ompToggling, setOmpToggling] = useState("");
  const [data, setData] = useState<ExtensionsResponse | null>(null);
  const [loadError, setLoadError] = useState("");
  const [reading, setReading] = useState<"idle" | "refresh" | "quiet">("idle");
  const loading = reading === "refresh";
  const [toggling, setToggling] = useState("");
  // An apply result belongs to the provider it was made on; switching hides it.
  const [lastApply, setLastApply] = useState<ApplyResult | null>(null);
  const [applying, setApplying] = useState(false);
  // A snapshot taken when the dialog opens, so re-renders and polls do not reset the form.
  const [serverDialog, setServerDialog] = useState<{ open: boolean; editing?: { name: string; definition: McpDefinitionView } }>({ open: false });
  const [removeServer, setRemoveServer] = useState<string | null>(null);
  const [viewSkill, setViewSkill] = useState<string | null>(null);
  const [skillDialog, setSkillDialog] = useState<{ open: boolean; editing?: SkillDetail }>({ open: false });
  const [removeSkill, setRemoveSkill] = useState<SkillDetail | null>(null);
  const [showBuiltinPlugins, setShowBuiltinPlugins] = useState(false);
  const impact = useImpactDialog();

  const live = useRef(true);
  const request = useRef<AbortController | null>(null);
  useEffect(() => {
    live.current = true;
    return () => {
      live.current = false;
      request.current?.abort();
    };
  }, []);
  const [pollCount, setPollCount] = useState(0);

  const fetchExtensions = useCallback(
    async (quiet: boolean) => {
      if (!live.current || !workspaceId || !selectedId) return;
      request.current?.abort();
      const controller = new AbortController();
      request.current = controller;
      const { signal } = controller;
      // A background notification can supersede a refresh during a save.
      // Keep the old list unavailable until its replacement arrives.
      setReading(current => !quiet || current === "refresh" ? "refresh" : "quiet");
      try {
        const next = await api<ExtensionsResponse>(`/api/workspaces/${encodeURIComponent(workspaceId)}/extensions?provider=${encodeURIComponent(selectedId)}`, { signal });
        if (signal.aborted) return;
        setData(next);
        setLoadError("");
        if (isOmpProvider && agentExtensions) {
          try {
            const ompRes = await api<{ supported: boolean; extensions: AgentExtensionItem[] }>(
              `/api/providers/${encodeURIComponent(selectedId)}/agent-extensions`, { signal },
            );
            if (!signal.aborted) setOmpExts(ompRes.extensions ?? []);
          } catch {
            if (!signal.aborted) setOmpExts([]);
          }
        } else {
          setOmpExts([]);
        }
      } catch (err) {
        if (signal.aborted || quiet) return;
        setLoadError(err instanceof ApiError ? err.message : "확장 정보를 불러오지 못했습니다.");
      } finally {
        if (!signal.aborted) setReading("idle");
      }
    },
    [workspaceId, selectedId, isOmpProvider, agentExtensions],
  );
  const load = useCallback(() => {
    setPollCount(0);
    return fetchExtensions(false);
  }, [fetchExtensions]);

  useEffect(() => {
    setData(null);
    setLoadError("");
    void load();
  }, [load]);

  // A provider restart or start re-reads the profile; refresh when that
  // changes, not on mount (the effect above already loads).
  const lifecycleKey = `${provider?.epoch ?? ""}|${provider?.lifecycle ?? ""}`;
  const seenLifecycle = useRef(lifecycleKey);
  useEffect(() => {
    if (seenLifecycle.current === lifecycleKey) return;
    seenLifecycle.current = lifecycleKey;
    if (provider?.lifecycle === "running") void load();
  }, [lifecycleKey, provider?.lifecycle, load]);

  // The Provider reports when an MCP server's status or resources change:
  // read the list again, quietly, once a burst of reports is over.
  useEffect(() => {
    if (!selectedId) return;
    return watchMcpChanges(selectedId, () => void fetchExtensions(true));
  }, [selectedId, fetchExtensions]);

  // A reload can initially omit built-in skills. Only poll for them on the
  // skills tab. Never let a timer abort a slow read or start another one.
  const connecting = Boolean(data?.online && data.mcp?.some((item) => item.status === "pending"));
  const partialSkills = section === "skills" && data?.online && data.incomplete;
  const pollLimit = connecting ? mcpPollLimit : partialSkills ? skillPollLimit : 0;
  const [hidden, setHidden] = useState(() => typeof document !== "undefined" && document.hidden);
  useEffect(() => {
    const onVisibility = () => setHidden(document.hidden);
    document.addEventListener("visibilitychange", onVisibility);
    return () => document.removeEventListener("visibilitychange", onVisibility);
  }, []);
  useEffect(() => {
    if (!pollLimit) {
      setPollCount(0);
      return;
    }
    if (hidden || reading !== "idle" || pollCount >= pollLimit) return;
    const timer = window.setTimeout(() => {
      setPollCount((n) => n + 1);
      void fetchExtensions(true);
    }, catalogPollDelay);
    return () => window.clearTimeout(timer);
  }, [pollLimit, hidden, reading, pollCount, fetchExtensions]);

  const editable = Boolean(data?.management?.editable);
  const online = Boolean(data?.online);
  const pending = lastApply?.state === "pending" || lastApply?.state === "failed" || Boolean(data?.apply?.pending);

  const lists: Record<Section, ExtensionItem[]> = useMemo(
    () => ({
      mcp: data?.mcp ?? [],
      skills: data?.skills ?? [],
      agents: data?.agents ?? [],
      commands: data?.commands ?? [],
      plugins: data?.plugins ?? [],
    }),
    [data],
  );
  const visible = useMemo(() => lists[section].filter((item) => matchesQuery(item, query)), [lists, section, query]);
  // Built-in plugins are folded away by default, so the tab counts what the list shows.
  const counts: Record<Section, number> = {
    mcp: lists.mcp.length,
    skills: lists.skills.length,
    agents: lists.agents.length,
    commands: lists.commands.length,
    plugins: lists.plugins.filter((p) => p.source !== "builtin").length,
  };

  /** providerId is the provider the change was made on, captured at call time. */
  function afterSave(providerId: string, what: string, apply?: ApplyResult) {
    const summary = applySummary(apply, what);
    toast(summary.title, summary.kind, summary.detail);
    if (!live.current || providerId !== selectedId) return;
    setLastApply(apply ?? null);
    void load();
  }

  const askMcpChange = (name: string, action: McpChange) => {
    const [title, label] = {
      off: [`${name} 서버를 끌까요?`, "끄기"],
      edit: [`${name} 서버 설정을 바꿀까요?`, "바꾸기"],
      delete: [`${name} 서버를 삭제할까요?`, "삭제"],
    }[action];
    return impact.ask(title, "아래 세션이 이 서버의 도구를 쓰고 있을 수 있습니다. 진행하면 실행 중인 작업의 도구 호출이 실패할 수 있습니다.", label);
  };

  async function toggle(name: string, enabled: boolean) {
    const providerId = selectedId;
    setToggling(name);
    try {
      const res = await sendWithConfirmation<{ apply?: ApplyResult }>("PATCH", providerPath(providerId, "mcp", name), { enabled }, askMcpChange(name, "off"));
      if (res) afterSave(providerId, `${name} 서버를 ${enabled ? "켜고" : "끄고"}`, res.apply);
    } catch (err) {
      toast("서버 설정을 바꾸지 못했습니다", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setToggling("");
    }
  }

  async function applyNow() {
    if (!provider) return;
    const providerId = selectedId;
    setApplying(true);
    try {
      const res = await postWithConfirmation<{ apply?: ApplyResult }>(
        providerPath(providerId, "extensions", "apply"),
        { epoch: provider.epoch },
        impact.ask("지금 적용할까요?", "다시 불러오면 아래 세션이 기다리는 승인·질문 요청이 취소됩니다. 실행 중인 작업은 계속됩니다.", "승인 요청을 취소하고 적용"),
      );
      if (res) afterSave(providerId, "변경 사항을", res.apply);
    } catch (err) {
      toast("적용하지 못했습니다", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setApplying(false);
    }
  }

  async function restartProvider() {
    if (!provider) return;
    setApplying(true);
    try {
      const res = await postWithConfirmation(
        providerPath(selectedId, "restart"),
        { epoch: provider.epoch },
        impact.ask(`${provider.name}을(를) 다시 시작할까요?`, "아래 작업이 중단되거나 응답을 기다리던 요청이 사라질 수 있습니다.", "다시 시작"),
      );
      if (res !== null) {
        toast(`${provider.name}을(를) 다시 시작했습니다`, "success");
        setLastApply(null);
        void load();
      }
    } catch (err) {
      toast("다시 시작하지 못했습니다", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setApplying(false);
    }
  }

  const addAction =
    editable && section === "mcp" ? (
      <Button size="sm" variant="primary" onClick={() => setServerDialog({ open: true })}>
        <Plus size={13} /> 서버 추가
      </Button>
    ) : editable && section === "skills" ? (
      <Button size="sm" variant="primary" onClick={() => setSkillDialog({ open: true })}>
        <Plus size={13} /> 스킬 추가
      </Button>
    ) : null;

  const builtinPlugins = section === "plugins" ? visible.filter((p) => p.source === "builtin") : [];
  const listed = section === "plugins" && !showBuiltinPlugins && !query ? visible.filter((p) => p.source !== "builtin") : visible;

  return (
    <div ref={panel} className="flex h-full flex-col" data-testid="extensions-panel">
      <header className="space-y-2.5 border-b border-border px-3 pb-3 pt-3">
        <div className="flex items-center gap-2">
          <div className="min-w-0 flex-1">
            {providers.length > 1 ? (
              <Select aria-label="Provider 선택" value={selectedId} onChange={(e) => setChosen(e.target.value)} className="h-8 w-full max-w-full font-medium">
                {providers.map((p) => (
                  <option key={p.id} value={p.id}>
                    {p.name}
                    {p.management === "external" ? " (외부)" : ""}
                  </option>
                ))}
              </Select>
            ) : (
              <div className="truncate text-[13px] font-semibold text-text">{provider?.name ?? "Provider 없음"}</div>
            )}
          </div>
          <Button size="sm" variant="ghost" onClick={() => void load()} disabled={loading} aria-label="확장 목록 새로고침" className="w-8 px-0">
            <RefreshCw size={13} className={loading ? "animate-spin" : ""} />
          </Button>
        </div>
        <p className="text-[12px] leading-snug text-dim">
          {data && !editable ? "이 확장은 " : "여기서 바꾼 확장은 Provider 프로필에 저장되어 "}
          <span className="text-text">이 Provider를 쓰는 모든 프로젝트</span>에 적용됩니다.
        </p>
        {data && !editable && (
          <div className="flex items-start gap-2 rounded-md border border-border2 bg-panel2 px-2.5 py-2 text-[12px] text-dim" data-testid="extensions-readonly">
            <Lock size={13} className="mt-px shrink-0 text-faint" aria-hidden />
            <span>
              <span className="font-medium text-text">읽기 전용</span> · {data.management?.reason || "ez-code가 관리하지 않는 Provider입니다."}
            </span>
          </div>
        )}
        {data && !online && (
          <div className="flex items-start gap-2 rounded-md border border-warning/30 bg-warning/10 px-2.5 py-2 text-[12px] text-warning">
            <AlertTriangle size={13} className="mt-px shrink-0" aria-hidden />
            <span>Provider가 꺼져 있습니다. {editable ? "변경 사항은 저장되고 시작할 때 적용됩니다." : "시작하면 목록을 볼 수 있습니다."}</span>
          </div>
        )}
        {editable && online && pending && (
          <div
            className={cn(
              "space-y-2 rounded-md border px-2.5 py-2 text-[12px] text-text",
              lastApply?.state === "failed" ? "border-danger/35 bg-danger/10" : "border-accent/35 bg-accent/10",
            )}
            role="status"
            data-testid="extensions-apply-pending"
          >
            <p>
              <span className="font-medium">{lastApply?.state === "failed" ? "적용하지 못함" : "적용 대기"}</span> —{" "}
              {lastApply?.message || "저장한 변경 사항이 아직 OpenCode에 적용되지 않았습니다."}
            </p>
            <div className="flex flex-wrap justify-end gap-1.5">
              {lastApply?.state === "failed" && (
                <Button size="xs" variant="ghost" onClick={() => void restartProvider()} disabled={applying}>
                  <RotateCw size={11} /> Provider 다시 시작
                </Button>
              )}
              <Button size="xs" variant="primary" onClick={() => void applyNow()} disabled={applying}>
                {applying ? "적용 중…" : "지금 적용"}
              </Button>
            </div>
          </div>
        )}
      </header>

      <nav
        role="tablist"
        aria-label="확장 종류"
        className="flex flex-wrap gap-1 border-b border-border px-2 py-1.5"
        onKeyDown={(e) => {
          const index = SECTIONS.findIndex((s) => s.id === section);
          const next =
            e.key === "ArrowRight" ? (index + 1) % SECTIONS.length : e.key === "ArrowLeft" ? (index - 1 + SECTIONS.length) % SECTIONS.length : e.key === "Home" ? 0 : e.key === "End" ? SECTIONS.length - 1 : -1;
          if (next < 0) return;
          e.preventDefault();
          setSection(SECTIONS[next].id);
          document.getElementById(`extensions-tab-${SECTIONS[next].id}`)?.focus();
        }}
      >
        {SECTIONS.map((s) => (
          <button
            key={s.id}
            id={`extensions-tab-${s.id}`}
            type="button"
            role="tab"
            aria-selected={section === s.id}
            aria-controls="extensions-tabpanel"
            tabIndex={section === s.id ? 0 : -1}
            onClick={() => setSection(s.id)}
            className={cn(
              "inline-flex shrink-0 items-center gap-1.5 rounded-md px-2 py-1 text-[12px] transition-colors cursor-pointer",
              section === s.id ? "bg-panel2 font-medium text-text ring-1 ring-border2" : "text-dim hover:bg-panel2/60 hover:text-text",
            )}
          >
            {s.label}
            <span className={cn("font-mono text-[12px]", section === s.id ? "text-dim" : "text-faint")}>{data ? counts[s.id] : "–"}</span>
          </button>
        ))}
      </nav>

      <div className="flex items-center gap-2 px-3 pb-2 pt-2.5">
        <label className="relative min-w-0 flex-1">
          <Search size={13} className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-faint" aria-hidden />
          <input
            type="search"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={`${SECTIONS.find((s) => s.id === section)?.label} 검색`}
            aria-label="확장 검색"
            className="h-8 w-full rounded-md border border-border bg-bg pl-8 pr-2.5 text-[12.5px] text-text placeholder:text-faint outline-none transition-colors focus:border-accent"
          />
        </label>
        {addAction}
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-3 pb-4" role="tabpanel" id="extensions-tabpanel" aria-labelledby={`extensions-tab-${section}`}>
        {data && loadError && (
          <div className="mb-2 flex items-center justify-between gap-2 rounded-md border border-danger/30 bg-danger/10 px-2.5 py-1.5 text-[12px] text-danger" role="alert">
            <span>새로고침하지 못했습니다. 아래 목록은 이전 상태입니다. {loadError}</span>
            <Button size="xs" variant="ghost" onClick={() => void load()}>
              다시 시도
            </Button>
          </div>
        )}
        {!data && loading && <ListSkeleton />}
        {!data && !loading && loadError && (
          <EmptyState
            icon={<AlertTriangle size={18} />}
            title="확장 정보를 불러오지 못했습니다"
            description={loadError}
            action={
              <Button size="sm" onClick={() => void load()}>
                <RefreshCw size={12} /> 다시 시도
              </Button>
            }
          />
        )}
        {data?.incomplete && (
          <div className="mb-2 flex items-center justify-between gap-2 rounded-md border border-border bg-panel2 px-2.5 py-1.5 text-[12px] text-dim">
            <span>OpenCode가 아직 이 작업 경로를 불러오는 중입니다.</span>
            <Button size="xs" variant="ghost" onClick={() => void load()}>
              다시 불러오기
            </Button>
          </div>
        )}
        {data && listed.length === 0 && builtinPlugins.length === 0 && <SectionEmpty section={section} query={query} editable={editable} online={online} />}

        {data && section === "mcp" && (
          <div className="space-y-2">
            {listed.map((item) => (
              <McpServerCard
                // A changed definition remounts the card, dropping a tool list fetched
                // for the old one. Turning it on or off is not a new definition.
                key={`${item.name}\u0000${JSON.stringify({ ...item.definition, disabled: undefined })}`}
                item={item}
                providerId={selectedId}
                online={online}
                canEdit={editable}
                toggling={toggling === item.name}
                onToggle={(enabled) => void toggle(item.name, enabled)}
                onEdit={() => item.definition && setServerDialog({ open: true, editing: { name: item.name, definition: item.definition } })}
                onRemove={() => setRemoveServer(item.name)}
              />
            ))}
          </div>
        )}

        {data && section === "skills" && (
          <ul className="space-y-1">
            {listed.map((item) => (
              <li key={item.id || item.name}>
                <button
                  type="button"
                  disabled={loading}
                  onClick={() => setViewSkill(item.id || item.name)}
                  className="group w-full rounded-md border border-border bg-panel2/40 px-3 py-2 text-left transition-colors hover:border-border2 hover:bg-panel2 cursor-pointer disabled:cursor-wait disabled:opacity-60"
                >
                  <span className="flex items-center justify-between gap-2">
                    <span className="truncate text-[12.5px] font-medium text-text">{item.name}</span>
                    <Badge className={cn("text-[12px]", item.origin === "managed" && "text-accent border-accent/30 bg-accent/10")}>{skillOriginLabel(item.origin)}</Badge>
                  </span>
                  {item.description && <span className="mt-0.5 block text-[12px] leading-snug text-dim line-clamp-2">{item.description}</span>}
                </button>
              </li>
            ))}
          </ul>
        )}

        {data && (section === "agents" || section === "commands" || section === "plugins") && (
          <>
            {section === "plugins" && isOmpProvider && ompExts.length > 0 && (
              <div className="mb-3 space-y-1.5" data-omp-extensions>
                <div className="text-[12px] font-medium text-dim">OMP 에이전트 확장</div>
                <ul className="divide-y divide-border overflow-hidden rounded-md border border-border">
                  {ompExts
                    .filter((ext) => !query || `${ext.name} ${ext.description ?? ""} ${ext.providerId}`.toLowerCase().includes(query.toLowerCase()))
                    .map((ext) => (
                      <li key={ext.id} className="bg-panel2/30 px-3 py-2 flex items-center justify-between gap-2">
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-1.5">
                            <span className="truncate font-mono text-[12px] text-text">{ext.name}</span>
                            {ext.source && <Badge className="text-[12px]">{ext.source}</Badge>}
                          </div>
                          {ext.description && <p className="mt-0.5 text-[12px] text-dim line-clamp-2">{ext.description}</p>}
                        </div>
                        <Button
                          size="xs"
                          variant={ext.enabled ? "secondary" : "ghost"}
                          disabled={ompToggling === ext.providerId}
                          onClick={async () => {
                            const nextEnabled = !ext.enabled;
                            setOmpToggling(ext.providerId);
                            try {
                              await api(`/api/providers/${encodeURIComponent(selectedId)}/agent-extensions/${encodeURIComponent(ext.providerId)}`, {
                                method: "PATCH",
                                body: { enabled: nextEnabled },
                              });
                              setOmpExts((prev) => prev.map((row) => (row.providerId === ext.providerId ? { ...row, enabled: nextEnabled } : row)));
                              toast(`${ext.name} 확장을 ${nextEnabled ? "켰습니다" : "껐습니다"}`, "success");
                            } catch (err) {
                              toast("확장 상태를 변경하지 못했습니다", "error", err instanceof ApiError ? err.message : undefined);
                            } finally {
                              setOmpToggling("");
                            }
                          }}
                        >
                          {ext.enabled ? "켜짐" : "꺼짐"}
                        </Button>
                      </li>
                    ))}
                </ul>
              </div>
            )}
            <ul className="divide-y divide-border overflow-hidden rounded-md border border-border">
              {listed.map((item) => (
                <ReadOnlyRow key={item.name} item={item} section={section} />
              ))}
            </ul>
          </>
        )}
        {data && section === "plugins" && !query && builtinPlugins.length > 0 && (
          <button
            type="button"
            onClick={() => setShowBuiltinPlugins((v) => !v)}
            className="mt-2 w-full rounded-md px-2 py-1.5 text-center text-[12px] text-dim hover:bg-panel2 hover:text-text cursor-pointer"
            aria-expanded={showBuiltinPlugins}
          >
            {showBuiltinPlugins ? "기본 제공 플러그인 숨기기" : `기본 제공 플러그인 ${builtinPlugins.length}개 보기`}
          </button>
        )}
      </div>

      <McpServerDialog
        open={serverDialog.open}
        onOpenChange={(open) => setServerDialog((d) => ({ ...d, open }))}
        providerId={selectedId}
        editing={serverDialog.editing}
        ask={askMcpChange}
        onSaved={(providerId, name, apply) => afterSave(providerId, `${name} 서버를`, apply)}
      />
      <ConfirmDialog
        open={removeServer !== null}
        onOpenChange={(open) => !open && setRemoveServer(null)}
        title={`${removeServer ?? ""} 서버를 삭제할까요?`}
        description="ez-code 관리 설정에서 정의를 지우고 연결을 끊습니다. 이 Provider를 쓰는 모든 프로젝트에서 사라집니다."
        confirmLabel="삭제"
        danger
        onConfirm={async () => {
          const name = removeServer;
          if (!name) return;
          const providerId = selectedId;
          try {
            const res = await sendWithConfirmation<{ apply?: ApplyResult }>("DELETE", providerPath(providerId, "mcp", name), undefined, askMcpChange(name, "delete"));
            if (res) afterSave(providerId, `${name} 서버를 삭제하고`, res.apply);
          } catch (err) {
            toast("서버를 삭제하지 못했습니다", "error", err instanceof ApiError ? err.message : undefined);
          }
        }}
      />
      <SkillViewDialog
        providerId={selectedId}
        workspaceId={workspaceId}
        skillId={viewSkill}
        onOpenChange={(open) => !open && setViewSkill(null)}
        onEdit={(skill) => {
          setViewSkill(null);
          setSkillDialog({ open: true, editing: skill });
        }}
        onDelete={(skill) => {
          setViewSkill(null);
          setRemoveSkill(skill);
        }}
      />
      <SkillEditDialog
        open={skillDialog.open}
        onOpenChange={(open) => setSkillDialog((d) => ({ ...d, open }))}
        providerId={selectedId}
        editing={skillDialog.editing}
        onSaved={(providerId, name, apply) => afterSave(providerId, `${name} 스킬을`, apply)}
      />
      <ConfirmDialog
        open={removeSkill !== null}
        onOpenChange={(open) => !open && setRemoveSkill(null)}
        title={`${removeSkill?.name ?? ""} 스킬을 삭제할까요?`}
        description="스킬 폴더를 지웁니다. 이 Provider를 쓰는 모든 프로젝트에서 사라집니다."
        confirmLabel="삭제"
        danger
        onConfirm={async () => {
          const skill = removeSkill;
          if (!skill) return;
          const providerId = selectedId;
          try {
            const res = await api<{ apply?: ApplyResult }>(providerPath(providerId, "skills", skill.id), { method: "DELETE" });
            afterSave(providerId, `${skill.name} 스킬을 삭제하고`, res.apply);
          } catch (err) {
            toast("스킬을 삭제하지 못했습니다", "error", err instanceof ApiError ? err.message : undefined);
          }
        }}
      />
      {impact.dialog}
    </div>
  );
}

function ReadOnlyRow({ item, section }: { item: ExtensionItem; section: Section }) {
  const failed = section === "plugins" && item.status === "failed";
  const tag = section === "agents" ? (item.status === "primary" ? "기본" : item.status === "subagent" ? "하위" : item.status) : section === "plugins" ? pluginSourceLabel(item.source) : "";
  return (
    <li className="bg-panel2/30 px-3 py-2">
      <div className="flex items-center justify-between gap-2">
        <span className={cn("truncate text-[12.5px] text-text", section !== "agents" && "font-mono text-[12px]")}>
          {section === "commands" ? `/${item.name}` : item.name}
        </span>
        {failed ? <Badge className="text-[12px] text-danger border-danger/30 bg-danger/10">실패</Badge> : tag && <Badge className="text-[12px]">{tag}</Badge>}
      </div>
      {(item.description || item.error) && <p className={cn("mt-0.5 text-[12px] leading-snug line-clamp-2", item.error ? "text-danger" : "text-dim")}>{item.error || item.description}</p>}
    </li>
  );
}

function SectionEmpty({ section, query, editable, online }: { section: Section; query: string; editable: boolean; online: boolean }) {
  if (query) return <p className="px-1 py-6 text-center text-[12px] text-faint">“{query}”와 일치하는 항목이 없습니다.</p>;
  if (!online && !editable) {
    return <EmptyState icon={SECTIONS.find((s) => s.id === section)?.icon} title="목록을 볼 수 없습니다" description="Provider를 시작하면 이 Provider의 확장 목록이 표시됩니다." />;
  }
  const copy: Record<Section, [string, string]> = {
    mcp: ["MCP 서버가 없습니다", editable ? "서버를 추가하면 에이전트가 외부 도구를 쓸 수 있습니다." : "이 Provider에 등록된 MCP 서버가 없습니다."],
    skills: ["스킬이 없습니다", editable ? "자주 쓰는 절차를 스킬로 추가해 보세요." : "이 Provider에 등록된 스킬이 없습니다."],
    agents: ["에이전트가 없습니다", online ? "이 Provider가 제공하는 에이전트가 없습니다." : "Provider를 시작하면 목록이 표시됩니다."],
    commands: ["명령이 없습니다", online ? "이 Provider에 등록된 / 명령이 없습니다." : "Provider를 시작하면 목록이 표시됩니다."],
    plugins: ["플러그인이 없습니다", online ? "기본 제공 외 플러그인이 없습니다." : "Provider를 시작하면 목록이 표시됩니다."],
  };
  const icon = SECTIONS.find((s) => s.id === section)?.icon;
  return <EmptyState icon={icon} title={copy[section][0]} description={copy[section][1]} />;
}

function ListSkeleton() {
  return (
    <div className="space-y-2" aria-busy="true" aria-label="불러오는 중">
      {[0, 1, 2].map((i) => (
        <div key={i} className="h-14 animate-pulse rounded-lg border border-border bg-panel2/50" />
      ))}
    </div>
  );
}
