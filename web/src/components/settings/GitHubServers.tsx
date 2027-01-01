import { useState } from "react";
import { Plus } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { githubLoginCommand, PUBLIC_GITHUB } from "../../lib/github-host";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { registerGitHubHost, reloadGitHubHosts, removeGitHubHost, useGitHubHosts } from "../../store/github-hosts";
import { Button, Input } from "../../ui/primitives";
import { Group, Row, UnreadRow } from "./SettingsFrame";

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
  const { t } = useT();
  const { data, error } = useGitHubHosts(true);
  return (
    <Group
      title="GitHub 서버"
      holds={t("settings.holds.all")}
      note="연결 확인은 ez-code가 실행되는 PC의 GitHub CLI(gh) 로그인을 사용합니다. 프로젝트마다 PR과 CI를 스스로 확인하게 하려면 그 프로젝트의 설정에서 켜세요."
    >
      {error ? <UnreadRow text="서버 목록을 읽지 못했습니다." onRetry={() => void reloadGitHubHosts()} /> :
        data ? <ul className="divide-y divide-border">{data.map((host) => <ServerRow key={host} host={host} />)}</ul> :
          <Row detail="서버 목록을 읽는 중…" />}
      <div className="space-y-2 px-3.5 py-3">
        <p className="text-12 text-dim break-keep">GitHub Enterprise를 쓰면 그 웹 도메인을 추가하세요.</p>
        <AddGitHubServer />
      </div>
    </Group>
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
    <li className="space-y-2 px-3.5 py-2.5 text-12">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <span className="min-w-24 flex-1 font-mono text-13 text-text break-all">{host}</span>
        {status !== "confirm" && status !== "removing" && (
          <>
            {host !== PUBLIC_GITHUB &&
              <Button size="24" variant="ghost" className="touch-hit" aria-label={`${host} 등록 해제`} disabled={busy} onClick={() => { setStatus("confirm"); setError(""); }}>
                등록 해제…
              </Button>}
            <Button size="24" className="touch-hit" disabled={busy} onClick={() => void check()} aria-label={`${host} 연결 확인`}>
              {status === "checking" ? "확인 중…" : "연결 확인"}
            </Button>
          </>
        )}
      </div>
      {status === "connected" && <p role="status" className="text-success">gh 로그인 확인 완료</p>}
      {error && <p role="alert" className="text-danger [overflow-wrap:anywhere]">{error}</p>}
      {(status === "confirm" || status === "removing") && (
        <div className="space-y-2 text-dim">
          <p className="break-keep">{projects ? `프로젝트 ${projects}개의 PR·CI 자동 조회도 꺼집니다. ` : ""}복제한 파일과 작업 링크, gh 로그인은 유지됩니다.</p>
          <div className="flex justify-end gap-3">
            <Button size="24" variant="ghost" className="touch-hit" disabled={busy} onClick={() => setStatus("idle")}>취소</Button>
            <Button size="24" variant="danger" className="touch-hit" disabled={busy} onClick={() => void remove()}>등록 해제</Button>
          </div>
        </div>
      )}
    </li>
  );
}
