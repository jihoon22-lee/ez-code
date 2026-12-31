import { BenchSummary } from "./BenchSummary";
import { useEffect, useMemo, useRef, useState } from "react";
import { ArrowUp, Folder, FolderPlus, GitBranch, Loader2, Server, Sparkles } from "lucide-react";
import { api, ApiError } from "../lib/api";
import { mergeDraft } from "../lib/draft-merge";
import { textUsage } from "../lib/prompt-limits";
import { holdPrompt } from "../lib/held-prompt";
import { followHeldRequest, retainInactiveFirstPrompt } from "../store/held-requests";
import { restoreInactiveDraft } from "../store/ui/drafts";
import { newSessionDraftKey, writeDraft } from "../lib/new-session-draft";
import { blockingTrust } from "../lib/project-trust";
import { choosesMode, choosesModel, modeName, modeNote } from "../lib/provider-protocols";
import { onlineProviders as onlineOf, rememberChoice, rememberedChoice } from "../lib/session-choice";
import { isImeEnter } from "../lib/shortcuts";
import { useT } from "../lib/use-t";
import { cn, shortPath, workspaceLabel } from "../lib/utils";
import { useAppStore } from "../store/app-store";
import { readMemory, writeMemory } from "../store/composer-memory";
import { launchDraft } from "../store/draft-launch";
import { beginPrompt, submitPrompt, wasResolved } from "../store/pending-prompts";
import { asksInMode } from "../store/project-auto";
import { toast } from "../store/toast-store";
import { useUI } from "../store/ui-store";
import { EzMark } from "../ui/brand";
import { Button } from "../ui/primitives";
import { PresetMenu } from "./presets/PresetMenu";
import { ProjectTrustNotice } from "./ProjectTrust";

const STARTER_PROMPTS = [
  "이 프로젝트의 핵심 구조와 진입점을 요약해 줘",
  "최근 Git 변경 사항을 검토하고 잠재적 버그가 있는지 확인해 줘",
  "테스트를 실행하고 실패하는 항목이 있다면 원인을 분석해 줘",
  "코드 품질과 성능 측면에서 가장 효과적인 개선점을 제안해 줘",
];

export function DraftSessionPane() {
  const { t } = useT();
  const projects = useAppStore((s) => s.projects);
  const providers = useAppStore((s) => s.providers);
  const features = useAppStore((s) => s.features);
  const draftProjectId = useUI((s) => s.draftProjectId);
  const draftWorkspaceId = useUI((s) => s.draftWorkspaceId);
  const openSession = useUI((s) => s.openSession);
  const openProviders = useUI((s) => s.openProviders);
  const setAddProjectOpen = useUI((s) => s.setAddProjectOpen);

  const onlineProviders = useMemo(() => onlineOf(providers), [providers]);

  const [projectId, setProjectId] = useState("");
  const [workspaceId, setWorkspaceId] = useState("");
  const [providerId, setProviderId] = useState("");
  const [model, setModel] = useState("");
  const [variant, setVariant] = useState("");
  const [agent, setAgent] = useState("");
  const [preset, setPreset] = useState("");
  // Kept with the drafts, not in this component: leaving the screen, another
  // tab or a reload must not lose what was typed.
  const draftKey = newSessionDraftKey(draftProjectId);
  const text = useUI((s) => s.drafts[draftKey] ?? "");
  const setText = (next: string) => writeDraft(useUI, draftKey, next);
  const [busy, setBusy] = useState(false);

  const textareaRef = useRef<HTMLTextAreaElement>(null);

  const project = useMemo(
    () => projects.find((p) => p.id === projectId) ?? projects.find((p) => p.id === draftProjectId) ?? projects[0],
    [projects, projectId, draftProjectId],
  );
  const provider = useMemo(
    () => onlineProviders.find((p) => p.id === providerId) ?? onlineProviders[0],
    [onlineProviders, providerId],
  );

  // Initialize defaults when entering draft view or when draftProjectId changes
  useEffect(() => {
    const { projects: curProjects, providers: curProviders } = useAppStore.getState();
    const curOnline = onlineOf(curProviders);
    const initialProject = curProjects.find((p) => p.id === draftProjectId) ?? curProjects[0];
    if (!initialProject) return;
    setProjectId(initialProject.id);

    const remembered = rememberedChoice(initialProject.id);
    const wanted = useUI.getState().draftWorkspaceId;
    const ws =
      initialProject.workspaces.find((w) => w.id === wanted) ??
      initialProject.workspaces.find((w) => w.id === remembered.workspace) ??
      initialProject.workspaces[0];
    setWorkspaceId(ws?.id ?? "");

    const defProv =
      curOnline.find((p) => p.id === initialProject.defaultProvider) ??
      curOnline.find((p) => p.id === remembered.provider) ??
      curOnline[0];
    if (defProv) {
      setProviderId(defProv.id);
      const preferredModel =
        (initialProject.defaultModel && defProv.models.includes(initialProject.defaultModel) && initialProject.defaultModel) ||
        (remembered.model && defProv.models.includes(remembered.model) && remembered.model) ||
        (defProv.defaultModel && defProv.models.includes(defProv.defaultModel) && defProv.defaultModel) ||
        defProv.models[0] ||
        "";
      setModel(preferredModel);
      const preferredAgent =
        (initialProject.defaultAgent && defProv.agents.includes(initialProject.defaultAgent) && initialProject.defaultAgent) ||
        (remembered.agent && defProv.agents.includes(remembered.agent) && remembered.agent) ||
        defProv.agents[0] ||
        "";
      setAgent(preferredAgent);
      const modelVariants = defProv.variants?.[preferredModel] ?? [];
      setVariant(remembered.variant && modelVariants.includes(remembered.variant) ? remembered.variant : "");
    }
    setPreset(""); // its choices are gone with the rest
    textareaRef.current?.focus();
  }, [draftProjectId, draftWorkspaceId, projects.length, onlineProviders.length]);

  // Keep workspace valid when user switches project
  useEffect(() => {
    if (!project) return;
    if (!project.workspaces.some((w) => w.id === workspaceId)) {
      setWorkspaceId(project.workspaces[0]?.id ?? "");
    }
  }, [project, workspaceId]);

  // Keep model / agent / variant valid when user switches provider or model
  useEffect(() => {
    if (!provider) return;
    let nextModel = model;
    if (!provider.models.includes(model)) {
      nextModel =
        (provider.defaultModel && provider.models.includes(provider.defaultModel)
          ? provider.defaultModel
          : provider.models[0]) ?? "";
      setModel(nextModel);
    }
    if (!provider.agents.includes(agent)) {
      setAgent(provider.agents[0] ?? "");
    }
    const variants = provider.variants?.[nextModel] ?? [];
    if (variant && !variants.includes(variant)) {
      setVariant("");
    }
  }, [provider, model, agent, variant]);

  // Auto-grow textarea height smoothly
  useEffect(() => {
    const el = textareaRef.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, 220)}px`;
  }, [text]);

  const variants = useMemo(() => provider?.variants?.[model] ?? [], [provider, model]);
  // Asked of the selected Project and Provider: a Provider that reads no
  // project config starts sessions in an untrusted Project as before, and the
  // project and Provider pickers stay usable so the user can switch.
  const untrusted = blockingTrust(features, projects, project, workspaceId, provider);
  const inputClosed = busy || Boolean(untrusted);
  const usage = textUsage(text.trim());

  async function launch(initialPrompt?: string) {
    if (!project || !workspaceId || !provider || busy || untrusted) return;
    const promptToSend = (initialPrompt ?? text).trim();
    if (textUsage(promptToSend).over) return;
    // The screen's key when the launch began: the text it cleared is that one.
    const launchedKey = draftKey;
    const scope = provider.storageScope ?? "";
    setBusy(true);
    try {
      // The session row, its variant and its run come from the Daemon; the
      // page shows none of them ahead of it (see launchDraft).
      await launchDraft(
        {
          request: api,
          session: (key) => useAppStore.getState().sessionsByKey[key],
          generation: () => useAppStore.getState().generation,
          refreshState: () => useAppStore.getState().refreshState(),
          upsertSession: (row) => useAppStore.getState().upsertSession(row),
          beginPrompt,
          submitPrompt,
          openSession,
          holdPrompt: (key, held, pendingKey) => {
            if (restoreInactiveDraft(key, scope, held)) {
              if (pendingKey) retainInactiveFirstPrompt(key, scope, pendingKey, held);
              return;
            }
            holdPrompt(
              {
                draft: (k) => useUI.getState().drafts[k] ?? "",
                setDraft: (k, t) => writeDraft(useUI, k, t),
                memory: (k) => readMemory(k),
                remember: (k, restored) => writeMemory(k, { restored }),
              },
              key,
              held,
              pendingKey,
            );
            // Linked to its failed bubble: the request ID is stored with the
            // draft, so a reload cannot send the prompt a second time.
            const restored = readMemory(key).restored;
            if (pendingKey && restored?.key === pendingKey) {
              followHeldRequest(key, pendingKey, restored.draft, useUI.getState().drafts[key] ?? "");
            }
          },
          delivered: (key, pending) => wasResolved(key, pending, scope),
          releaseDraft: () => writeDraft(useUI, launchedKey, ""),
          notify: toast,
        },
        {
          project: project.id,
          workspace: workspaceId,
          provider: { id: provider.id, epoch: provider.epoch, storageScope: scope },
          model,
          agent,
          variant,
          preset,
          prompt: promptToSend,
        },
      );
      rememberChoice(project.id, { provider: provider.id, workspace: workspaceId, model, agent, variant });
    } catch (err) {
      toast("세션 시작 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy(false);
    }
  }

  function onKeyDown(e: React.KeyboardEvent<HTMLTextAreaElement>) {
    if (isImeEnter(e)) return;
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      if (text.trim()) void launch();
    }
  }

  if (projects.length === 0) {
    return (
      <div className="h-full flex items-center justify-center px-6 py-10">
        <div className="max-w-md w-full text-center space-y-4">
          <div className="inline-flex justify-center">
            <EzMark size={36} />
          </div>
          <div className="space-y-1.5">
            <h1 className="text-[20px] font-semibold tracking-tight text-text">첫 프로젝트를 등록해 보세요</h1>
            <p className="text-[13px] text-dim leading-relaxed">
              로컬 폴더나 Git 저장소를 등록하면 바로 프롬프트를 입력해 에이전트 세션을 시작할 수 있습니다.
            </p>
          </div>
          <Button variant="primary" size="md" onClick={() => setAddProjectOpen(true)}>
            <FolderPlus size={15} /> 프로젝트 등록
          </Button>
        </div>
      </div>
    );
  }

  if (onlineProviders.length === 0) {
    return (
      <div className="h-full flex items-center justify-center px-6 py-10">
        <div className="max-w-md w-full text-center space-y-4">
          <div className="inline-flex h-11 w-11 items-center justify-center rounded-xl bg-warning/12 border border-warning/35 text-warning">
            <Server size={20} />
          </div>
          <div className="space-y-1.5">
            <h1 className="text-[18px] font-semibold text-text">실행 중인 Provider가 없습니다</h1>
            <p className="text-[13px] text-dim leading-relaxed">
              세션을 시작하려면 먼저 Provider 관리에서 Provider를 시작하거나 새로 등록하세요.
            </p>
          </div>
          <Button variant="primary" size="md" onClick={openProviders}>
            Provider 관리 열기
          </Button>
        </div>
      </div>
    );
  }

  return (
    <div className="h-full overflow-y-auto flex flex-col items-center justify-center px-4 sm:px-6 py-8">
      <div className="w-full max-w-[740px] space-y-6">
        {/* Calm Paseo Welcome Header */}
        <div className="text-center space-y-2.5">
          <div className="inline-flex items-center justify-center">
            <EzMark size={32} />
          </div>
          <h1 className="text-[22px] sm:text-[25px] font-semibold tracking-tight text-text">
            무엇을 함께 작업할까요?
          </h1>
          {project && (
            <p className="text-[12.5px] text-dim flex items-center justify-center gap-1.5">
              <Folder size={13} className="text-folder shrink-0" />
              <span className="font-medium text-text">{project.name}</span>
              <span className="text-faint">·</span>
              <span className="font-mono text-faint truncate max-w-[340px]" title={project.directory}>
                {shortPath(project.directory)}
              </span>
            </p>
          )}
        </div>

        {untrusted && <ProjectTrustNotice {...untrusted} />}

        {/* Hero Prompt-First Composer Card */}
        <div className="rounded-2xl bg-panel border border-border2 shadow-sm focus-within:border-accent/65 transition-colors">
          <textarea
            ref={textareaRef}
            rows={3}
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={onKeyDown}
            placeholder="작업을 지시하세요… (Enter로 즉시 세션 시작, Shift+Enter 줄바꿈)"
            aria-label="새 세션 첫 프롬프트"
            disabled={inputClosed}
            className="w-full resize-none bg-transparent px-4 pt-3.5 pb-2 text-[14.5px] leading-relaxed text-text placeholder:text-faint outline-none"
          />

          {usage.hint && (
            <p role="status" className={`px-4 pb-2 text-[12px] ${usage.over ? "text-danger" : "text-dim"}`}>{usage.hint}</p>
          )}

          {/* Compact Inline Configuration Chips + Send */}
          <div className="flex flex-wrap items-center gap-1.5 px-3 py-2.5 border-t border-border/80">
            <select
              aria-label="프로젝트 선택"
              value={project?.id ?? ""}
              onChange={(e) => setProjectId(e.target.value)}
              disabled={busy}
              className="h-7 max-w-[140px] rounded-md bg-panel2 border border-border hover:border-border2 px-2 text-[12px] font-medium text-text outline-none cursor-pointer"
            >
              {projects.map((p) => (
                <option key={p.id} value={p.id}>{p.name}</option>
              ))}
            </select>

            {project && project.workspaces.length > 1 && (
              <label className="inline-flex items-center gap-1 h-7 rounded-md bg-panel2 border border-border hover:border-border2 px-2 text-[12px] font-mono text-dim">
                <GitBranch size={11} className="shrink-0" />
                <select
                  aria-label="워크트리 선택"
                  value={workspaceId}
                  onChange={(e) => setWorkspaceId(e.target.value)}
                  disabled={busy}
                  className="bg-transparent text-text outline-none max-w-[120px] cursor-pointer"
                >
                  {project.workspaces.map((w) => (
                    <option key={w.id} value={w.id}>{workspaceLabel(w)}</option>
                  ))}
                </select>
              </label>
            )}

            <PresetMenu
              value={preset}
              choice={{ provider: provider?.id ?? "", model, agent, variant }}
              disabled={busy}
              onPick={(id, choice) => {
                setPreset(id);
                if (!choice) return;
                setProviderId(choice.provider);
                setModel(choice.model);
                setAgent(choice.agent);
                setVariant(choice.variant);
              }}
            />

            {onlineProviders.length > 1 && (
              <select
                aria-label="Provider 선택"
                value={provider?.id ?? ""}
                onChange={(e) => setProviderId(e.target.value)}
                disabled={busy}
                className="h-7 max-w-[145px] rounded-md bg-panel2 border border-border hover:border-border2 px-2 text-[12px] text-dim hover:text-text outline-none cursor-pointer"
              >
                {onlineProviders.map((p) => (
                  <option key={p.id} value={p.id}>{p.name}</option>
                ))}
              </select>
            )}

            {(!provider || choosesModel(provider)) && (
              <select
                aria-label="모델 선택"
                value={model}
                onChange={(e) => setModel(e.target.value)}
                disabled={busy}
                className="h-7 max-w-[180px] rounded-md bg-panel2 border border-border hover:border-border2 px-2 text-[12px] font-mono text-text outline-none cursor-pointer"
              >
                {(provider?.models ?? []).map((m) => (
                  <option key={m} value={m}>
                    {m === provider?.defaultModel ? `★ ${m}` : m}
                  </option>
                ))}
              </select>
            )}

            {variants.length > 0 && (
              <select
                aria-label="추론 강도 선택"
                value={variant}
                onChange={(e) => setVariant(e.target.value)}
                disabled={busy}
                className="h-7 rounded-md bg-panel2 border border-border hover:border-border2 px-2 text-[12px] text-dim hover:text-text outline-none cursor-pointer"
              >
                <option value="">기본 강도</option>
                {variants.map((v) => (
                  <option key={v} value={v}>{v}</option>
                ))}
              </select>
            )}

            {provider && features.includes("provider-catalog-v1") && (
              <BenchSummary provider={provider} model={model} thinking={variant} />
            )}

            {provider && choosesMode(provider) && provider.agents.length > 0 && (
              <select
                aria-label="에이전트 모드 선택"
                title={modeNote(provider, agent)}
                value={agent}
                onChange={(e) => setAgent(e.target.value)}
                disabled={busy}
                className="h-7 rounded-md bg-panel2 border border-border hover:border-border2 px-2 text-[12px] text-dim hover:text-text outline-none cursor-pointer"
              >
                {provider.agents.map((a) => (
                  <option key={a} value={a}>{modeName(provider, a)}</option>
                ))}
              </select>
            )}
            {project?.auto && provider && !asksInMode(provider, agent) && (
              <span title={t("auto.short.title")} className="text-12 text-text">{t("auto.short")}</span>
            )}

            <div className="ml-auto flex items-center gap-1.5">
              <button
                type="button"
                disabled={inputClosed}
                onClick={() => void launch("")}
                className="text-[12px] text-faint hover:text-text px-2 h-7 rounded-md hover:bg-panel2 transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
              >
                빈 세션 열기
              </button>
              <button
                type="button"
                disabled={inputClosed || usage.over || !text.trim()}
                onClick={() => void launch()}
                aria-label="세션 시작 및 전송"
                className={cn(
                  "h-8 w-8 rounded-lg inline-flex items-center justify-center transition-colors cursor-pointer",
                  text.trim() && !inputClosed && !usage.over
                    ? "bg-accent text-accent-fg hover:bg-accent-hover"
                    : "bg-panel2 text-faint cursor-not-allowed",
                )}
              >
                {busy ? <Loader2 size={15} className="animate-spin" /> : <ArrowUp size={16} />}
              </button>
            </div>
          </div>
        </div>

        {/* Starter Prompts */}
        <div className="space-y-2">
          <div className="flex items-center gap-1.5 text-[12px] font-medium text-faint px-1">
            <Sparkles size={12} />
            <span>빠르게 시작하기</span>
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
            {STARTER_PROMPTS.map((prompt) => (
              <button
                key={prompt}
                type="button"
                disabled={inputClosed}
                onClick={() => {
                  // Added after what was typed, never in its place.
                  setText(mergeDraft(text, prompt));
                  textareaRef.current?.focus();
                }}
                className="text-left px-3 py-2.5 rounded-xl bg-panel/70 border border-border hover:border-border2 hover:bg-panel text-[12.5px] text-dim hover:text-text transition-colors cursor-pointer disabled:opacity-45 disabled:cursor-not-allowed"
              >
                {prompt}
              </button>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}
