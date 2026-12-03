import { useEffect, useState } from "react";
import { FolderGit2, GitFork } from "lucide-react";
import { Dialog, DialogContent } from "./ui/dialog";
import { api, type Project } from "./state";

export function AddProject({
  open,
  onOpenChange,
  registered,
  cloneRoot,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  registered: (project: Project) => void;
  cloneRoot: string;
}) {
  const [tab, setTab] = useState<"local" | "github">("local");
  const [directory, setDirectory] = useState(""),
    [repository, setRepository] = useState(""),
    [login, setLogin] = useState(false);
  const [pending, setPending] = useState(false),
    [error, setError] = useState("");
  useEffect(() => {
    if (open) {
      setError("");
      setDirectory("");
      setRepository("");
      setLogin(false);
    }
  }, [open]);
  const slug = repository
    .trim()
    .replace(/^https:\/\/github\.com\//, "")
    .replace(/\/$/, "")
    .replace(/\.git$/, "")
    .toLowerCase();
  return (
    <Dialog
      open={open}
      onOpenChange={(v) => {
        if (!pending) onOpenChange(v);
      }}
    >
      <DialogContent title="프로젝트 등록">
        <div className="project-source">
          <button
            type="button"
            aria-pressed={tab === "local"}
            onClick={() => {
              setTab("local");
              setError("");
            }}
            disabled={pending}
          >
            <FolderGit2 size={15} />
            로컬 폴더
          </button>
          <button
            type="button"
            aria-pressed={tab === "github"}
            onClick={() => {
              setTab("github");
              setError("");
            }}
            disabled={pending}
          >
            <GitFork size={15} />
            GitHub 복제
          </button>
        </div>
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            if (pending) return;
            setError("");
            setPending(true);
            try {
              const p = await api<Project>(
                "/api/projects",
                tab === "local"
                  ? { directory: directory.trim() }
                  : { repository: repository.trim(), useGitHubLogin: login },
              );
              registered(p);
              onOpenChange(false);
            } catch (err) {
              setError(err instanceof Error ? err.message : "등록 실패");
            } finally {
              setPending(false);
            }
          }}
        >
          {tab === "local" ? (
            <label>
              WSL 프로젝트 경로
              <input
                required
                placeholder="~/projects/my-app"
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
                  onChange={(e) => setLogin(e.target.checked)}
                />
                이 복제에 호스트의 GitHub CLI 로그인 사용
              </label>
            </>
          )}
          {error && <p role="alert">{error}</p>}
          <button className="primary" disabled={pending}>
            {pending
              ? tab === "github"
                ? "복제 중…"
                : "등록 중…"
              : tab === "github"
                ? "복제 후 등록"
                : "폴더 등록"}
          </button>
        </form>
      </DialogContent>
    </Dialog>
  );
}
