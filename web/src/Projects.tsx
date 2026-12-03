import { useEffect, useRef, useState } from "react";
import { Download, FolderGit2, FolderPlus, GitFork } from "lucide-react";
import { Dialog, DialogContent } from "./ui/dialog";
import { api, type Project, type Provider } from "./state";
import { NativeImport } from "./NativeImport";

const sources = [
  { key: "local", label: "로컬 폴더", icon: FolderGit2 },
  { key: "new", label: "새 폴더", icon: FolderPlus },
  { key: "github", label: "GitHub 복제", icon: GitFork },
  { key: "import", label: "Native 가져오기", icon: Download },
] as const;

type Repository = { name: string; description?: string; private: boolean };

export function AddProject({
  open,
  onOpenChange,
  registered,
  imported,
  cloneRoot,
  providers,
  openProviderSettings,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  registered: (project: Project) => void;
  imported: (projects: Project[]) => void;
  cloneRoot: string;
  providers: Provider[];
  openProviderSettings: () => void;
}) {
  const [tab, setTab] = useState<(typeof sources)[number]["key"]>("local");
  const [directory, setDirectory] = useState("");
  const [repository, setRepository] = useState("");
  const [login, setLogin] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const [search, setSearch] = useState("");
  const [matches, setMatches] = useState<Repository[]>();
  const [searching, setSearching] = useState(false);
  const [searchError, setSearchError] = useState("");
  const searchingRequest = useRef<AbortController | null>(null);
  const saving = useRef(false);

  function resetSearch() {
    searchingRequest.current?.abort();
    setSearch("");
    setMatches(undefined);
    setSearching(false);
    setSearchError("");
  }
  useEffect(() => {
    if (open) {
      setTab("local");
      setError("");
      setDirectory("");
      setRepository("");
      setLogin(false);
      resetSearch();
    } else {
      searchingRequest.current?.abort();
    }
    return () => searchingRequest.current?.abort();
  }, [open]);

  async function searchRepositories() {
    if (!login || pending || !search.trim()) return;
    searchingRequest.current?.abort();
    const request = new AbortController();
    searchingRequest.current = request;
    setMatches(undefined);
    setSearchError("");
    setSearching(true);
    try {
      const result = await api<{ repositories: Repository[] }>(
        "/api/github/repositories",
        { query: search.trim(), useGitHubLogin: true },
        request.signal,
      );
      if (!request.signal.aborted) setMatches(result.repositories);
    } catch (error) {
      if (!request.signal.aborted)
        setSearchError(
          error instanceof Error
            ? error.message
            : "저장소를 검색하지 못했습니다.",
        );
    } finally {
      if (!request.signal.aborted) setSearching(false);
    }
  }

  const slug = repository
    .trim()
    .replace(/^https:\/\/github\.com\//, "")
    .replace(/\/$/, "")
    .replace(/\.git$/, "")
    .toLowerCase();
  const submitLabel =
    tab === "github"
      ? pending
        ? "복제 중…"
        : "복제 후 등록"
      : tab === "new"
        ? pending
          ? "생성 중…"
          : "폴더 생성 후 등록"
        : pending
          ? "등록 중…"
          : "폴더 등록";
  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        if (!pending && !saving.current) onOpenChange(v);
      }}
    >
      <DialogContent
        title="프로젝트 등록"
        className="modal project-register-modal"
      >
        <div className="project-source">
          {sources.map(({ key, label, icon: Icon }) => (
            <button
              key={key}
              type="button"
              aria-pressed={tab === key}
              disabled={pending}
              onClick={() => {
                if (key === tab) return;
                setTab(key);
                setDirectory("");
                setError("");
                setLogin(false);
                resetSearch();
              }}
            >
              <Icon size={15} />
              {label}
            </button>
          ))}
        </div>
        {tab === "import" ? (
          <NativeImport
            providers={providers}
            busy={pending}
            setBusy={setPending}
            imported={imported}
            openProviderSettings={() => {
              onOpenChange(false);
              openProviderSettings();
            }}
            openProject={(project) => {
              registered(project);
              onOpenChange(false);
            }}
          />
        ) : (
          <>
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                if (pending || saving.current) return;
                setError("");
                saving.current = true;
                setPending(true);
                try {
                  const p = await api<Project>(
                    tab === "new" ? "/api/projects/new" : "/api/projects",
                    tab === "github"
                      ? { repository: repository.trim(), useGitHubLogin: login }
                      : { directory: directory.trim() },
                  );
                  registered(p);
                  onOpenChange(false);
                } catch (error) {
                  setError(
                    error instanceof Error
                      ? error.message
                      : "등록에 실패했습니다.",
                  );
                } finally {
                  saving.current = false;
                  setPending(false);
                }
              }}
            >
              {tab !== "github" ? (
                <label>
                  {tab === "new" ? "새 폴더 경로" : "WSL 프로젝트 경로"}
                  <input
                    required
                    placeholder={
                      tab === "new"
                        ? "/home/me/projects/my-app"
                        : "~/projects/my-app"
                    }
                    disabled={pending}
                    value={directory}
                    onChange={(e) => setDirectory(e.target.value)}
                  />
                </label>
              ) : (
                <>
                  <label>
                    GitHub 저장소
                    <input
                      required
                      placeholder="owner/repository 또는 HTTPS 주소"
                      disabled={pending}
                      value={repository}
                      onChange={(e) => setRepository(e.target.value)}
                    />
                  </label>
                  <small className="destination">
                    복제 위치{" "}
                    <code>
                      {cloneRoot}/
                      {/^[a-z0-9-]+\/[a-z0-9_.-]+$/.test(slug)
                        ? slug
                        : "소유자/저장소"}
                    </code>
                  </small>
                  <label className="github-login">
                    <input
                      type="checkbox"
                      checked={login}
                      disabled={pending}
                      onChange={(e) => {
                        setLogin(e.target.checked);
                        if (!e.target.checked) resetSearch();
                      }}
                    />
                    이 복제에 호스트의 GitHub CLI 로그인 사용
                  </label>
                </>
              )}
              {error && <p role="alert">{error}</p>}
              <button className="primary" disabled={pending}>
                {submitLabel}
              </button>
            </form>
            {tab === "github" && login && (
              <form
                className="repository-search"
                onSubmit={(e) => {
                  e.preventDefault();
                  void searchRepositories();
                }}
              >
                <label>
                  GitHub 저장소 검색
                  <input
                    type="search"
                    value={search}
                    placeholder="저장소 이름"
                    disabled={pending}
                    onChange={(e) => setSearch(e.target.value)}
                  />
                </label>
                <button
                  type="submit"
                  disabled={searching || pending || !search.trim()}
                >
                  {searching ? "검색 중…" : "저장소 검색"}
                </button>
                {searchError && <p role="alert">{searchError}</p>}
                {matches &&
                  (matches.length ? (
                    <ul className="repository-results">
                      {matches.map((match) => (
                        <li key={match.name}>
                          <button
                            type="button"
                            disabled={pending}
                            aria-pressed={repository === match.name}
                            onClick={() => setRepository(match.name)}
                          >
                            <strong>{match.name}</strong>
                            {match.private && <small>비공개</small>}
                            {match.description && (
                              <span>{match.description}</span>
                            )}
                          </button>
                        </li>
                      ))}
                    </ul>
                  ) : (
                    <p className="hint">검색 결과가 없습니다.</p>
                  ))}
              </form>
            )}
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}
