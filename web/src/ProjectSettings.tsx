import { useRef, useState } from "react";
import { FolderPlus, Star } from "lucide-react";
import { api, type Project, type Provider } from "./state";
import { Dialog, DialogContent } from "./ui/dialog";

export type ProjectSort = "saved" | "name" | "path";

export function visibleProjects(
  projects: Project[],
  query: string,
  sort: ProjectSort,
) {
  const needle = query.trim().toLocaleLowerCase();
  return projects
    .filter((project) =>
      [
        project.name,
        project.directory,
        project.repository,
        ...project.workspaces.map((work) => work.directory),
      ].some((text) => text?.toLocaleLowerCase().includes(needle)),
    )
    .sort(
      (a, b) =>
        (sort === "saved"
          ? Number(!!b.favorite) - Number(!!a.favorite) ||
            (a.order ?? 0) - (b.order ?? 0)
          : 0) ||
        (sort === "path" ? a.directory.localeCompare(b.directory) : 0) ||
        a.name.localeCompare(b.name) ||
        a.directory.localeCompare(b.directory) ||
        a.id.localeCompare(b.id),
    );
}

export function ProjectListControls({
  query,
  setQuery,
  sort,
  setSort,
  inSidebar = false,
}: {
  query: string;
  setQuery: (query: string) => void;
  sort: ProjectSort;
  setSort: (sort: ProjectSort) => void;
  inSidebar?: boolean;
}) {
  return (
    <div className="project-list-controls">
      <input
        type="search"
        aria-label={inSidebar ? "사이드바 프로젝트 검색" : "프로젝트 검색"}
        placeholder="프로젝트 검색"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
      />
      <select
        aria-label={inSidebar ? "사이드바 프로젝트 정렬" : "프로젝트 정렬"}
        value={sort}
        onChange={(e) => setSort(e.target.value as ProjectSort)}
      >
        <option value="saved">즐겨찾기 · 지정 순서</option>
        <option value="name">이름순</option>
        <option value="path">경로순</option>
      </select>
    </div>
  );
}

function settings(project: Project) {
  return {
    name: project.name,
    favorite: !!project.favorite,
    order: project.order ?? 0,
    defaultProvider: project.defaultProvider ?? "",
    defaultModel: project.defaultModel ?? "",
    defaultAgent: project.defaultAgent ?? "",
  };
}

type Preferences = ReturnType<typeof settings>;

function Choice({
  label,
  selected,
  options,
  disabled,
  onChange,
}: {
  label: string;
  selected: string;
  options: string[] | null | undefined;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  return (
    <label>
      {label}
      <select
        aria-label={label}
        value={selected}
        disabled={disabled}
        onChange={(e) => onChange(e.target.value)}
      >
        <option value="">자동 선택</option>
        {options?.map((option) => (
          <option key={option}>{option}</option>
        ))}
        {selected && !options?.includes(selected) && (
          <option disabled value={selected}>
            {selected} (현재 사용할 수 없음)
          </option>
        )}
      </select>
    </label>
  );
}

export type ProjectSettingField = "name" | "order" | "workspace";

export function ProjectSettings({
  project,
  providers,
  close,
  update,
  initialField,
}: {
  project: Project;
  providers: Provider[];
  close: () => void;
  initialField?: ProjectSettingField;
  update: (project: Project) => void;
}) {
  const [original, setOriginal] = useState(() => settings(project));
  const [draft, setDraft] = useState(original);
  const [directory, setDirectory] = useState("");
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const operation = useRef(false);
  const initialInput = useRef<HTMLInputElement>(null);
  const defaults = providers.find(
    (provider) => provider.id === draft.defaultProvider,
  );
  const path = "/api/projects/" + encodeURIComponent(project.id);
  const patch = Object.fromEntries(
    Object.entries(draft).filter(
      ([key, value]) => original[key as keyof Preferences] !== value,
    ),
  );
  const edit = <K extends keyof Preferences>(key: K, value: Preferences[K]) =>
    setDraft((before) => ({ ...before, [key]: value }));
  async function run(action: string, request: () => Promise<void>) {
    if (operation.current) return;
    operation.current = true;
    setBusy(action);
    setError("");
    setNotice("");
    try {
      await request();
    } catch (error) {
      setError(error instanceof Error ? error.message : "요청에 실패했습니다.");
    } finally {
      operation.current = false;
      setBusy("");
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !operation.current) close();
      }}
    >
      <DialogContent
        title="프로젝트 설정"
        className="modal project-settings-modal"
        onOpenAutoFocus={(event) => {
          if (initialInput.current) {
            event.preventDefault();
            initialInput.current.focus();
            if (initialField === "name") initialInput.current.select();
          }
        }}
      >
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!Object.keys(patch).length) return;
            void run("settings", async () => {
              const result = await api<Project>(
                path,
                patch,
                undefined,
                "PATCH",
              );
              update(result);
              const saved = settings(result);
              setOriginal(saved);
              setDraft(saved);
              setNotice("설정을 저장했습니다.");
            });
          }}
        >
          <label>
            프로젝트 이름
            <input
              required
              ref={initialField === "name" ? initialInput : undefined}
              value={draft.name}
              onChange={(e) => edit("name", e.target.value)}
              disabled={!!busy}
            />
          </label>
          <div className="fields">
            <label className="project-favorite">
              <input
                type="checkbox"
                checked={draft.favorite}
                disabled={!!busy}
                onChange={(e) => edit("favorite", e.target.checked)}
              />
              <Star size={14} /> 즐겨찾기
            </label>
            <label>
              프로젝트 순서
              <input
                ref={initialField === "order" ? initialInput : undefined}
                type="number"
                min={0}
                max={2_147_483_647}
                step={1}
                required
                value={Number.isFinite(draft.order) ? draft.order : ""}
                disabled={!!busy}
                onChange={(e) => edit("order", e.target.valueAsNumber)}
              />
            </label>
          </div>
          <label>
            기본 Provider
            <select
              aria-label="기본 Provider"
              value={draft.defaultProvider}
              disabled={!!busy}
              onChange={(e) =>
                setDraft((before) => ({
                  ...before,
                  defaultProvider: e.target.value,
                  defaultModel: "",
                  defaultAgent: "",
                }))
              }
            >
              <option value="">자동 선택</option>
              {providers.map((provider) => (
                <option key={provider.id} value={provider.id}>
                  {provider.name}
                </option>
              ))}
              {draft.defaultProvider && !defaults && (
                <option disabled value={draft.defaultProvider}>
                  {draft.defaultProvider} (현재 사용할 수 없음)
                </option>
              )}
            </select>
          </label>
          <div className="fields">
            <Choice
              label="기본 모델"
              selected={draft.defaultModel}
              options={defaults?.models}
              disabled={!!busy || !draft.defaultProvider}
              onChange={(value) => edit("defaultModel", value)}
            />
            <Choice
              label="기본 Agent 모드"
              selected={draft.defaultAgent}
              options={defaults?.agents}
              disabled={!!busy || !draft.defaultProvider}
              onChange={(value) => edit("defaultAgent", value)}
            />
          </div>
          <button
            className="primary"
            disabled={!!busy || !Object.keys(patch).length}
          >
            {busy === "settings" ? "저장 중…" : "설정 저장"}
          </button>
        </form>
        <section
          className="workspace-settings"
          aria-labelledby="workspace-settings-title"
        >
          <h3 id="workspace-settings-title">작업 경로 관리</h3>
          <ul>
            {project.workspaces.map((work) => (
              <li key={work.id}>
                <code>{work.directory}</code>
                {confirm === work.id ? (
                  <div className="dialog-actions">
                    <button
                      type="button"
                      disabled={!!busy}
                      onClick={() => setConfirm("")}
                    >
                      취소
                    </button>
                    <button
                      type="button"
                      disabled={!!busy}
                      onClick={() =>
                        void run("detach", async () => {
                          await api(
                            path + "/workspaces/" + encodeURIComponent(work.id),
                            undefined,
                            undefined,
                            "DELETE",
                          );
                          setConfirm("");
                          setNotice("작업 경로 연결을 해제했습니다.");
                        })
                      }
                    >
                      연결 해제 확인
                    </button>
                  </div>
                ) : (
                  <button
                    className="unlink"
                    type="button"
                    disabled={!!busy || project.workspaces.length === 1}
                    aria-label={work.directory + " 연결 해제"}
                    onClick={() => {
                      setConfirm(work.id);
                      setNotice("");
                    }}
                  >
                    연결 해제
                  </button>
                )}
              </li>
            ))}
          </ul>
          {confirm && <p>로컬 파일과 OpenCode 대화는 보존됩니다.</p>}
          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (!directory.trim()) return;
              void run("workspace", async () => {
                update(
                  await api<Project>(path + "/workspaces", {
                    directory: directory.trim(),
                  }),
                );
                setDirectory("");
                setNotice("작업 경로를 추가했습니다.");
              });
            }}
          >
            <label>
              추가할 작업 경로
              <input
                required
                ref={initialField === "workspace" ? initialInput : undefined}
                value={directory}
                disabled={!!busy}
                onChange={(e) => setDirectory(e.target.value)}
                placeholder="/home/me/project-worktree"
              />
            </label>
            <button type="submit" disabled={!!busy || !directory.trim()}>
              <FolderPlus size={15} />{" "}
              {busy === "workspace" ? "추가 중…" : "작업 경로 추가"}
            </button>
          </form>
        </section>
        {notice && <p role="status">{notice}</p>}
        {error && <p role="alert">{error}</p>}
      </DialogContent>
    </Dialog>
  );
}
