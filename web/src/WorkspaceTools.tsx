import { TerminalTools } from "./TerminalTools";
import { lazy, Suspense, useEffect, useRef, useState } from "react";
import {
  CircleDot,
  File,
  Folder,
  GitBranch,
  GitPullRequest,
  Terminal, X, Home,
} from "lucide-react";
import { api, type Project } from "./state";
import { usePreference } from "./shell-preferences";
import { Dialog, DialogContent } from "./ui/dialog";
import { WorkspaceFinder } from "./WorkspaceFinder";
import { WorkspaceTree } from "./WorkspaceTree";
import "./workspace-tools.css";

const ManagedWorktrees = lazy(() =>
  import("./ManagedWorktrees").then(({ ManagedWorktrees }) => ({ default: ManagedWorktrees })),
);
const WorkspaceInsights = lazy(() => import("./WorkInsights").then(({ WorkspaceInsights }) => ({ default: WorkspaceInsights })));

const CodeReader = lazy(() =>
  import("./WorkspaceCodeReader").then((module) => ({
    default: module.WorkspaceCodeReader,
  })),
);

type FileResult = {
  path: string;
  kind: "text" | "binary" | "large";
  size: number;
  text?: string;
  truncated?: boolean;
};
type Side = "staged" | "unstaged";
type Change = { path: string; staged?: string; unstaged?: string };
type Changes = {
  available: boolean;
  branch?: string;
  changes: Change[];
  truncated?: boolean;
};
type DiffSelection = { path: string; side: Side };
type DiffResult = DiffSelection & {
 reviewed?:string;
  diff: string;
  binary?: boolean;
  truncated?: boolean;
};

type RemoteKind = "pulls" | "issues";
type RemoteItem = {
  number: number;
  title: string;
  state: string;
  author: string;
  updated: string;
  url: string;
  body?: string;
};
type RemoteResult = {
  repository: string;
  items?: RemoteItem[];
  item?: RemoteItem;
  nextPage?: number;
};

const tools = [
  { id: "files", title: "파일", icon: Folder },
  { id: "git", title: "Git 변경", icon: GitBranch },
  { id: "worktrees", title: "관리 Worktree", icon: GitBranch },
  { id: "insights", title: "인사이트", icon: CircleDot },
  { id: "pulls", title: "GitHub PR", icon: GitPullRequest },
  { id: "issues", title: "GitHub 이슈", icon: CircleDot },
  { id: "terminal", title: "터미널", icon: Terminal },
] as const;
type Tool = (typeof tools)[number]["id"];
const sizeFormat = new Intl.NumberFormat("ko-KR", {
  style: "unit",
  unit: "byte",
  unitDisplay: "short",
});
const dateFormat = new Intl.DateTimeFormat("ko-KR", {
  dateStyle: "medium",
  timeStyle: "short",
});

function endpoint(
  workspace: string,
  path: string,
  values?: Record<string, string>,
) {
  const query = values ? "?" + new URLSearchParams(values) : "";
  return "/api/workspaces/" + encodeURIComponent(workspace) + path + query;
}

function failure(error: unknown) {
  return error instanceof Error
    ? error.message
    : "데이터를 불러오지 못했습니다.";
}

function useResource<T>(url: string, post?: Record<string, unknown>) {
  const body = post && JSON.stringify(post);
  const [attempt, setAttempt] = useState(0);
  const [result, setResult] = useState<{
    url: string;
    body?: string;
    attempt: number;
    data?: T;
    error?: string;
    status?: number;
  }>();
  useEffect(() => {
    const abort = new AbortController();
    void api<T>(
      url,
      body === undefined ? undefined : JSON.parse(body),
      abort.signal,
    ).then(
      (data) => {
        if (!abort.signal.aborted) setResult({ url, body, attempt, data });
      },
      (error) => {
        if (!abort.signal.aborted)
          setResult({ url, body, attempt, error: failure(error), status: error.status });
      },
    );
    return () => abort.abort();
  }, [url, body, attempt]);
  return {
    result:
      result?.url === url && result.body === body && result.attempt === attempt
        ? result
        : undefined,
    retry: () => setAttempt((count) => count + 1),
  };
}

function RequestError({ error, retry }: { error: string; retry: () => void }) {
  return (
    <div className="workspace-request-error">
      <p role="alert">{error}</p>
      <button type="button" onClick={retry}>
        다시 불러오기
      </button>
    </div>
  );
}

function FileView({ workspace, path, clear }: { workspace: string; path: string; clear: () => void }) {
  const { result, retry } = useResource<FileResult>(
    endpoint(workspace, "/file", { path }),
  );
  useEffect(() => {
    if (result?.status === 403 || result?.status === 404) clear();
  }, [result?.status, clear]);
  if (result?.error) return <RequestError error={result.error} retry={retry} />;
  if (!result?.data)
    return (
      <p role="status" className="workspace-hint">
        파일을 불러오는 중…
      </p>
    );
  const file = result.data;
  return (
    <>
      <div className="workspace-file-title">
        <strong>{file.path}</strong>
        <small>{sizeFormat.format(file.size)}</small>
      </div>
      {file.kind === "binary" && (
        <p className="workspace-hint">바이너리 파일은 미리 볼 수 없습니다.</p>
      )}
      {file.kind === "large" && (
        <p className="workspace-hint">
          미리보기 크기 제한을 초과한 파일입니다.
        </p>
      )}
      {file.truncated && file.text !== undefined && (
        <p className="workspace-hint">파일 일부를 표시합니다.</p>
      )}
      {file.text !== undefined && file.kind !== "binary" && (
        <Suspense
          fallback={
            <p role="status" className="workspace-hint">
              코드 뷰어를 여는 중…
            </p>
          }
        >
          <CodeReader
            path={file.path}
            text={file.text}
            key={workspace + ":" + file.path}
          />
        </Suspense>
      )}
    </>
  );
}

const sides: Record<Side, string> = {
  staged: "스테이징됨",
  unstaged: "스테이징 안 됨",
};
const changeLabels: Record<string, string> = {
  added: "추가",
  modified: "수정",
  deleted: "삭제",
  "type-changed": "형식 변경",
  untracked: "추적되지 않음",
  conflicted: "충돌",
};

function GitDiff({
  workspace,
  selection,refresh,
}: {
  workspace: string;
  selection: DiffSelection; refresh:()=>void;
}) {
const [confirm,setConfirm]=useState(""); const [notice,setNotice]=useState(""); const [busy,setBusy]=useState(false);const lock=useRef(false);
  const { result, retry } = useResource<DiffResult>(
    endpoint(workspace, "/diff", {
      path: selection.path,
      side: selection.side,
    }),
  );
  if (result?.error) return <RequestError error={result.error} retry={retry} />;
  if (!result?.data)
    return (
      <p className="workspace-hint" role="status">
        diff를 불러오는 중…
      </p>
    );
  const diff = result.data;
  return (
    <>
      <div className="workspace-file-title">
        <strong>{diff.path}</strong>
        <small>{sides[diff.side]}</small>
      </div>
      {diff.reviewed && (confirm===diff.reviewed ? <div className="actions">
        <span>{diff.side==="staged"?"표시된 변경을 스테이징에서 해제할까요?":"표시된 변경을 스테이징할까요?"}</span>
        <button type="button" disabled={busy} onClick={async()=>{
          if(lock.current)return;lock.current=true;setBusy(true);
          try{await api(endpoint(workspace,"/diff",{path:diff.path,side:diff.side}),{reviewed:confirm});refresh();}
          catch{setNotice("적용 결과를 확인해 주세요. 최신 Diff를 다시 불러옵니다.");refresh();}
          finally{lock.current=false;setBusy(false);setConfirm("");retry();}
        }}>적용</button><button type="button" disabled={busy} onClick={()=>setConfirm("")}>취소</button>
      </div>:<button type="button" onClick={()=>{setNotice("");setConfirm(diff.reviewed!)}}>{diff.side==="staged"?"스테이징 해제":"변경 스테이징"}</button>)}
      {notice && <p role="status">{notice}</p>}
      {diff.binary && (
        <p className="workspace-hint">바이너리 변경은 미리 볼 수 없습니다.</p>
      )}
      {diff.truncated && (
        <p className="workspace-hint">
          미리보기 크기 제한으로 diff 전체를 표시할 수 없습니다.
        </p>
      )}
      {!diff.diff && !diff.binary && !diff.truncated && (
        <p className="workspace-hint">표시할 diff가 없습니다.</p>
      )}
      {!!diff.diff && !diff.binary && (
        <Suspense
          fallback={
            <p className="workspace-hint" role="status">
              diff 뷰어를 여는 중…
            </p>
          }
        >
          <CodeReader
            path={diff.path}
            text={diff.diff}
            diff
            key={workspace + ":" + diff.side + ":" + diff.path}
          />
        </Suspense>
      )}
    </>
  );
}

function GitView({
  workspace,
  selection,
  select,
}: {
  workspace: string;
  selection?: DiffSelection;
  select: (selection?: DiffSelection) => void;
}) {
  const { result, retry } = useResource<Changes>(endpoint(workspace, "/git"));
  useEffect(() => {
    const data = result?.data;
    if (selection && data && !data.truncated && !data.changes?.some((row) => row.path === selection.path && row[selection.side])) select(undefined);
  }, [selection, result, select]);
  if (result?.error) return <RequestError error={result.error} retry={retry} />;
  if (!result?.data)
    return (
      <p className="workspace-hint" role="status">
        Git 상태를 불러오는 중…
      </p>
    );
  const git = result.data;
  return (
    <div className="workspace-local">
      <div className="workspace-list" aria-label="Git 변경 목록">
        <div className="workspace-branch">
          <GitBranch size={15} /> {git.branch ?? "Git"}
        </div>
        {!git.available ? (
          <p className="workspace-hint">Git 작업 경로가 아닙니다.</p>
        ) : (
          <>
            {git.truncated && (
              <p className="workspace-hint">변경 목록 일부를 표시합니다.</p>
            )}
            {!git.changes.length && (
              <p className="workspace-hint">변경된 파일이 없습니다.</p>
            )}
            <ul className="workspace-changes">
              {git.changes.map((change) => (
                <li key={change.path}>
                  <code>{change.path}</code>
                  <div>
                    {(Object.keys(sides) as Side[])
                      .filter((side) => change[side])
                      .map((side) => (
                        <button
                          type="button"
                          key={side}
                          aria-label={`${change.path} ${sides[side]} diff`}
                          aria-pressed={
                            selection?.path === change.path &&
                            selection.side === side
                          }
                          onClick={() => select({ path: change.path, side })}
                        >
                          {sides[side]} ·{" "}
                          {changeLabels[change[side]!] ?? change[side]}
                        </button>
                      ))}
                  </div>
                </li>
              ))}
            </ul>
          </>
        )}
      </div>
      <div className="workspace-view" aria-label="Git diff 보기">
        {git.available && selection ? (
          <GitDiff key={JSON.stringify([workspace,selection.path,selection.side])} workspace={workspace} selection={selection} refresh={retry} />
        ) : (
          <p className="workspace-hint">
            변경 항목을 선택하면 diff를 볼 수 있습니다.
          </p>
        )}
      </div>
    </div>
  );
}

function remoteLink(url: string, kind: RemoteKind, number: number) {
  try {
    const target = new URL(url);
    const segments = target.pathname.split("/");
    if (
      target.protocol === "https:" &&
      target.host === "github.com" &&
      !target.username &&
      !target.password &&
      segments.length === 5 &&
      segments[1] &&
      segments[2] &&
      segments[3] === (kind === "pulls" ? "pull" : "issues") &&
      segments[4] === String(number)
    )
      return target.href;
  } catch {
    // Keep the item available as text when its URL cannot be used.
  }
}

function RemoteView({
  workspace,
  kind, preference,
}: {
  workspace: string;
  preference:string;
  kind: RemoteKind;
}) {
  const [login, setLogin] = useState(false);
  const [rawState,setState]=usePreference(preference+".state","open");
  const state=["open","closed","all"].includes(rawState)?rawState:"open";
  const [rawPage,savePage]=usePreference(preference+".page","1");
  const page=Math.max(1,parseInt(rawPage,10)||1);
  const [rawNumber,saveNumber]=usePreference(preference+".number");
  const number=Number(rawNumber)>0?Number(rawNumber):undefined;
  const setNumber=(n?:number)=>saveNumber(n?String(n):"");
  const title = kind === "pulls" ? "PR" : "이슈";
  const { result, retry } = useResource<RemoteResult>(
    endpoint(workspace, "/github/" + kind),
    number === undefined
      ? { useGitHubLogin: login, page, state }
      : { useGitHubLogin: login, number },
  );
  const remote = result?.data;
  const item = remote?.item;
  const href = item && remoteLink(item.url, kind, item.number);
  const updatePage = (next: number) => {
    setNumber(undefined);
    savePage(String(next));
  };
  return (
    <section className="workspace-remote" aria-label={"GitHub " + title}>
      <div className="workspace-remote-controls">
        <label className="workspace-remote-login">
          <input
            type="checkbox"
            checked={login}
            onChange={(e) => {
              setLogin(e.target.checked);
              updatePage(1);
            }}
          />
          호스트의 GitHub CLI 로그인 사용
        </label>
        <label>
          상태
          <select
            aria-label="GitHub 상태 필터"
            value={state}
            onChange={(e) => {
              setState(e.target.value as typeof state);
              updatePage(1);
            }}
          >
            <option value="open">열림</option>
            <option value="closed">닫힘</option>
            <option value="all">모든 상태</option>
          </select>
        </label>
      </div>
      {number !== undefined && (
        <button
          className="workspace-more"
          type="button"
          onClick={() => setNumber(undefined)}
        >
          목록으로 돌아가기
        </button>
      )}
      {result?.error ? (
        <RequestError error={result.error} retry={retry} />
      ) : !remote ? (
        <p role="status" className="workspace-hint">
          GitHub {title}를 불러오는 중…
        </p>
      ) : (
        <>
          <p className="workspace-repository">{remote.repository}</p>
          {item ? (
            <article className="workspace-remote-detail">
              <h3>
                #{item.number} {item.title}
              </h3>
              <RemoteMetadata item={item} />
              {href && (
                <a href={href} target="_blank" rel="noopener noreferrer">
                  GitHub에서 열기
                </a>
              )}
              {item.body && (
                <p className="workspace-remote-body">{item.body}</p>
              )}
            </article>
          ) : (
            <>
              {!remote.items?.length && (
                <p className="workspace-hint">
                  해당 상태의 {title}가 없습니다.
                </p>
              )}
              <ul className="workspace-remote-list">
                {remote.items?.map((item) => (
                  <li key={item.number}>
                    <button
                      type="button"
                      onClick={() => setNumber(item.number)}
                    >
                      <strong>
                        #{item.number} {item.title}
                      </strong>
                      <RemoteMetadata item={item} />
                    </button>
                  </li>
                ))}
              </ul>
              {(page > 1 || remote.nextPage) && (
                <nav
                  aria-label={"GitHub " + title + " 페이지"}
                  className="workspace-pagination"
                >
                  <button
                    type="button"
                    disabled={page <= 1}
                    onClick={() => updatePage(page - 1)}
                  >
                    이전
                  </button>
                  <span>{page}쪽</span>
                  <button
                    type="button"
                    disabled={!remote.nextPage}
                    onClick={() => updatePage(remote.nextPage ?? page)}
                  >
                    다음
                  </button>
                </nav>
              )}
            </>
          )}
        </>
      )}
    </section>
  );
}

function RemoteMetadata({ item }: { item: RemoteItem }) {
  const date = new Date(item.updated);
  const states: Record<string, string> = {
    open: "열림",
    closed: "닫힘",
    merged: "병합됨",
  };
  return (
    <small className="workspace-remote-meta">
      <span>{states[item.state.toLowerCase()] ?? item.state}</span>
      {item.author && <span>{item.author}</span>}
      {Number.isFinite(date.getTime()) && (
        <time dateTime={date.toISOString()}>{dateFormat.format(date)}</time>
      )}
    </small>
  );
}

export function WorkspaceTools({ project, initial, session, sessionKey, mobile, close, home, returnFocus }: {
  project: Project; initial?: string; session?: string; sessionKey?: string;
  mobile: boolean; close: () => void; home: () => void; returnFocus: () => void;
}) {
  const scope = JSON.stringify([project.id, sessionKey ?? ""]);
  const [savedWorkspace, setWorkspace] = usePreference("ez.tools.workspace." + scope, initial);
  const workspace = project.workspaces.find((work) => work.id === savedWorkspace)
    ?? project.workspaces.find((work) => work.id === initial) ?? project.workspaces[0];
  const viewKey = "ez.tools." + JSON.stringify([project.id, sessionKey ?? "", workspace?.id]);
  const [savedTool, setTool] = usePreference(viewKey + ".tab", "files");
  const tool: Tool = tools.find((entry) => entry.id === savedTool)?.id ?? "files";
  const [file, setFile] = usePreference(viewKey + ".file");
  const [rawDiff, saveDiff] = usePreference(viewKey + ".diff");
  let diff: DiffSelection | undefined;
  try {
    const value = JSON.parse(rawDiff);
    if (typeof value?.path === "string" && ["staged", "unstaged"].includes(value.side)) diff = value;
  } catch { /* First visit or incompatible saved selection. */ }
  const setDiff = (selection?: DiffSelection) => saveDiff(JSON.stringify(selection ?? null));
  const content = <>
        <div className="workspace-context">
          <p>
            {project.name}
            {session ? " · " + session : ""}
          </p>
          <label>
            작업 경로
            <select
              aria-label="도구 작업 경로" title={workspace?.directory}
              value={workspace?.id ?? ""}
              onChange={(e) => setWorkspace(e.target.value)}
            >
              {project.workspaces.map((work) => (
                <option key={work.id} value={work.id}>
                  {work.directory.split("/").filter(Boolean).at(-1) ?? "/"}{project.workspaces.length > 1 ? " · " + work.directory : ""}
                </option>
              ))}
            </select>
          </label>
        </div>
        <nav className="workspace-tool-tabs" aria-label="작업 경로 보기">
          {tools.map(({ id, title, icon: Icon }) => (
            <button
              type="button"
              key={id}
              aria-pressed={tool === id}
              onClick={() => setTool(id)}
            >
              <Icon size={14} /> {title}
            </button>
          ))}
        </nav>
        <div className="workspace-content" key={workspace?.id}>
          {!workspace ? (
            <p className="workspace-hint">등록된 작업 경로가 없습니다.</p>
          ) : tool === "files" ? (
            <div className="workspace-local">
              <div className="workspace-file-browser"><WorkspaceFinder workspace={workspace.id} openFile={setFile}/><WorkspaceTree workspace={workspace.id} selected={file} openFile={setFile} /></div>
              <div className="workspace-view" aria-label="파일 보기">
                {file ? (
                  <FileView workspace={workspace.id} path={file} clear={() => setFile("")} />
                ) : (
                  <p className="workspace-hint">파일을 선택하세요.</p>
                )}
              </div>
            </div>
          ) : tool === "git" ? (
            <GitView
              workspace={workspace.id}
              selection={diff}
              select={setDiff}
            />
          ) : tool === "worktrees" ? (
            <Suspense fallback="불러오는 중"><ManagedWorktrees key={workspace.id} source={workspace.id} project={project.id} /></Suspense>
          ) : tool === "insights" ? (
            <Suspense fallback="불러오는 중"><WorkspaceInsights workspace={workspace.id} /></Suspense>
          ) : tool === "terminal" ? (
            <TerminalTools preference={viewKey+".terminal"}
              project={project.id}
              workspace={workspace.id}
              session={workspace.id === initial ? sessionKey : undefined}
            />
          ) : (
            <RemoteView key={tool} preference={viewKey+"."+tool} workspace={workspace.id} kind={tool} />
          )}
        </div>
  </>;
  if (mobile) return <Dialog open onOpenChange={(open) => { if (!open) close(); }}>
    <DialogContent title="작업 경로 도구" className="modal workspace-modal tools-sheet"
      titleAction={<button className="icon" aria-label="전체 프로젝트 개요" onClick={home}><Home size={16} /></button>}
      onCloseAutoFocus={(event) => { event.preventDefault(); returnFocus(); }}>{content}</DialogContent>
  </Dialog>;
  return <section className="workspace-dock" aria-label="작업 경로 도구" onKeyDown={(event) => {
    if (event.key === "Escape" && !event.defaultPrevented && !(event.target as HTMLElement).closest(".xterm")) {
      event.stopPropagation(); close(); returnFocus();
    }
  }}>
    <div className="dock-title"><h2>작업 경로 도구</h2>
      <button className="icon" aria-label="닫기" onClick={() => { close(); returnFocus(); }}><X size={16} /></button>
    </div>{content}
  </section>;
}
