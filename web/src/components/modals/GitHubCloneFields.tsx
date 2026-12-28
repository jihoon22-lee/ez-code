import { useState } from "react";
import { LockKeyhole, Plus, Search } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { PUBLIC_GITHUB } from "../../lib/github-host";
import { reloadGitHubHosts, useGitHubHosts } from "../../store/github-hosts";
import { Button, Input, Select } from "../../ui/primitives";
import { AddGitHubServer } from "../settings/GitHubServers";
import { Trouble } from "../work/detail-parts";

type CloneFields = {
  host: string;
  repository: string;
  useLogin: boolean;
  busy: boolean;
  onHost: (host: string, repository: string) => void;
  onRepository: (value: string) => void;
  onLogin: (enabled: boolean) => void;
};

export function GitHubCloneFields({ host, repository, useLogin, busy, onHost, onRepository, onLogin }: CloneFields) {
  const { data: hosts, error } = useGitHubHosts();
  const [adding, setAdding] = useState(false);
  const missing = host !== PUBLIC_GITHUB && !hosts?.includes(host);
  const address = /^https:\/\/([a-z0-9.-]+)\//i.exec(repository.trim())?.[1].toLowerCase();
  function choose(next: string) {
    setAdding(false);
    if (host !== next) onHost(next, next === address ? repository : "");
  }
  return (
    <>
      <div className="space-y-1.5">
        <label htmlFor="clone-host" className="text-[12px] font-medium text-dim">GitHub 서버</label>
        <div className="flex items-center gap-1.5">
          <Select id="clone-host" className="flex-1 min-w-0" value={host} disabled={busy} onChange={(e) => choose(e.target.value)}>
            {missing && <option disabled value={host}>{host} (미등록)</option>}
            {(hosts ?? [PUBLIC_GITHUB]).map((domain) => <option key={domain}>{domain}</option>)}
          </Select>
          <Button disabled={busy} aria-expanded={adding} onClick={() => setAdding(!adding)} className="touch-hit">
            <Plus size={13} aria-hidden /> {adding ? "닫기" : "서버 등록"}
          </Button>
        </div>
        {adding && <div className="rounded-md border border-border p-2"><AddGitHubServer onAdded={choose} /></div>}
        {error ? <Trouble text="등록된 서버를 읽지 못했습니다." action="다시 시도" onAction={() => void reloadGitHubHosts()} /> :
          missing && <p role="alert" className="text-[12px] text-danger">서버 등록이 해제되었습니다. 다른 서버를 선택하세요.</p>}
      </div>
      <div className="space-y-1">
        <label htmlFor="clone-repository" className="text-[12px] font-medium text-dim">저장소 (owner/repo 또는 HTTPS URL)</label>
        <Input
          id="clone-repository"
          value={repository}
          disabled={busy}
          onChange={(event) => {
            const value = event.target.value;
            const domain = /^https:\/\/([a-z0-9.-]+)\//i.exec(value.trim())?.[1].toLowerCase();
            if (domain && domain !== host && hosts?.includes(domain)) onHost(domain, value);
            else onRepository(value);
          }}
          placeholder="owner/my-repo"
          autoCapitalize="none"
          spellCheck={false}
          className="font-mono"
          required
        />
        {address && address !== host && (
          <p role="alert" className="text-[12px] text-warning break-words">주소에 있는 {address} 서버를 먼저 등록하고 선택하세요.</p>
        )}
      </div>
      <label className="flex items-center gap-2 text-[12.5px] text-dim cursor-pointer">
        <input type="checkbox" checked={useLogin} disabled={busy || missing} onChange={(e) => onLogin(e.target.checked)} className="accent-accent" />
        <span className="break-words">{host}의 gh 로그인으로 검색·복제</span>
      </label>
      {useLogin && !missing && <RepositorySearch key={host} host={host} disabled={busy} onPick={onRepository} />}
    </>
  );
}

type Match = { name: string; description?: string; private: boolean };

function RepositorySearch({ host, disabled, onPick }: { host: string; disabled: boolean; onPick: (name: string) => void }) {
  const [term, setTerm] = useState("");
  const [results, setResults] = useState<Match[]>();
  const [error, setError] = useState("");
  const [searching, setSearching] = useState(false);
  async function search() {
    if (disabled || searching) return;
    setSearching(true);
    setError("");
    setResults(undefined);
    try {
      const result = await api<{ repositories: Match[] }>("/api/github/repositories", { method: "POST", body: { githubHost: host, query: term.trim(), useGitHubLogin: true } });
      setResults(result.repositories);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "저장소를 검색하지 못했습니다.");
    } finally {
      setSearching(false);
    }
  }
  return (
    <div className="space-y-2 rounded-lg bg-panel2/50 border border-border p-2">
      <div className="flex items-center gap-1.5">
        <Input
          value={term}
          aria-label="저장소 검색어"
          placeholder="저장소 이름 검색"
          className="min-w-0 flex-1"
          disabled={disabled || searching}
          onChange={(e) => { setTerm(e.target.value); setResults(undefined); setError(""); }}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.nativeEvent.isComposing) {
              e.preventDefault();
              void search();
            }
          }}
        />
        <Button className="touch-hit" disabled={disabled || searching} onClick={() => void search()}>
          <Search size={13} aria-hidden /> {searching ? "검색 중…" : term.trim() ? "검색" : "내 저장소"}
        </Button>
      </div>
      {error && <p role="alert" className="text-[12px] text-danger">{error}</p>}
      {results?.length === 0 && <p role="status" className="text-[12px] text-faint">일치하는 저장소가 없습니다.</p>}
      {results && results.length > 0 && (
        <div className="max-h-44 overflow-y-auto">
          {results.map((repo) => (
            <button key={repo.name} type="button" disabled={disabled} className="touch-hit w-full flex gap-2 items-center text-left text-[12.5px] p-2 rounded-md hover:bg-panel2 cursor-pointer"
              onClick={() => { onPick(repo.name); setResults(undefined); }}>
              <span className="flex-1 min-w-0">
                <span className="block break-all font-mono text-text">{repo.name}</span>
                {repo.description && <span className="block truncate text-faint">{repo.description}</span>}
              </span>
              {repo.private && <LockKeyhole size={13} aria-label="비공개" className="shrink-0 text-dim" />}
            </button>
          ))}
          {results.length === 30 && <p className="text-[12px] text-faint">30개까지 표시합니다. 검색어로 범위를 좁혀 보세요.</p>}
        </div>
      )}
    </div>
  );
}
