import { useEffect, useRef, useState } from "react";
import { FolderOpen, FolderPlus, Import, Search } from "lucide-react";
import { GITHUB_HOSTS, PUBLIC_GITHUB } from "../../lib/github-host";
import { GitHubCloneFields } from "./GitHubCloneFields";
import { GithubIcon } from "../GithubIcon";
import { api, ApiError } from "../../lib/api";
import { buildImportApplyBody } from "../../lib/contracts";
import {
  hasProjectTrust,
  registrationRequest,
  WIDE_CONFIRM_IMPORT_LABEL,
  WIDE_CONFIRM_LABEL,
  wideConfirmable,
  wideRefusal,
  withTrustAnswer,
} from "../../lib/project-trust";
import type { ImportCandidate, Project } from "../../lib/types";
import { cn, formatRelativeTime } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { DialogActions, Modal } from "../../ui/dialog";
import { FormError, Tick } from "../../ui/form";
import { segment, SEGMENTS } from "../../ui/segment";
import { Badge, Button, Input, Select } from "../../ui/primitives";
import { TrustAnswerField, WideNotice } from "../ProjectTrust";

type Tab = "local" | "new" | "github" | "import";

function candidateKey(item: ImportCandidate): string {
  return `${item.directory}\0${item.native ?? ""}`;
}

/** One session or folder a Provider knows, to take over or not. */
function CandidateRow({
  item,
  name,
  checked,
  busy,
  onToggle,
}: {
  item: ImportCandidate;
  name: string;
  checked: boolean;
  busy: boolean;
  onToggle: (item: ImportCandidate) => void;
}) {
  const out = !item.available || item.registered;
  return (
    <li>
      <label className={cn("flex items-start gap-2 px-2.5 py-2", out ? "opacity-60 cursor-not-allowed" : "cursor-pointer hover:bg-panel2/60")}>
        <input type="checkbox" disabled={busy || out} checked={checked} onChange={() => onToggle(item)} className="mt-0.5 accent-accent" />
        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1.5">
            <span className="min-w-0 truncate font-medium text-text">{name}</span>
            {item.registered && <Badge>이미 등록됨</Badge>}
            {!item.available && <Badge tone="warn">경로 없음</Badge>}
          </span>
          <span className="block truncate font-mono text-faint">{item.directory}</span>
          {item.updated ? <span className="block text-faint">{formatRelativeTime(item.updated)}</span> : null}
        </span>
      </label>
    </li>
  );
}

export function AddProjectModal() {
  const open = useUI((s) => s.addProjectOpen);
  const setOpen = useUI((s) => s.setAddProjectOpen);
  const openDraftSession = useUI((s) => s.openDraftSession);
  const providers = useAppStore((s) => s.providers);
  const features = useAppStore((s) => s.features);
  const trustAsked = hasProjectTrust(features);

  const [tab, setTab] = useState<Tab>("local");
  const [directory, setDirectory] = useState("");
  const [githubHost, setGithubHost] = useState(PUBLIC_GITHUB);
  const [repository, setRepository] = useState("");
  const [useGitHubLogin, setUseGitHubLogin] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  // The answer to the repository-config question, asked anew for every
  // registration: unchecked when the dialog opens and when the tab changes.
  const [trust, setTrust] = useState(false);
  // The Daemon's sentence after it called the path wide; while set, the
  // submit resends with `confirmWide`. Editing the path clears it.
  const [wide, setWide] = useState("");
  const [seenOpen, setSeenOpen] = useState(open);
  if (open !== seenOpen) {
    setSeenOpen(open);
    if (open) {
      setUseGitHubLogin(false);
      setTrust(false);
      setWide("");
    }
  }

  // Import state (matches GET/POST /api/import contract)
  const [importProvider, setImportProvider] = useState("");
  const [importEpoch, setImportEpoch] = useState("");
  const [importQuery, setImportQuery] = useState("");
  const [importNextCursor, setImportNextCursor] = useState("");
  // A cursor belongs to the submitted query. The text box may already
  // contain the next query while the old results are still visible.
  const [pageQuery, setPageQuery] = useState("");
  const preview = useRef<AbortController | null>(null);
  useEffect(() => () => preview.current?.abort(), []);
  const [importSessions, setImportSessions] = useState<ImportCandidate[]>([]);
  const [importProjects, setImportProjects] = useState<ImportCandidate[]>([]);
  const [selectedKeys, setSelectedKeys] = useState<Record<string, { directory: string; native?: string }>>({});
  const [loadingImport, setLoadingImport] = useState(false);

  async function submitLocalOrGitHub(e: React.FormEvent) {
    e.preventDefault();
    if (busy) return;
    // This form is not shown on the import tab; the narrowing is for the types.
    const formTab = tab === "import" ? "local" : tab;
    setBusy(true);
    setError("");
    try {
      const { endpoint, body } = registrationRequest(
        formTab,
        { directory, repository, useGitHubLogin, githubHost },
        { trust, confirmWide: Boolean(wide) },
        features,
      );
      const project = await api<Project>(endpoint, { method: "POST", body });
      toast(`"${project.name}" 프로젝트를 등록했습니다`, "success");
      setDirectory("");
      setRepository("");
      setTrust(false);
      setWide("");
      setOpen(false);
      // An untrusted Project opens too: the new-session screen shows the
      // trust notice there, with the button that answers it.
      openDraftSession(project.id);
    } catch (err) {
      const sentence = wideConfirmable(formTab) ? wideRefusal(features, err) : "";
      if (sentence) setWide(sentence);
      else setError(err instanceof ApiError ? err.message : "프로젝트를 등록하지 못했습니다.");
    } finally {
      setBusy(false);
    }
  }

  async function loadImportPreview(pid: string, opts?: { q?: string; cursor?: string; append?: boolean }) {
    if (busy) return;
    preview.current?.abort();
    setImportProvider(pid);
    setError("");
    setWide("");
    if (pid !== importProvider || !opts?.append) setTrust(false);
    if (!opts?.append) {
      // Never let a failed provider switch leave the previous list or
      // its selection eligible for an import under the new provider.
      setImportEpoch("");
      setImportSessions([]);
      setImportProjects([]);
      setImportNextCursor("");
      setSelectedKeys({});
    }
    if (!pid) {
      setLoadingImport(false);
      return;
    }
    const controller = new AbortController();
    preview.current = controller;
    setLoadingImport(true);
    try {
      const params = new URLSearchParams({ provider: pid });
      const q = opts?.append ? pageQuery : (opts?.q ?? importQuery).trim();
      if (q) params.set("q", q);
      if (opts?.cursor) params.set("cursor", opts.cursor);
      const res = await api<{
        epoch: string;
        items?: ImportCandidate[];
        projects?: ImportCandidate[];
        nextCursor?: string;
      }>(`/api/import?${params.toString()}`, { signal: controller.signal });
      if (controller.signal.aborted) return;
      setImportEpoch(res.epoch ?? "");
      setImportNextCursor(res.nextCursor ?? "");
      if (opts?.append) {
        setImportSessions((prev) => [...prev, ...(res.items ?? [])]);
      } else {
        setPageQuery(q);
        setImportSessions(res.items ?? []);
        setImportProjects(res.projects ?? []);
      }
    } catch (err) {
      if (!controller.signal.aborted) setError(err instanceof ApiError ? err.message : "기존 세션을 불러오지 못했습니다.");
    } finally {
      if (!controller.signal.aborted) setLoadingImport(false);
    }
  }

  function toggleCandidate(item: ImportCandidate) {
    const key = candidateKey(item);
    setTrust(false);
    setWide("");
    setSelectedKeys((prev) => {
      const next = { ...prev };
      if (next[key]) delete next[key];
      else next[key] = { directory: item.directory, native: item.native || undefined };
      return next;
    });
  }

  async function applyImport() {
    if (!importProvider || !importEpoch || loadingImport || busy) return;
    const items = Object.values(selectedKeys);
    if (items.length === 0) return;
    setBusy(true);
    setError("");
    try {
      await api("/api/import", {
        method: "POST",
        body: withTrustAnswer(features, buildImportApplyBody(importProvider, importEpoch, items), {
          trust,
          confirmWide: Boolean(wide),
        }),
      });
      toast("선택한 프로젝트와 세션을 가져왔습니다", "success");
      setTrust(false);
      setWide("");
      setOpen(false);
    } catch (err) {
      const sentence = wideRefusal(features, err);
      if (sentence) setWide(sentence);
      else setError(err instanceof ApiError ? err.message : "가져오기에 실패했습니다.");
    } finally {
      setBusy(false);
    }
  }

  const tabs: { id: Tab; label: string; icon: React.ReactNode }[] = [
    { id: "local", label: "로컬 폴더", icon: <FolderOpen size={13} /> },
    { id: "new", label: "새 폴더", icon: <FolderPlus size={13} /> },
    { id: "github", label: "GitHub 복제", icon: <GithubIcon size={13} /> },
    { id: "import", label: "기존 세션 가져오기", icon: <Import size={13} /> },
  ];

  const selectedCount = Object.keys(selectedKeys).length;

  return (
    <Modal open={open} onOpenChange={setOpen} title="프로젝트 등록" className="max-w-lg">
      <div className="space-y-4">
        <div role="tablist" aria-label="등록하는 방법" className={cn(SEGMENTS, "flex-wrap w-full touch:gap-y-[12px]")}>
          {tabs.map((t) => (
            <button
              key={t.id}
              disabled={busy}
              type="button"
              role="tab"
              aria-selected={tab === t.id}
              onClick={() => { setTab(t.id); setError(""); setTrust(false); setWide(""); }}
              className={cn(segment(tab === t.id), "flex-1 max-md:basis-[40%]")}
            >
              {t.icon}
              <span>{t.label}</span>
            </button>
          ))}
        </div>

        {tab !== "import" ? (
          <form onSubmit={submitLocalOrGitHub} className="space-y-3">
            {tab === "github" && features.includes(GITHUB_HOSTS) ? (
              <GitHubCloneFields
                host={githubHost}
                repository={repository}
                useLogin={useGitHubLogin}
                busy={busy}
                onHost={(host, value) => {
                  setGithubHost(host);
                  setUseGitHubLogin(false);
                  setRepository(value);
                  setTrust(false);
                  setError("");
                }}
                onRepository={(value) => { setRepository(value); setTrust(false); setError(""); }}
                onLogin={setUseGitHubLogin}
              />
            ) : tab === "github" ? (
              <>
                <div className="space-y-1">
                  <label className="text-12 font-medium text-dim">저장소 (owner/repo 또는 HTTPS URL)</label>
                  <Input
                    value={repository}
                    disabled={busy}
                    onChange={(e) => { setRepository(e.target.value); setTrust(false); setWide(""); }}
                    placeholder="예: owner/my-repo"
                    className="font-mono"
                    autoFocus
                    required
                  />
                </div>
                <Tick checked={useGitHubLogin} disabled={busy} onChange={setUseGitHubLogin}>비공개 저장소 복제 시 호스트 GitHub CLI 로그인 사용</Tick>
              </>
            ) : (
              <div className="space-y-1">
                <label className="text-12 font-medium text-dim">
                  {tab === "new" ? "새로 만들 폴더 절대 경로" : "프로젝트 폴더 절대 경로"}
                </label>
                <Input
                  value={directory}
                  disabled={busy}
                  onChange={(e) => { setDirectory(e.target.value); setTrust(false); setWide(""); }}
                  placeholder="/home/user/projects/my-app"
                  className="font-mono"
                  autoFocus
                  required
                />
                <p className="text-12 text-faint">
                  같은 Git 저장소의 Worktree를 등록하면 자동으로 하나의 프로젝트로 묶입니다.
                </p>
              </div>
            )}

            {trustAsked && <TrustAnswerField checked={trust} onChange={setTrust} disabled={busy} />}
            {wide && <WideNotice sentence={wide} />}
            <FormError>{error}</FormError>
            <DialogActions>
              <Button variant="ghost" onClick={() => setOpen(false)}>취소</Button>
              <Button type="submit" variant="primary" disabled={busy} {...(wide ? { "data-project-wide": "confirm" } : {})}>
                {busy ? "처리 중…" : wide ? WIDE_CONFIRM_LABEL : tab === "github" ? "복제 및 등록" : tab === "new" ? "폴더 생성 및 등록" : "등록하기"}
              </Button>
            </DialogActions>
          </form>
        ) : (
          <div className="space-y-3">
            <div className="space-y-1">
              <label className="text-12 font-medium text-dim">가져올 OpenCode Provider</label>
              <Select
                value={importProvider}
                disabled={busy}
                onChange={(e) => void loadImportPreview(e.target.value, { q: importQuery })}
                className="w-full"
              >
                <option value="">Provider 선택…</option>
                {providers.filter((p) => p.lifecycle === "running").map((p) => (
                  <option key={p.id} value={p.id}>{p.name} ({p.version})</option>
                ))}
              </Select>
            </div>

            {importProvider && (
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  void loadImportPreview(importProvider, { q: importQuery });
                }}
                className="flex gap-1.5"
              >
                <Input
                  value={importQuery}
                  disabled={busy}
                  onChange={(e) => setImportQuery(e.target.value)}
                  placeholder="세션 제목 검색…"
                />
                <Button type="submit" variant="secondary" disabled={busy || loadingImport}>
                  <Search size={13} /> 조회
                </Button>
              </form>
            )}

            {loadingImport && importSessions.length === 0 && (
              <div className="text-13 text-dim py-4 text-center">기존 세션을 조회하는 중…</div>
            )}

            {!loadingImport && importProvider && importSessions.length === 0 && importProjects.length === 0 && (
              <div className="text-12 text-faint py-4 text-center">가져올 수 있는 세션이나 프로젝트가 없습니다.</div>
            )}

            {(importSessions.length > 0 || importProjects.length > 0) && (
              <div className="max-h-64 overflow-y-auto divide-y divide-border rounded-lg border border-border bg-bg text-12">
                {importSessions.length > 0 && (
                  <div>
                    <div className="px-2.5 pt-2 pb-1 font-semibold text-dim">기존 세션 ({importSessions.length})</div>
                    <ul className="divide-y divide-border">
                      {importSessions.map((item) => (
                        <CandidateRow
                          key={candidateKey(item)}
                          item={item}
                          name={item.title || item.native || item.directory}
                          checked={Boolean(selectedKeys[candidateKey(item)])}
                          busy={busy}
                          onToggle={toggleCandidate}
                        />
                      ))}
                    </ul>
                    {importNextCursor && (
                      <div className="flex justify-center border-t border-border py-2">
                        <Button
                          size="24"
                          variant="secondary"
                          disabled={busy || loadingImport}
                          onClick={() => void loadImportPreview(importProvider, { cursor: importNextCursor, append: true })}
                        >
                          {loadingImport ? "불러오는 중…" : "더 불러오기"}
                        </Button>
                      </div>
                    )}
                  </div>
                )}

                {importProjects.length > 0 && (
                  <div>
                    <div className="px-2.5 pt-2 pb-1 font-semibold text-dim">프로젝트 폴더 ({importProjects.length})</div>
                    <ul className="divide-y divide-border">
                      {importProjects.map((item) => (
                        <CandidateRow
                          key={candidateKey(item)}
                          item={item}
                          name={item.projectName || item.title || item.directory}
                          checked={Boolean(selectedKeys[candidateKey(item)])}
                          busy={busy}
                          onToggle={toggleCandidate}
                        />
                      ))}
                    </ul>
                  </div>
                )}
              </div>
            )}

            {trustAsked && <TrustAnswerField checked={trust} onChange={setTrust} disabled={busy} importing />}
            {wide && <WideNotice sentence={wide} />}
            <FormError>{error}</FormError>
            <DialogActions>
              <Button variant="ghost" onClick={() => setOpen(false)}>취소</Button>
              <Button
                variant="primary"
                disabled={busy || loadingImport || !importEpoch || selectedCount === 0}
                onClick={() => void applyImport()}
                {...(wide ? { "data-project-wide": "confirm" } : {})}
              >
                {busy ? "가져오는 중…" : wide ? WIDE_CONFIRM_IMPORT_LABEL : `선택 항목 가져오기 (${selectedCount})`}
              </Button>
            </DialogActions>
          </div>
        )}
      </div>
    </Modal>
  );
}
