package ade

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"sync"
	"time"

	"ez-code/internal/commands"
	"ez-code/internal/progress"
	"ez-code/internal/tasks"
)

// commandService runs the commands the user has registered for the Projects
// (internal/commands) in their Workspaces. It tells the browsers of every run,
// keeps the prompts of a new Worktree waiting until it is prepared, and puts
// how a check went into the tasks that are worked on there.
type commandService struct {
	s         *State
	db        *sql.DB
	admission *releaseAdmission
	runs      *commands.Runner
	path      shellPath
	loop      sync.WaitGroup
}

func newCommandService(s *State, db *sql.DB, admission *releaseAdmission) *commandService {
	c := &commandService{s: s, db: db, admission: admission}
	c.runs = commands.New(db, c)
	return c
}

// recover takes over what an earlier Daemon left, before anything is served.
func (c *commandService) recover(ctx context.Context) error {
	return errors.Join(c.runs.Prune(ctx), c.runs.Recover(ctx))
}

// run starts what waits, until ctx is done. The Daemon waits for loop when it
// ends, beside its Providers and not before them.
func (c *commandService) run(ctx context.Context) { c.loop.Go(func() { c.runs.Loop(ctx) }) }

// commandVersionLimit is for the version a check runs on: reading it hashes
// the files that are not committed.
const commandVersionLimit = 30 * time.Second

func (c *commandService) workspace(run commands.Run) (Workspace, error) {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	ws, ok := c.s.projects[run.Project].workspace(run.Workspace)
	if !ok {
		return ws, &commands.Refusal{Text: "작업 경로의 등록이 해제되어 실행하지 않았습니다."}
	}
	return ws, nil
}

// Begin says which commit and which files a run is about. Of a preparation
// nobody asks that. A version that cannot be read does not keep a check from
// running: it is not known then whether the files have changed since.
func (c *commandService) Begin(ctx context.Context, run commands.Run) (head, tree string, err error) {
	ws, err := c.workspace(run)
	if err != nil || run.Kind == commands.Prepare {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(ctx, commandVersionLimit)
	defer cancel()
	if head, tree, err = workspaceVersion(ctx, ws.Directory); err != nil && ctx.Err() == nil {
		log.Printf("could not read what the check %s runs on: %v", run.ID, err)
	}
	return head, tree, context.Cause(ctx)
}

func (c *commandService) Start(ctx context.Context, run commands.Run, script string) (commands.Process, error) {
	ws, err := c.workspace(run)
	if err != nil {
		return nil, err
	}
	root, err := openWorkspaceRoot(ws.Directory)
	if err != nil {
		return nil, &commands.Refusal{Text: "작업 경로를 열 수 없습니다. 폴더가 있는지 확인하세요."}
	}
	defer root.Close()
	// What a repository does not hold, a preparation can take from there: an
	// .env file.
	env := []string{"EZ_WORKSPACE_PATH=" + ws.Directory}
	if source, _, err := c.source(ctx, run.Workspace); err != nil {
		return nil, err
	} else if source != "" {
		env = append(env, "EZ_SOURCE_PATH="+source)
	}
	p, err := startCommand(root, run.Name, script, commandEnv(c.path.get(ctx), env...))
	if err != nil {
		return nil, err
	}
	return p, nil
}

// source is the folder of the Workspace a managed Worktree was made from.
// managed is false for any other Workspace.
func (c *commandService) source(ctx context.Context, workspace string) (directory string, managed bool, err error) {
	var project, source string
	err = c.db.QueryRowContext(ctx, "SELECT project,source FROM managed_worktrees WHERE child=? AND status NOT IN ('archived','removed')", workspace).Scan(&project, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	ws, _ := c.s.projects[project].workspace(source)
	return ws.Directory, true, nil
}

// Enter admits the writes of the runner, which no request asks for.
func (c *commandService) Enter(ctx context.Context) (func(), error) { return c.admission.enter(ctx) }

// Changed passes a change of a run on. A request can be behind it, and then
// it is admitted already; only the end of a run that has run its course comes
// from the runner itself.
func (c *commandService) Changed(run commands.Run) {
	c.s.mu.Lock()
	c.s.emit("", "command", run)
	c.s.mu.Unlock()
	switch {
	case run.Kind == commands.Prepare:
		c.showHolds(run.Project)
	case run.State == commands.Passed || run.Failure():
		c.tellTasks(run)
	}
	if !run.Active() {
		c.s.tasks.look() // a round of checks may be over
	}
}

// tellTasks puts how a check went into the tasks that are worked on in its
// Workspace. One that could not be started says nothing about them.
func (c *commandService) tellTasks(run commands.Run) {
	ws, err := c.workspace(run)
	if err != nil || c.s.tasks == nil {
		return
	}
	ctx, cancel := context.WithTimeout(c.s.lifetime, 10*time.Second)
	defer cancel()
	place, err := c.s.tasks.place(ctx, run.Project)
	if err == nil {
		err = c.s.tasks.store.Check(ctx, place, c.s.workIn(ws), tasks.Checked{Run: run.ID, Name: run.Name, Outcome: run.State},
			func() (func(), error) { return c.admission.enter(ctx) })
	}
	if err != nil {
		log.Printf("could not tell the tasks of the check %s: %v", run.ID, err)
	}
}

// workIn is the work that goes on in a Workspace, as the tasks know it.
func (s *State) workIn(ws Workspace) tasks.Work {
	work := tasks.Work{Directory: ws.Directory}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, row := range s.sessions {
		if row.Workspace == ws.ID {
			work.Sessions = append(work.Sessions, row.storedKey())
		}
	}
	return work
}

// showHolds shows what the sessions of a Project with queued prompts wait for
// now, and has the queue look at them.
func (c *commandService) showHolds(project string) {
	s := c.s
	s.mu.Lock()
	for key, row := range s.sessions {
		if row.Project == project && s.queued[row.storedKey()] > 0 {
			s.showProgress(key)
		}
	}
	s.mu.Unlock()
	s.notifyQueue()
}

// hold is why the prompts for a Workspace wait, nil when they do not. It takes
// no lock.
func (c *commandService) hold(workspace string) *progress.Hold {
	if c == nil {
		return nil
	}
	gate, closed := c.runs.Gate(workspace)
	if !closed {
		return nil
	}
	return &progress.Hold{Text: gate.Run.Name, Since: gate.Since, Failed: gate.Failed}
}

// prepareTx adds the run that prepares a new Worktree to the transaction that
// makes the Worktree ready. added is called when that is through.
func (c *commandService) prepareTx(ctx context.Context, tx *sql.Tx, project, workspace string) (added func(), err error) {
	if c == nil {
		return func() {}, nil
	}
	run, ok, err := c.runs.PrepareTx(ctx, tx, project, workspace)
	if err != nil || !ok {
		return func() {}, err
	}
	return func() { c.runs.Added(ctx, run) }, nil
}

// active lists what waits or runs: of a Project, of a Workspace, or of all.
func (c *commandService) active(ctx context.Context, project, workspace string) ([]commands.Run, error) {
	if c == nil {
		return nil, nil
	}
	return c.runs.Active(ctx, project, workspace)
}

// quit ends what waits or runs in a Workspace that is about to go.
func (c *commandService) quit(ctx context.Context, workspace string) error {
	if c == nil {
		return nil
	}
	return c.runs.Quit(ctx, workspace)
}

// forget drops what belongs to Projects that are no longer registered.
func (c *commandService) forget(ctx context.Context) {
	if c == nil {
		return
	}
	if err := c.runs.Prune(ctx); err != nil {
		log.Printf("could not remove the commands of an unregistered Project: %v", err)
	}
}

func (c *commandService) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/projects/{project}/commands", c.registered)
	mux.HandleFunc("PUT /api/projects/{project}/commands", c.register)
	mux.HandleFunc("POST /api/workspaces/{workspace}/commands/{command}/run", c.start)
	mux.HandleFunc("GET /api/workspaces/{workspace}/runs", c.list)
	mux.HandleFunc("POST /api/workspaces/{workspace}/prepare", c.prepare)
	mux.HandleFunc("GET /api/command-runs/{run}", c.output)
	mux.HandleFunc("GET /api/command-runs/{run}/failure", c.failure)
	mux.HandleFunc("POST /api/command-runs/{run}/stop", c.stop)
}

// projectCommands are the commands of a Project. Version names them for the
// change that is made from them.
type projectCommands struct {
	Version  string             `json:"version"`
	Commands []commands.Command `json:"commands"`
}

// commandOutput is a run with the end of what it printed.
type commandOutput struct {
	Run    commands.Run `json:"run"`
	Output string       `json:"output"`
	Cut    bool         `json:"cut,omitempty"` // there was more before that
}

// commandRunsShown is how far back the list of a Workspace goes.
const commandRunsShown = 30

func commandError(w http.ResponseWriter, err error) {
	var refusal *commands.Refusal
	switch {
	case errors.As(err, &refusal):
		http.Error(w, refusal.Text, http.StatusBadRequest)
	case errors.Is(err, commands.ErrConflict):
		refuseWithCode(w, codeCommandsChanged, "그사이 다른 곳에서 명령이 바뀌었습니다. 바뀐 내용을 확인한 뒤 다시 저장하세요.", http.StatusConflict)
	case errors.Is(err, commands.ErrNotFound):
		http.Error(w, "명령이나 실행 기록을 찾을 수 없습니다. 다른 곳에서 삭제했을 수 있습니다.", http.StatusNotFound)
	default:
		refuseWithCode(w, codeStoreUnavailable, "명령을 읽거나 저장하지 못했습니다. 잠시 뒤 다시 시도하세요.", http.StatusServiceUnavailable)
	}
}

func answerCommand(w http.ResponseWriter, value any, err error) {
	if err != nil {
		commandError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, value)
}

// project keeps the Project of a request registered until release is called.
func (c *commandService) project(w http.ResponseWriter, r *http.Request) (id string, release func(), ok bool) {
	id = r.PathValue("project")
	lock := c.s.projectLock(id)
	if lock == nil {
		http.NotFound(w, r)
		return "", nil, false
	}
	lock.RLock()
	c.s.mu.Lock()
	_, ok = c.s.projects[id]
	c.s.mu.Unlock()
	if !ok {
		lock.RUnlock()
		http.NotFound(w, r)
		return "", nil, false
	}
	return id, lock.RUnlocker(), true
}

func (c *commandService) registered(w http.ResponseWriter, r *http.Request) {
	project, release, ok := c.project(w, r)
	if !ok {
		return
	}
	defer release()
	list, err := c.runs.Commands(r.Context(), project)
	answerCommand(w, projectCommands{commands.Version(list), list}, err)
}

// commandsRequestLimit holds the longest scripts there may be, with the
// escapes of their quotes and lines.
const commandsRequestLimit = 128 << 10

func (c *commandService) register(w http.ResponseWriter, r *http.Request) {
	var in projectCommands
	if !inputLimit(w, r, &in, commandsRequestLimit) {
		return
	}
	project, release, ok := c.project(w, r)
	if !ok {
		return
	}
	defer release()
	list, err := c.runs.Save(r.Context(), project, in.Version, in.Commands)
	if err == nil {
		// Without a preparation there is none to wait for.
		c.showHolds(project)
		c.s.mu.Lock()
		c.s.emit("", "commands", obj{"project": project})
		c.s.mu.Unlock()
	}
	answerCommand(w, projectCommands{commands.Version(list), list}, err)
}

func (c *commandService) start(w http.ResponseWriter, r *http.Request) {
	project, ws, release, ok := c.s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	run, err := c.runs.Start(r.Context(), project.ID, ws.ID, r.PathValue("command"))
	answerCommand(w, run, err)
}

func (c *commandService) list(w http.ResponseWriter, r *http.Request) {
	_, ws, release, ok := c.s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	list, err := c.runs.Recent(r.Context(), ws.ID, commandRunsShown)
	answerCommand(w, list, err)
}

// prepare prepares a Worktree once more, or has its sessions begin without
// that.
func (c *commandService) prepare(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Action string `json:"action"`
	}
	if !input(w, r, &in) {
		return
	}
	project, ws, release, ok := c.s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	var run commands.Run
	var err error
	switch in.Action {
	case "again":
		var managed bool
		if _, managed, err = c.source(r.Context(), ws.ID); err == nil && !managed {
			err = &commands.Refusal{Text: "준비 명령은 ez-code가 만든 Worktree에서만 실행합니다."}
		}
		if err == nil {
			run, err = c.runs.Again(r.Context(), project.ID, ws.ID)
		}
	case "skip":
		run, err = c.runs.Skip(r.Context(), ws.ID)
	default:
		http.Error(w, "요청 형식을 확인하세요.", http.StatusBadRequest)
		return
	}
	answerCommand(w, run, err)
}

// known reads a run of a registered Project.
func (c *commandService) known(ctx context.Context, id string) (commandOutput, error) {
	run, output, cut, err := c.runs.Output(ctx, id)
	if err != nil {
		return commandOutput{}, err
	}
	c.s.mu.Lock()
	_, ok := c.s.projects[run.Project]
	c.s.mu.Unlock()
	if !ok {
		return commandOutput{}, commands.ErrNotFound
	}
	return commandOutput{run, output, cut}, nil
}

func (c *commandService) output(w http.ResponseWriter, r *http.Request) {
	out, err := c.known(r.Context(), r.PathValue("run"))
	answerCommand(w, out, err)
}

// failure writes a prompt about a check that failed.
func (c *commandService) failure(w http.ResponseWriter, r *http.Request) {
	out, err := c.known(r.Context(), r.PathValue("run"))
	if err != nil {
		commandError(w, err)
		return
	}
	if out.Run.Kind != commands.Check || !out.Run.Failure() {
		http.Error(w, "실패한 검사가 아니어서 보낼 내용이 없습니다.", http.StatusConflict)
		return
	}
	text, cut := checksPrompt("작업 경로에서 돌린 검사가 실패했습니다.", "", []failedCheck{{out.Run, out.Output}}, rand.Text()[:12])
	answerCommand(w, checkFailure{text, out.Cut || cut, out.Output != ""}, nil)
}

// stop ends a run. It answers before that is done: the end is told like any
// other change.
func (c *commandService) stop(w http.ResponseWriter, r *http.Request) {
	_, err := c.known(r.Context(), r.PathValue("run"))
	if err == nil {
		err = c.runs.Stop(r.Context(), r.PathValue("run"))
	}
	if err != nil {
		commandError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
