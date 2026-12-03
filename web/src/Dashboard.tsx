import { lazy, Suspense } from "react";
import { Activity, ChevronRight, FolderGit2, Star } from "lucide-react";
import {
  providerOnline,
  running,
  type Project,
  type Provider,
  type Session,
} from "./state";
const Surface = lazy(() =>
  import("./Surface").then((m) => ({ default: m.Surface })),
);
export function Dashboard({
  projects,
  displayedProjects,
  project,
  sessions,
  providers,
  connection,
  openProject,
  openSession,
}: {
  projects: Project[];
  displayedProjects: Project[];
  project?: Project;
  sessions: Session[];
  providers: Provider[];
  connection: string;
  openProject: (id: string) => void;
  openSession: (id: string) => void;
}) {
  const visible = project ? [project] : displayedProjects;
  const items = project
    ? sessions.filter((s) => s.project === project.id)
    : sessions;
  function revision(rows: Session[]) {
    return [
      connection,
      ...providers.map((p) => p.id + p.epoch + providerOnline(p)),
      ...rows.map((s) =>
        [
          s.key,
          s.status,
          s.attention?.permissions,
          s.attention?.questions,
          s.attention?.known,
        ].join(":"),
      ),
    ].join("|");
  }
  const online = items.filter((s) =>
    providers.some((p) => p.id === s.provider && providerOnline(p)),
  );
  const active = online.filter((s) => running(s.status)),
    waiting = online.filter(
      (s) => s.attention?.permissions || s.attention?.questions,
    ),
    failed = online.filter((s) => s.status === "failed");
  return (
    <section className="dashboard">
      {!project && (
        <div className="summary-line">
          <Activity size={16} />
          <Suspense fallback="상태 확인 중">
            <Surface kind="overview" id="overview" revision={revision(items)} />
          </Suspense>
        </div>
      )}
      {(
        [
          ["실행 중인 작업", active],
          ["응답 필요", waiting],
          ["실패한 작업", failed],
        ] as const
      ).map(
        ([label, rows]) =>
          rows.length > 0 && (
            <div className="task-list" key={label}>
              <h3>
                {label} · {rows.length}
              </h3>
              {rows.map((s) => (
                <button key={s.key} onClick={() => openSession(s.key)}>
                  {s.title}
                  <small>
                    {projects.find((p) => p.id === s.project)?.name} ·{" "}
                    {providers.find((p) => p.id === s.provider)?.name ?? s.provider}
                    {s.attention?.permissions
                      ? " · 승인 " + s.attention.permissions
                      : ""}
                    {s.attention?.questions
                      ? " · 질문 " + s.attention.questions
                      : ""}
                  </small>
                </button>
              ))}
            </div>
          ),
      )}
      {visible.length === 0 && projects.length > 0 && (
        <p className="hint">검색 조건에 맞는 프로젝트가 없습니다.</p>
      )}
      {!project && <h2 className="directory-title">프로젝트</h2>}
      <div className="project-cards">
        {visible.map((p) => (
          <section className="dashboard-project" key={p.id} data-project={p.id}>
            <button
              aria-label={p.name + " 프로젝트 열기"}
              onClick={() => openProject(p.id)}
            >
              <FolderGit2 size={16} />
              <strong>{p.name}</strong>
              {p.favorite && (
                <Star
                  size={13}
                  className="project-star"
                  aria-label="즐겨찾기"
                />
              )}
              <small>작업 경로 {p.workspaces.length}</small>
              <ChevronRight size={14} />
            </button>
            <Suspense fallback="상태 확인 중">
              <Surface
                kind="project"
                id={p.id}
                revision={revision(items.filter((s) => s.project === p.id))}
              />
            </Suspense>
          </section>
        ))}
      </div>
    </section>
  );
}
