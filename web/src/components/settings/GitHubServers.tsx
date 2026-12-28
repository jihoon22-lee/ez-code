import { useState } from "react";
import { Check, ChevronDown, Plus, Trash2 } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { githubLoginCommand, PUBLIC_GITHUB } from "../../lib/github-host";
import { useAppStore } from "../../store/app-store";
import { registerGitHubHost, reloadGitHubHosts, removeGitHubHost, useGitHubHosts } from "../../store/github-hosts";
import { Button, Input } from "../../ui/primitives";
import { GithubIcon } from "../GithubIcon";
import { Trouble } from "../work/detail-parts";

const message = (error: unknown, fallback: string) => error instanceof ApiError ? error.message : fallback;

/** Also used inside the project registration form. Enter here must never submit a clone. */
export function AddGitHubServer({ onAdded }: { onAdded?: (host: string) => void }) {
  const [domain, setDomain] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  async function add() {
    if (saving || !domain.trim()) return;
    setSaving(true);
    setError("");
    try {
      const host = await registerGitHubHost(domain);
      setDomain("");
      onAdded?.(host);
    } catch (err) {
      setError(message(err, "서버를 등록하지 못했습니다."));
    } finally {
      setSaving(false);
    }
  }
  return (
    <div className="space-y-1.5">
      <div className="flex items-center gap-2">
        <Input
          value={domain}
          aria-label="GitHub 서버 도메인"
          autoCapitalize="none"
          spellCheck={false}
          autoComplete="off"
          placeholder="github.company.com"
          className="min-w-0 flex-1 font-mono"
          disabled={saving}
          onChange={(event) => { setDomain(event.target.value); setError(""); }}
          onKeyDown={(event) => {
            if (event.key === "Enter" && !event.nativeEvent.isComposing) {
              event.preventDefault();
              void add();
            }
          }}
        />
        <Button variant="primary" className="touch-hit" disabled={saving || !domain.trim()} onClick={() => void add()}>
          <Plus size={14} aria-hidden /> {saving ? "등록 중…" : "서버 추가"}
        </Button>
      </div>
      {error && <p role="alert" className="text-[12px] text-danger">{error}</p>}
    </div>
  );
}

export function GitHubServers() {
  const [open, setOpen] = useState(false);
  const { data, error } = useGitHubHosts(open);
  return (
    <div className="rounded-lg border border-border bg-panel">
      <button type="button" className="flex w-full items-center gap-2.5 px-3 py-2.5 text-left cursor-pointer" aria-expanded={open} onClick={() => setOpen(!open)}>
        <GithubIcon size={16} className="shrink-0 text-accent" />
        <span className="flex-1 min-w-0">
          <span className="block text-[13px] font-medium">GitHub 서버</span>
          <span className="block text-[12px] text-faint">사내 GitHub 도메인 등록 및 연결 확인</span>
        </span>
        <ChevronDown size={15} className={open ? "rotate-180 text-dim" : "text-faint"} aria-hidden />
      </button>
      {open && (
        <div className="border-t border-border p-3 space-y-3">
          <p className="text-[12px] leading-relaxed text-dim">
            GitHub Enterprise의 웹 도메인을 추가하세요. 같은 ez-code를 쓰는 모든 기기에서 사용할 수 있습니다.
          </p>
          <AddGitHubServer />
          {error ? <Trouble text="서버 목록을 읽지 못했습니다." action="다시 시도" onAction={() => void reloadGitHubHosts()} /> :
            data ? <ul className="divide-y divide-border">{data.map((host) => <ServerRow key={host} host={host} />)}</ul> :
              <p role="status" className="text-[12px] text-dim">서버 목록을 읽는 중…</p>}
          <p className="text-[12px] leading-relaxed text-faint">
            연결 확인은 ez-code가 실행되는 PC의 GitHub CLI(gh) 로그인을 사용합니다. 프로젝트별 PR·CI 자동 조회는 프로젝트 설정에서 켜세요.
          </p>
        </div>
      )}
    </div>
  );
}

function ServerRow({ host }: { host: string }) {
  const [status, setStatus] = useState<"idle" | "checking" | "connected" | "confirm" | "removing">("idle");
  const [error, setError] = useState("");
  const projects = useAppStore((s) => s.projects.filter((p) => p.githubLoginHost === host && p.githubLogin).length);
  const busy = status === "checking" || status === "removing";
  async function check() {
    setStatus("checking");
    setError("");
    try {
      await api(`/api/github/hosts/${encodeURIComponent(host)}/check`, { method: "POST", body: {} });
      setStatus("connected");
    } catch (err) {
      setStatus("idle");
      setError(message(err, `연결하지 못했습니다. ${githubLoginCommand(host)} 로그인을 확인하세요.`));
    }
  }
  async function remove() {
    setStatus("removing");
    setError("");
    try {
      await removeGitHubHost(host);
    } catch (err) {
      setError(message(err, "서버 등록을 해제하지 못했습니다."));
      setStatus("idle");
    }
  }
  return (
    <li className="space-y-1.5 py-2">
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="min-w-24 flex-1 font-mono break-all text-[12.5px]">{host}</span>
        {status !== "confirm" && status !== "removing" && (
          <>
            <Button size="xs" className="touch-hit" disabled={busy} onClick={() => void check()} aria-label={`${host} 연결 확인`}>
              {status === "checking" ? "확인 중…" : "연결 확인"}
            </Button>
            {host !== PUBLIC_GITHUB &&
              <Button size="xs" variant="ghost" className="touch-hit" aria-label={`${host} 등록 해제`} disabled={busy} onClick={() => { setStatus("confirm"); setError(""); }}>
                <Trash2 size={14} aria-hidden />
              </Button>}
          </>
        )}
      </div>
      {status === "connected" && <div role="status" className="flex gap-1 items-center text-[12px] text-success"><Check size={13} aria-hidden /> gh 로그인 확인 완료</div>}
      {error && <p role="alert" className="text-[12px] text-danger break-words">{error}</p>}
      {(status === "confirm" || status === "removing") && (
        <div className="rounded-md bg-panel2 p-2 space-y-2 text-[12px] text-dim">
          <p>{projects ? `프로젝트 ${projects}개의 PR·CI 자동 조회도 꺼집니다. ` : ""}복제한 파일과 작업 링크, gh 로그인은 유지됩니다.</p>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" className="touch-hit" disabled={busy} onClick={() => setStatus("idle")}>취소</Button>
            <Button variant="danger" className="touch-hit" disabled={busy} onClick={() => void remove()}>등록 해제</Button>
          </div>
        </div>
      )}
    </li>
  );
}
