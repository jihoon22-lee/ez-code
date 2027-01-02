package ade

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"ez-code/internal/tasks"
)

type worktreeService struct {
	state *State
	mu    sync.Mutex
}

func managedDir(id string, archived bool) string {
	sub := "managed-worktrees"
	if archived {
		sub = "archived-worktrees"
	}
	return filepath.Join(Root(), sub, id)
}
func (t *worktreeService) routes(mux *http.ServeMux) {
	const path = "/api/workspaces/{workspace}/managed-worktrees"
	mux.HandleFunc("GET "+path, t.list)
	mux.HandleFunc("POST "+path, t.create)
	mux.HandleFunc("GET "+path+"/{id}/review", t.review)
	mux.HandleFunc("POST "+path+"/{id}/{action}", t.change)
	mux.HandleFunc("GET /api/projects/{project}/worktrees", t.ofProject)
}

// projectWorktree is a Worktree ez-code made for a Project. What becomes of it
// is asked for at its source.
type projectWorktree struct {
	ID        string `json:"id"`
	Source    string `json:"source"`
	Workspace string `json:"workspace,omitempty"` // while it is registered
	Directory string `json:"directory"`
	Status    string `json:"status" ts:"'creating' | 'ready' | 'applying' | 'applied' | 'reclaiming' | 'archived'"`
	Branch    string `json:"branch,omitempty"` // "" when none is checked out
	From      string `json:"from,omitempty"`   // the branch it was made from
	// Task is the one it was made for, or that was last tied to it.
	Task *tasks.Named `json:"task,omitempty"`
}

// ofProject lists the Worktrees of a Project, the latest first, those that were
// put away among them.
func (t *worktreeService) ofProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("project")
	if t.state.projectLock(id) == nil {
		http.NotFound(w, r)
		return
	}
	list, err := t.worktreesOf(r.Context(), id)
	if err != nil {
		http.Error(w, "Worktree 목록을 읽을 수 없습니다.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, list)
}

func (t *worktreeService) worktreesOf(ctx context.Context, project string) ([]projectWorktree, error) {
	rows, err := t.state.registry.db.QueryContext(ctx, "SELECT "+managedColumns+" FROM managed_worktrees WHERE project=? AND status<>'removed' ORDER BY rowid DESC", project)
	if err != nil {
		return nil, err
	}
	items, err := scanManaged(rows)
	if err != nil {
		return nil, err
	}
	list, places := []projectWorktree{}, []string{}
	for _, item := range items {
		if abandonedReservation(item) {
			continue
		}
		one := projectWorktree{ID: item.ID, Source: item.Source, Workspace: item.Workspace, Directory: item.Directory, Status: item.Status, From: strings.TrimPrefix(item.Branch, localBranch)}
		if item.Status == "archived" {
			one.Workspace = "" // the record keeps it, the Project no longer has it
		}
		one.Branch = checkedOutBranch(ctx, Workspace{Directory: item.Directory})
		list = append(list, one)
		places = append(places, managedDir(item.ID, false)) // as a task knows it, wherever it is now
	}
	if t.state.tasks == nil || len(list) == 0 {
		return list, nil
	}
	place, err := t.state.tasks.place(ctx, project)
	if err != nil {
		return nil, err
	}
	about, err := t.state.tasks.store.Linked(ctx, place, tasks.LinkWorkspace, places)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if task, ok := about[places[i]]; ok {
			list[i].Task = &task
		}
	}
	return list, nil
}

// managedColumns are the columns of a managed_worktrees row scanManaged reads.
const managedColumns = "id,project,source,child,base,ref,common,status,commit_oid,verified_source,created_branch"

func scanManaged(rows *sql.Rows) ([]managedWorkspace, error) {
	defer rows.Close()
	items := []managedWorkspace{}
	for rows.Next() {
		var w managedWorkspace
		if err := rows.Scan(&w.ID, &w.Project, &w.Source, &w.Workspace, &w.Base, &w.Branch, &w.Common, &w.Status, &w.Commit, &w.VerifiedSource, &w.CreatedBranch); err != nil {
			return nil, err
		}
		w.Directory = managedDir(w.ID, w.Status == "archived")
		items = append(items, w)
	}
	return items, rows.Err()
}

func (t *worktreeService) records(ctx context.Context, source string) ([]managedWorkspace, error) {
	rows, err := t.state.registry.db.QueryContext(ctx, "SELECT "+managedColumns+" FROM managed_worktrees WHERE source=? ORDER BY rowid DESC", source)
	if err != nil {
		return nil, err
	}
	return scanManaged(rows)
}

// madeAs is the open Worktree that a Workspace was made as, empty for one that
// ez-code did not make.
func (t *worktreeService) madeAs(ctx context.Context, workspace string) (managedWorkspace, error) {
	rows, err := t.state.registry.db.QueryContext(ctx, "SELECT "+managedColumns+" FROM managed_worktrees WHERE child=? AND status NOT IN ('archived','removed')", workspace)
	if err != nil {
		return managedWorkspace{}, err
	}
	items, err := scanManaged(rows)
	if err != nil || len(items) == 0 {
		return managedWorkspace{}, err
	}
	return items[0], nil
}

// A reservation is abandoned when its create never produced a directory:
// the row is all there is, with no checkout and no registered workspace. A
// create that is still running holds the project lock and t.mu, so a caller
// holding either never sees its reservation in this state.
func abandonedReservation(item managedWorkspace) bool {
	if item.Status != "creating" || item.Workspace != "" {
		return false
	}
	_, err := os.Lstat(managedDir(item.ID, false))
	return errors.Is(err, os.ErrNotExist)
}

// dropReservation removes a row that reserved a create and nothing else.
// The same request ID can reserve again afterwards.
func (t *worktreeService) dropReservation(id string) error {
	_, err := t.state.registry.db.Exec("DELETE FROM managed_worktrees WHERE id=? AND status='creating' AND child=''", id)
	return err
}

// releaseReservation drops an abandoned reservation together with what its
// create made in the repository that is provably its own (clearUnfinishedAdd).
// The row is read again here, since a caller may know only its ID. It goes
// last: it is the only record of the branch the create made, and a cleanup
// that fails keeps it for another try. When the source workspace no longer
// leads to the reservation's repository nothing there can be proven, and
// only the row goes.
func (t *worktreeService) releaseReservation(ctx context.Context, id string) error {
	rows, err := t.state.registry.db.QueryContext(ctx, "SELECT "+managedColumns+" FROM managed_worktrees WHERE id=? AND status='creating' AND child=''", id)
	if err != nil {
		return err
	}
	items, err := scanManaged(rows)
	if err != nil || len(items) == 0 {
		return err
	}
	item := items[0]
	if !abandonedReservation(item) {
		return errors.New("the reserved directory exists")
	}
	if parent := t.sourceDir(item); parent != "" && sameGitCommon(commonGitDirectory(parent), item.Common) {
		if err := clearUnfinishedAdd(ctx, parent, item); err != nil {
			return err
		}
	}
	return t.dropReservation(item.ID)
}

// clearUnfinishedAdd takes back what an unfinished create of the reservation
// made in the repository while its directory does not exist: the admin entry
// Git makes before the directory, then the branch, which that entry's HEAD
// can name. parent is a checkout of that repository.
func clearUnfinishedAdd(ctx context.Context, parent string, item managedWorkspace) error {
	common, _, _, ok := splitGitCommon(item.Common)
	if !ok {
		return errors.New("the reservation names no repository")
	}
	// Git names the entry after the directory. When that name is taken it
	// adds a number, which only a retry over an entry left here would cause.
	if err := removeUnfinishedEntry(ctx, parent, filepath.Join(common, "worktrees", item.ID), item.Directory); err != nil {
		return err
	}
	return dropCreatedBranch(ctx, parent, item)
}

// removeUnfinishedEntry removes the admin entry an unfinished
// `git worktree add` of dir left, once dir is gone, and leaves any other
// entry. Git does not remove it by itself: `git worktree prune` skips an
// entry locked "initializing", and Git does not list one without gitdir.
// Git removes an entry that names dir (validation lets the directory be
// missing); otherwise, or when Git fails, it goes here once the proof holds
// again.
func removeUnfinishedEntry(ctx context.Context, parent, entry, dir string) error {
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		return errors.New("the reserved directory exists")
	}
	proven, named, err := unfinishedEntry(entry, dir)
	if err != nil || !proven {
		if err == nil {
			if _, statErr := os.Lstat(entry); statErr == nil {
				log.Printf("kept worktree admin entry %s: it is not what an unfinished add of %s leaves", entry, dir)
			}
		}
		return err
	}
	if named {
		if _, err := managedGit(ctx, parent, "", 32<<10, "worktree", "remove", "--force", "--force", dir); err != nil {
			log.Printf("git worktree remove %s: %v", dir, err)
		}
	}
	if _, err := os.Lstat(entry); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if proven, _, err = unfinishedEntry(entry, dir); err != nil || !proven {
		return errors.Join(err, errors.New("the admin entry changed"))
	}
	return os.RemoveAll(entry)
}

// unfinishedEntry reports whether entry is what `git worktree add` of dir
// left before it wrote HEAD: locked "initializing", without HEAD, and
// naming dir/.git in gitdir if it has one (named); or empty, as it is
// before Git writes the lock. An entry that does not exist is not one.
func unfinishedEntry(entry, dir string) (proven, named bool, err error) {
	info, err := os.Lstat(entry)
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.IsDir() {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	files, err := os.ReadDir(entry)
	if err != nil || len(files) == 0 {
		return err == nil, false, err
	}
	if lock, err := readAdminFile(filepath.Join(entry, "locked")); err != nil || lock != "initializing" {
		return false, false, ignoreMissing(err)
	}
	if _, err := os.Lstat(filepath.Join(entry, "HEAD")); !errors.Is(err, os.ErrNotExist) {
		return false, false, err
	}
	gitdir, err := readAdminFile(filepath.Join(entry, "gitdir"))
	if errors.Is(err, os.ErrNotExist) {
		return true, false, nil
	}
	if err != nil {
		return false, false, ignoreMissing(err)
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(entry, gitdir)
	}
	return filepath.Clean(gitdir) == filepath.Join(dir, ".git"), true, nil
}

// readAdminFile reads one line Git wrote into a worktree's admin files. A
// file that is not a regular file, or longer than a path, is not Git's.
func readAdminFile(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 8192 {
		return "", errAdminFile
	}
	data, err := os.ReadFile(path)
	return strings.TrimSuffix(string(data), "\n"), err
}

var errAdminFile = errors.New("not a file Git writes")

// ignoreMissing treats a file that is missing or not Git's as a failed
// proof rather than an error.
func ignoreMissing(err error) error {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errAdminFile) {
		return nil
	}
	return err
}

// dropCreatedBranch deletes the branch the reservation recorded before its
// create ran (`git worktree add -b` makes it first), while it is still what
// that create made of it: at the reserved commit and checked out in no
// worktree. A branch that moved or is checked out holds someone's work and
// stays. The reservation recorded the branch only after finding that it did
// not exist, so a branch that existed before is never this one.
func dropCreatedBranch(ctx context.Context, parent string, item managedWorkspace) error {
	if item.CreatedBranch == "" {
		return nil
	}
	branch, err := readManagedBranch(ctx, parent, item.CreatedBranch)
	if err != nil || !branch.exists {
		return err
	}
	if branch.oid != item.Base || branch.symref != "" || branch.worktree != "" {
		log.Printf("kept branch %s of managed worktree reservation %s: it moved or is checked out", item.CreatedBranch, item.ID)
		return nil
	}
	// With the old value Git deletes the branch only while it is still there.
	_, err = managedGit(ctx, parent, "", 1024, "update-ref", "--no-deref", "-d", item.CreatedBranch, item.Base)
	return err
}

type managedBranch struct {
	exists                bool
	oid, symref, worktree string
}

// readManagedBranch reads one branch of the repository at dir. worktree is
// the checkout whose HEAD names it, if any. for-each-ref also matches a
// pattern as a prefix (refs/heads/a lists refs/heads/a/b), so only the line
// that names ref itself counts.
func readManagedBranch(ctx context.Context, dir, ref string) (managedBranch, error) {
	out, err := managedGit(ctx, dir, "", 64<<10, "for-each-ref", "--format=%(refname)%00%(objectname)%00%(symref)%00%(worktreepath)", ref)
	if err != nil {
		return managedBranch{}, err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if fields := strings.Split(line, "\x00"); len(fields) == 4 && fields[0] == ref {
			return managedBranch{exists: true, oid: fields[1], symref: fields[2], worktree: fields[3]}, nil
		}
	}
	return managedBranch{}, nil
}

// managedBranchName returns the branch `git worktree add -b name` makes:
// check-ref-format --branch refuses a name Git would refuse and expands
// @{-N} to the branch it stands for.
func managedBranchName(ctx context.Context, dir, name string) (string, error) {
	out, err := managedGit(ctx, dir, "", 1024, "check-ref-format", "--branch", name)
	branch := strings.TrimSuffix(string(out), "\n")
	if err != nil || branch == "" || strings.ContainsAny(branch, "\n\x00") {
		return "", errors.New("유효하지 않은 Git 브랜치 이름입니다.")
	}
	return branch, nil
}

// liveRecords lists a source workspace's worktrees after clearing abandoned
// reservations, which could otherwise never be reclaimed. keep names the
// request that is about to retry its own reservation. One whose cleanup
// fails stays listed, for reclaim or a later list to try again.
func (t *worktreeService) liveRecords(ctx context.Context, source, keep string) ([]managedWorkspace, error) {
	items, err := t.records(ctx, source)
	if err != nil {
		return nil, err
	}
	live := items[:0]
	for _, item := range items {
		if item.ID != keep && abandonedReservation(item) {
			err := t.releaseReservation(ctx, item.ID)
			if err == nil {
				continue
			}
			log.Printf("kept managed worktree reservation %s: %v", item.ID, err)
		}
		live = append(live, item)
	}
	return live, nil
}
func (t *worktreeService) list(w http.ResponseWriter, r *http.Request) {
	_, ws, release, ok := t.state.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	t.mu.Lock()
	items, err := t.liveRecords(r.Context(), ws.ID, "")
	t.mu.Unlock()
	if err != nil {
		http.Error(w, "Worktree 목록을 읽을 수 없습니다.", 500)
		return
	}
	writeJSON(w, obj{"items": items})
}
func (t *worktreeService) create(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RequestID string `json:"requestId"`
		Branch    string `json:"branch"`
	}
	if !input(w, r, &in) {
		return
	}
	pr, ws, release, ok := t.state.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()
	item, err := t.make(r.Context(), pr, ws, in.RequestID, in.Branch)
	if err != nil {
		http.Error(w, err.message, err.status)
		return
	}
	writeJSON(w, item)
}

// makeFor makes the managed Worktree that a task or a schedule asks for, on a
// branch of its own. Without a name for it, that is usual or usual-2 and so on,
// the first that is free.
func (t *worktreeService) makeFor(ctx context.Context, workspace, id, branch, usual string) (managedWorkspace, error) {
	pr, ws, release, ok := t.state.holdWorkspace(workspace, true)
	if !ok {
		return managedWorkspace{}, refuse(http.StatusConflict, "등록된 작업 경로를 선택하세요.")
	}
	defer release()
	if branch = strings.TrimSpace(branch); branch == "" {
		var err error
		if branch, err = freeBranch(ctx, ws.Directory, usual); err != nil {
			return managedWorkspace{}, refuse(http.StatusConflict, "Git 저장소의 브랜치를 읽지 못했습니다.")
		}
	}
	item, refusal := t.make(ctx, pr, ws, id, branch)
	if refusal != nil {
		return managedWorkspace{}, refusal
	}
	return item, nil
}

// made is the Worktree that was made under a request's ID, if there is one.
func (t *worktreeService) made(ctx context.Context, id string) (managedWorkspace, bool, error) {
	rows, err := t.state.registry.db.QueryContext(ctx, "SELECT "+managedColumns+" FROM managed_worktrees WHERE id=? AND status<>'creating'", id)
	if err != nil {
		return managedWorkspace{}, false, err
	}
	items, err := scanManaged(rows)
	if err != nil || len(items) == 0 {
		return managedWorkspace{}, false, err
	}
	return items[0], true, nil
}

// drop takes back the Worktree that was made under an ID for a session that
// then got no prompt, if there is one and nobody has used it: Git keeps one
// with a file that is not in its commit, and a branch that moved stays too.
// One that is kept is in the user's list of Worktrees.
func (t *worktreeService) drop(ctx context.Context, id string) {
	ctx, cancel := managedTimeout(context.WithoutCancel(ctx))
	defer cancel()
	item, found, err := t.made(ctx, id)
	if err != nil || !found || item.Status != "ready" {
		return
	}
	_, source, release, ok := t.state.holdWorkspace(item.Source, true)
	if !ok {
		return
	}
	defer release()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.state.mu.Lock()
	used := false
	for _, row := range t.state.sessions {
		used = used || row.Workspace == item.Workspace
	}
	t.state.mu.Unlock()
	if used {
		return
	}
	// Its preparation is for the session that did not come about.
	if err := t.state.quitRuns(ctx, item.Workspace); err != nil || t.workspaceBusy(item.Project, item.Workspace) {
		return
	}
	if checkManagedRepo(ctx, item.Directory, item.Common) != nil || !sameGitCommon(commonGitDirectory(source.Directory), item.Common) {
		return
	}
	if backlink, err := managedWorktreeBacklink(ctx, item.Directory); err != nil || backlink != filepath.Join(item.Directory, ".git") {
		return
	}
	if head, err := managedOID(ctx, item.Directory, "rev-parse", "HEAD"); err != nil || head != item.Base {
		return
	}
	if _, err = managedGit(ctx, source.Directory, "", 32<<10, "worktree", "remove", item.Directory); err == nil {
		if err = errors.Join(t.detach(ctx, item), dropCreatedBranch(ctx, source.Directory, item)); err == nil {
			_, err = t.state.registry.db.ExecContext(ctx, "DELETE FROM managed_worktrees WHERE id=? AND status='ready'", item.ID)
		}
	}
	if err != nil {
		log.Printf("could not take back the unused managed worktree %s: %v", item.ID, err)
	}
}

// detach takes the Workspace of a Worktree that is no longer where it was out
// of its Project.
func (t *worktreeService) detach(ctx context.Context, item managedWorkspace) error {
	s := t.state
	s.mu.Lock()
	project, ok := s.projects[item.Project]
	s.mu.Unlock()
	if !ok {
		return errManagedConflict
	}
	ws, found := project.workspace(item.Workspace)
	if !found {
		return nil
	}
	updated, err := s.registry.detachWorkspace(item.Project, ws.ID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.projects[item.Project] = updated
	s.projectsChanged()
	s.forgetWorkspaceSessions(item.Project, ws.ID, []Workspace{ws})
	s.emit("", "projects", s.projectList())
	s.mu.Unlock()
	s.forgetLeft(ctx)
	return nil
}

// freeBranch is name, or name with the first number that no branch has yet.
func freeBranch(ctx context.Context, dir, name string) (string, error) {
	ctx, cancel := managedTimeout(ctx)
	defer cancel()
	out, err := managedGit(ctx, dir, "", 1<<20, "for-each-ref", "--format=%(refname)", "refs/heads/"+name, "refs/heads/"+name+"-*")
	if err != nil {
		return "", err
	}
	taken := func(branch string) bool {
		// A branch can also stand in the way as a folder.
		return slices.ContainsFunc(strings.Split(string(out), "\n"), func(ref string) bool {
			return ref == "refs/heads/"+branch || strings.HasPrefix(ref, "refs/heads/"+branch+"/")
		})
	}
	free := name
	for n := 2; taken(free); n++ {
		free = fmt.Sprintf("%s-%d", name, n)
	}
	return free, nil
}

// make makes a managed Worktree of ws under the ID of the request for it, or
// finds the one an earlier try of the same request made. branch is the one to
// create for it; without one its HEAD is detached. The caller holds the
// Project's lock exclusively.
func (t *worktreeService) make(ctx context.Context, pr Project, ws Workspace, id, branch string) (managedWorkspace, *requestError) {
	fail := func(status int, message string) (managedWorkspace, *requestError) {
		return managedWorkspace{}, refuse(status, message)
	}
	if len(id) != 32 || !isHex(id) {
		return fail(400, "요청 ID를 확인하세요.")
	}
	customBranch := strings.TrimSpace(branch)
	if customBranch != "" && (len(customBranch) > 160 || strings.HasPrefix(customBranch, "-")) {
		return fail(400, "올바른 브랜치 이름을 입력하세요.")
	}
	ctx, cancel := managedTimeout(ctx)
	defer cancel()
	t.mu.Lock()
	defer t.mu.Unlock()
	items, err := t.liveRecords(ctx, ws.ID, id)
	if err != nil {
		return fail(500, "Worktree 등록 정보를 읽을 수 없습니다.")
	}
	var open int
	for _, item := range items {
		if item.ID == id {
			if item.Status == "creating" {
				return t.finishCreate(ctx, pr, ws, item, customBranch)
			}
			return item, nil
		}
		if item.Status != "archived" && item.Status != "removed" {
			open++
		}
	}
	if open >= 8 {
		return fail(http.StatusConflict, "이 작업 경로의 관리 Worktree 여덟 개를 정리한 뒤 추가하세요.")
	}
	common := commonGitDirectory(ws.Directory)
	if err = checkManagedRepo(ctx, ws.Directory, common); err != nil {
		return fail(http.StatusConflict, err.Error())
	}
	base, err := managedOID(ctx, ws.Directory, "rev-parse", "HEAD")
	head, headErr := managedGit(ctx, ws.Directory, "", 1024, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || headErr != nil {
		return fail(http.StatusConflict, "커밋이 있는 로컬 브랜치에서 Worktree를 만드세요.")
	}
	if customBranch != "" {
		if customBranch, err = managedBranchName(ctx, ws.Directory, customBranch); err != nil {
			return fail(400, err.Error())
		}
	}
	item := managedWorkspace{ID: id, Source: ws.ID, Project: pr.ID, Base: base, Branch: strings.TrimSpace(string(head)), VerifiedSource: true, Common: common, Status: "creating", Directory: managedDir(id, false)}
	if err = os.MkdirAll(filepath.Dir(item.Directory), 0700); err != nil {
		return fail(500, "관리 디렉터리를 만들 수 없습니다.")
	}
	if _, err = os.Lstat(item.Directory); !errors.Is(err, os.ErrNotExist) {
		return fail(http.StatusConflict, "지정한 Worktree 경로를 사용할 수 없습니다.")
	}
	if _, err = t.state.registry.db.ExecContext(ctx, "INSERT INTO managed_worktrees(id,project,source,base,ref,common,status,verified_source) VALUES(?,?,?,?,?,?,?,1)", item.ID, pr.ID, ws.ID, base, item.Branch, common, item.Status); err != nil {
		return fail(http.StatusConflict, "Worktree를 예약하지 못했습니다.")
	}
	return t.finishCreate(ctx, pr, ws, item, customBranch)
}
func isHex(id string) bool {
	return strings.IndexFunc(id, func(r rune) bool { return !(r >= 'a' && r <= 'f' || r >= '0' && r <= '9') }) < 0
}

// prepareAdd readies a reservation without a directory for `git worktree
// add`. What an earlier try of the same request left would make Git refuse
// it, so that goes first where it is provably the reservation's own. A
// branch to create is recorded before Git runs, and only once it is known
// not to exist: a branch that exists is someone's, and no row names it. A
// recorded branch stays the reservation's, whatever a retry names.
func (t *worktreeService) prepareAdd(ctx context.Context, dir string, item *managedWorkspace, customBranch string) (int, error) {
	const failed = "Worktree를 만들지 못했습니다. 브랜치 중복 여부와 상태를 확인하세요."
	if err := clearUnfinishedAdd(ctx, dir, *item); err != nil {
		return 409, errors.New(failed)
	}
	if item.CreatedBranch != "" || customBranch == "" {
		return 0, nil
	}
	name, err := managedBranchName(ctx, dir, customBranch)
	if err != nil {
		return 400, err
	}
	ref := "refs/heads/" + name
	branch, err := readManagedBranch(ctx, dir, ref)
	if err != nil {
		return 409, errors.New(failed)
	}
	if branch.exists {
		return 409, errors.New("이미 있는 브랜치입니다. 다른 브랜치 이름을 입력하세요.")
	}
	result, err := t.state.registry.db.ExecContext(ctx, "UPDATE managed_worktrees SET created_branch=? WHERE id=? AND status='creating' AND child='' AND created_branch=''", ref, item.ID)
	if err == nil {
		var n int64
		if n, err = result.RowsAffected(); err == nil && n != 1 {
			err = errManagedConflict
		}
	}
	if err != nil {
		return 500, errors.New("Worktree를 예약하지 못했습니다.")
	}
	item.CreatedBranch = ref
	return 0, nil
}

// finishCreate completes a reservation, also when the same request retries
// after a crash. A reservation whose directory exists is kept for that
// retry. One that fails before any directory exists is released with what
// Git made of it (releaseReservation): nothing on disk belongs to it, and a
// kept row could never be reclaimed.
func (t *worktreeService) finishCreate(ctx context.Context, pr Project, ws Workspace, item managedWorkspace, customBranch string) (managedWorkspace, *requestError) {
	fail := func(status int, message string) (managedWorkspace, *requestError) {
		return managedWorkspace{}, refuse(status, message)
	}
	release := func() {
		if !abandonedReservation(item) {
			return
		}
		// ctx may be what stopped Git; the cleanup gets a deadline of its own.
		cleanup, cancel := managedTimeout(context.WithoutCancel(ctx))
		defer cancel()
		if err := t.releaseReservation(cleanup, item.ID); err != nil {
			log.Printf("kept managed worktree reservation %s: %v", item.ID, err)
		}
	}
	if err := checkManagedRepo(ctx, ws.Directory, item.Common); err != nil {
		release()
		return fail(http.StatusConflict, err.Error())
	}
	if _, err := os.Lstat(item.Directory); errors.Is(err, os.ErrNotExist) {
		if status, err := t.prepareAdd(ctx, ws.Directory, &item, customBranch); err != nil {
			release()
			return fail(status, err.Error())
		}
		args := []string{"worktree", "add", "--detach", item.Directory, item.Base}
		if branch, ok := strings.CutPrefix(item.CreatedBranch, "refs/heads/"); ok {
			args = []string{"worktree", "add", "-b", branch, item.Directory, item.Base}
		}
		if _, err = managedGit(ctx, ws.Directory, "", 32<<10, args...); err != nil {
			release()
			return fail(http.StatusConflict, "Worktree를 만들지 못했습니다. 브랜치 중복 여부와 상태를 확인하세요.")
		}
	}
	if err := checkManagedRepo(ctx, item.Directory, item.Common); err != nil {
		return fail(http.StatusConflict, "생성 중인 경로의 소유권을 확인할 수 없습니다.")
	}
	if backlink, err := managedWorktreeBacklink(ctx, item.Directory); err != nil || backlink != filepath.Join(item.Directory, ".git") {
		return fail(http.StatusConflict, "생성 중인 경로의 소유권을 확인할 수 없습니다.")
	}

	head, err := managedOID(ctx, item.Directory, "rev-parse", "HEAD")
	if err != nil || head != item.Base {
		return fail(http.StatusConflict, errManagedConflict.Error())
	}
	updated, err := t.state.registry.attachWorkspace(pr.ID, item.Directory, false)
	if err == nil {
		_, err = t.state.updatedProject(pr.ID)
	}
	if err != nil {
		return fail(http.StatusConflict, "생성된 Worktree를 등록하지 못했습니다. 같은 요청으로 다시 확인하세요.")
	}
	for _, ws := range updated.Workspaces {
		if ws.Directory == item.Directory {
			item.Workspace = ws.ID
		}
	}
	if item.Workspace == "" {
		return fail(500, "등록한 작업 경로가 없습니다.")
	}
	if err = t.ready(ctx, item); err != nil {
		return fail(500, "Worktree 등록을 저장할 수 없습니다.")
	}
	item.Status = "ready"
	return item, nil
}

// ready records that a Worktree is there and registered as its Workspace. The
// run that prepares it is added with that: no prompt finds it ready before.
func (t *worktreeService) ready(ctx context.Context, item managedWorkspace) error {
	tx, err := t.state.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE managed_worktrees SET status='ready',child=? WHERE id=? AND status='creating' AND child=''", item.Workspace, item.ID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, errManagedConflict)
	}
	added, err := t.state.commands.prepareTx(ctx, tx, item.Project, item.Workspace)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	added()
	return nil
}
func (t *worktreeService) find(w http.ResponseWriter, r *http.Request, source string) (managedWorkspace, bool) {
	items, err := t.records(r.Context(), source)
	if err != nil {
		http.Error(w, "등록 정보를 읽을 수 없습니다.", 500)
		return managedWorkspace{}, false
	}
	for _, item := range items {
		if item.ID == r.PathValue("id") {
			return item, true
		}
	}
	http.NotFound(w, r)
	return managedWorkspace{}, false
}

// moved reports whether a cleanup stopped after the folder was archived.
func (w managedWorkspace) moved() bool {
	if w.Status != "reclaiming" {
		return false
	}
	_, err := os.Lstat(w.Directory)
	return errors.Is(err, os.ErrNotExist)
}

func (t *worktreeService) review(w http.ResponseWriter, r *http.Request) {
	_, ws, release, ok := t.state.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	item, ok := t.find(w, r, ws.ID)
	if !ok {
		return
	}
	if item.moved() {
		writeJSON(w, obj{"moved": true})
		return
	}
	if item.Status != "ready" && item.Status != "applying" && item.Status != "applied" && item.Status != "reclaiming" {
		http.Error(w, "이 Worktree의 변경을 읽을 수 없습니다.", http.StatusConflict)
		return
	}
	ctx, cancel := managedTimeout(r.Context())
	defer cancel()
	info, err := reviewManaged(ctx, ws.Directory, item)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, info)
}
func (t *worktreeService) change(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if action != "apply" && action != "reclaim" && action != "repair-source" {
		http.NotFound(w, r)
		return
	}
	var in struct{ Revision, SourceRef string }
	if !input(w, r, &in) {
		return
	}
	reviewed := len(in.Revision) == 64 && isHex(in.Revision)
	if !reviewed && action != "reclaim" {
		http.Error(w, "검토한 변경 버전이 필요합니다.", 400)
		return
	}
	pr, source, release, ok := t.state.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()
	t.mu.Lock()
	defer t.mu.Unlock()
	item, ok := t.find(w, r, source.ID)
	if !ok {
		return
	}
	if action == "reclaim" && abandonedReservation(item) {
		// Nothing was checked out, so there is no change to review or keep.
		ctx, cancel := managedTimeout(r.Context())
		defer cancel()
		if err := t.releaseReservation(ctx, item.ID); err != nil {
			http.Error(w, "작업을 끝내지 못했습니다. 원본과 Worktree 상태를 다시 확인하세요.", http.StatusConflict)
			return
		}
		item.Status = "removed"
		writeJSON(w, item)
		return
	}
	if action == "reclaim" && item.moved() {
		// Only the registration is left to take away, so there is no change to
		// review either.
		ctx, cancel := managedTimeout(r.Context())
		defer cancel()
		if t.state.surfaces.hasPending(pr.ID, item.Workspace) || len(t.state.terminals.active(item.Workspace)) != 0 {
			http.Error(w, "작업 경로를 아직 사용하고 있습니다.", http.StatusConflict)
			return
		}
		if err := t.finishReclaim(ctx, &item); err != nil {
			http.Error(w, "보관한 Worktree 등록을 확인할 수 없습니다.", http.StatusConflict)
			return
		}
		writeJSON(w, item)
		return
	}
	if !reviewed {
		http.Error(w, "검토한 변경 버전이 필요합니다.", 400)
		return
	}
	if action == "repair-source" && (item.Status != "ready" || item.VerifiedSource) {
		http.Error(w, errManagedConflict.Error(), http.StatusConflict)
		return
	}
	if item.Status == "removed" || item.Status == "archived" || action == "apply" && item.Status == "applied" {
		writeJSON(w, item)
		return
	}
	child, registered := pr.workspace(item.Workspace)
	if !registered || child.Directory != item.Directory || item.Workspace == "" {
		http.Error(w, "관리 Worktree 등록을 확인하세요.", http.StatusConflict)
		return
	}
	ctx, cancel := managedTimeout(r.Context())
	defer cancel()
	// Putting the folder away leaves the source as it is: what goes on there is
	// not in the way, and neither is what it looks like by now.
	where, touched := "원본과 Worktree", []Workspace{source, child}
	same := func(reviewed, now string) bool { return reviewed == now }
	if action == "reclaim" {
		where, touched, same = "이 Worktree", []Workspace{child}, sameFolder
	}
	for _, ws := range touched {
		if t.state.hooks.refused(w, r, pr.ID, ws) {
			return
		}
		if t.workspaceBusy(pr.ID, ws.ID) {
			http.Error(w, where+"에서 실행 중인 세션, 응답 대기, 터미널, 명령을 모두 끝낸 뒤 다시 시도하세요.", http.StatusConflict)
			return
		}
	}
	if !sameGitCommon(commonGitDirectory(source.Directory), item.Common) {
		http.Error(w, errManagedConflict.Error(), http.StatusConflict)
		return
	}

	if item.Status == "applying" && action == "apply" {
		// A crash may fall after Git advanced the ref but before SQLite recorded it.
		head, headErr := managedOID(ctx, source.Directory, "rev-parse", "HEAD")
		ref, refErr := managedGit(ctx, source.Directory, "", 1024, "symbolic-ref", "--quiet", "HEAD")
		if headErr == nil && head == item.Commit && refErr == nil && strings.TrimSpace(string(ref)) == item.Branch {
			item.Status = "applied"
			if saveErr := t.saveStatus(ctx, item); saveErr == nil {
				writeJSON(w, item)
				return
			}
		}
	}
	if item.Status == "removed" || item.Status == "archived" {
		writeJSON(w, item)
		return
	}
	info, err := reviewManaged(ctx, source.Directory, item)
	if err != nil || !same(in.Revision, info.Revision) {
		http.Error(w, errManagedConflict.Error(), http.StatusConflict)
		return
	}
	if action == "repair-source" {
		if info.SourceCandidate == "" || in.SourceRef != info.SourceCandidate {
			http.Error(w, errManagedConflict.Error(), http.StatusConflict)
			return
		}
		result, err := t.state.registry.db.ExecContext(ctx, `UPDATE managed_worktrees SET ref=?, verified_source=1
			WHERE id=? AND project=? AND source=? AND child=? AND ref=? AND verified_source=0 AND status='ready'`,
			in.SourceRef, item.ID, pr.ID, source.ID, child.ID, item.Branch)
		if err != nil {
			http.Error(w, "원본 브랜치를 기록할 수 없습니다.", 500)
			return
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			http.Error(w, errManagedConflict.Error(), http.StatusConflict)
			return
		}
		item.Branch = in.SourceRef
		writeJSON(w, item)
		return
	}
	if action == "apply" {
		if !info.Applicable {
			http.Error(w, info.Reason, http.StatusConflict)
			return
		}
		item.Commit, err = createManagedCommit(ctx, item, info.Tree)
		if err == nil {
			item.Status = "applying"
			err = t.saveStatus(ctx, item)
		}
		if err == nil {
			err = mergeManaged(ctx, source.Directory, item)
		}
		if err == nil {
			item.Status = "applied"
			err = t.saveStatus(ctx, item)
		}
	} else {
		item.Status = "reclaiming"
		err = t.saveStatus(ctx, item)
		if err == nil {
			err = t.finishReclaim(ctx, &item)
		}
	}
	if err != nil {
		http.Error(w, "작업을 끝내지 못했습니다. 원본과 Worktree 상태를 다시 확인하세요.", http.StatusConflict)
		return
	}
	writeJSON(w, item)
}
func (t *worktreeService) saveStatus(ctx context.Context, item managedWorkspace) error {
	_, err := t.state.registry.db.ExecContext(ctx, "UPDATE managed_worktrees SET status=?,commit_oid=? WHERE id=?", item.Status, item.Commit, item.ID)
	return err
}
func (t *worktreeService) finishReclaim(ctx context.Context, item *managedWorkspace) error {
	dest := managedDir(item.ID, true)
	parent := t.sourceDir(*item)
	if parent == "" || checkManagedRepo(ctx, parent, item.Common) != nil {
		return errManagedConflict
	}
	_, sourceErr := os.Lstat(item.Directory)
	switch {
	case sourceErr == nil:
		if err := checkManagedRepo(ctx, item.Directory, item.Common); err != nil {
			return err
		}
		if backlink, err := managedWorktreeBacklink(ctx, item.Directory); err != nil || backlink != filepath.Join(item.Directory, ".git") {
			return errManagedConflict
		}
		if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
			return errManagedConflict
		}
		// Move the entire linked checkout so ignored and untracked bytes survive.
		if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return err
		}
		if _, err := managedGit(ctx, parent, "", 32<<10, "worktree", "move", item.Directory, dest); err != nil {
			return err
		}
	case !errors.Is(sourceErr, os.ErrNotExist):
		return sourceErr
	}
	if err := checkManagedRepo(ctx, dest, item.Common); err != nil {
		return err
	}
	backlink, err := managedWorktreeBacklink(ctx, dest)
	if err != nil {
		return err
	}
	if backlink == filepath.Join(item.Directory, ".git") {
		// Git can move the directory before rewriting its admin back-reference.
		if _, err = managedGit(ctx, parent, "", 32<<10, "worktree", "repair", dest); err != nil {
			return err
		}
		backlink, err = managedWorktreeBacklink(ctx, dest)
	}
	if err != nil || backlink != filepath.Join(dest, ".git") {
		return errManagedConflict
	}
	if err := t.detach(ctx, *item); err != nil {
		return err
	}
	item.Status = "archived"
	item.Directory = dest
	return t.saveStatus(ctx, *item)
}
func (t *worktreeService) sourceDir(item managedWorkspace) string {
	s := t.state
	s.mu.Lock()
	defer s.mu.Unlock()
	ws, _ := s.projects[item.Project].workspace(item.Source)
	return ws.Directory
}

func (t *worktreeService) busy(workspace string) bool {
	if t.state.registry == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	rows, err := t.state.registry.db.Query("SELECT id,status,child FROM managed_worktrees WHERE (source=? OR child=?) AND status NOT IN ('removed','archived')", workspace, workspace)
	if err != nil {
		return true
	}
	var open []managedWorkspace
	for rows.Next() {
		var item managedWorkspace
		if err = rows.Scan(&item.ID, &item.Status, &item.Workspace); err != nil {
			break
		}
		open = append(open, item)
	}
	rows.Close()
	if err != nil || rows.Err() != nil {
		return true
	}
	for _, item := range open {
		// An abandoned reservation holds nothing; clear it instead of
		// asking the user to reclaim a worktree that was never made.
		if !abandonedReservation(item) {
			return true
		}
		ctx, cancel := managedTimeout(context.Background())
		err := t.releaseReservation(ctx, item.ID)
		cancel()
		if err != nil {
			log.Printf("kept managed worktree reservation %s: %v", item.ID, err)
			return true
		}
	}
	return false
}

func (t *worktreeService) workspaceBusy(projectID, workspaceID string) bool {
	s := t.state
	if s.surfaces.hasPending(projectID, workspaceID) || len(s.terminals.active(workspaceID)) != 0 {
		return true
	}
	if runs, err := s.activeRuns(context.Background(), projectID, workspaceID); err != nil || len(runs) != 0 {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, row := range s.sessions {
		if row.Workspace != workspaceID {
			continue
		}
		if s.submitting[key] || executing(row.Status) || !row.Attention.Known || row.Attention.Permissions+row.Attention.Questions > 0 {
			return true
		}
	}
	return false
}

// recoverReservations runs at startup, before any request can hold a
// reservation, so every row still `creating` belongs to an earlier Daemon
// that stopped part-way. The client never retries with the same request ID
// after a restart, so such a row otherwise stays forever: it counts toward
// the limit of eight and keeps the source workspace from being unregistered.
func (t *worktreeService) recoverReservations(ctx context.Context) {
	if t.state.registry == nil {
		return
	}
	rows, err := t.state.registry.db.QueryContext(ctx, "SELECT "+managedColumns+" FROM managed_worktrees WHERE status='creating'")
	var items []managedWorkspace
	if err == nil {
		items, err = scanManaged(rows)
	}
	if err != nil {
		log.Printf("could not read managed worktree reservations: %v", err)
		return
	}
	for _, item := range items {
		op, cancel := managedTimeout(ctx)
		err := t.recoverReservation(op, item)
		cancel()
		if err != nil {
			log.Printf("kept managed worktree reservation %s: %v", item.ID, err)
		}
	}
}

// recoverReservation finishes or removes one reservation of an earlier
// Daemon. A directory is removed only when it provably holds nothing but the
// start of the reservation's own checkout; anything else is kept.
func (t *worktreeService) recoverReservation(ctx context.Context, item managedWorkspace) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if abandonedReservation(item) {
		return t.releaseReservation(ctx, item.ID)
	}
	if item.Workspace != "" {
		return errors.New("the row names a workspace but is not finished")
	}
	// The Workspace was registered and only the row was not updated: finish
	// it as finishCreate would have. Work may already be under way there.
	if item.Workspace = t.registeredAt(item); item.Workspace != "" {
		return t.ready(ctx, item)
	}
	info, err := os.Lstat(item.Directory)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("the reserved path is not a directory")
	}
	entries, err := os.ReadDir(item.Directory)
	if err == nil && len(entries) == 0 {
		// Git stopped right after making the directory. Remove only
		// succeeds while it is still empty.
		if err := os.Remove(item.Directory); err != nil {
			return err
		}
		return t.releaseReservation(ctx, item.ID)
	}
	parent := t.sourceDir(item)
	if parent == "" {
		return errors.New("the source workspace is not registered")
	}
	if err == nil && len(entries) == 1 && entries[0].Name() == ".git" {
		entry, stopped, err := checkoutBeforeHead(item)
		if err != nil {
			return err
		}
		if stopped {
			// Git cannot open the directory, so it cannot remove it either:
			// its own .git file and the directory go here, and the entry
			// once the directory is gone. Remove fails on anything added.
			if err := os.Remove(filepath.Join(item.Directory, ".git")); err != nil {
				return err
			}
			if err := os.Remove(item.Directory); err != nil {
				return err
			}
			if err := removeUnfinishedEntry(ctx, parent, entry, item.Directory); err != nil {
				return err
			}
			return t.releaseReservation(ctx, item.ID)
		}
	}
	if err := halfMadeCheckout(ctx, item); err != nil {
		return err
	}
	// --force twice: Git keeps an unfinished add locked as "initializing".
	if _, err := managedGit(ctx, parent, "", 32<<10, "worktree", "remove", "--force", "--force", item.Directory); err != nil {
		return err
	}
	// Without its worktree the branch is checked out nowhere, and goes with
	// the row.
	return t.releaseReservation(ctx, item.ID)
}

// registeredAt returns the ID of the registered workspace at the
// reservation's directory, if any.
func (t *worktreeService) registeredAt(item managedWorkspace) string {
	s := t.state
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ws := range s.projects[item.Project].Workspaces {
		if ws.Directory == item.Directory {
			return ws.ID
		}
	}
	return ""
}

// checkoutBeforeHead reports whether a reservation's directory, which holds
// only .git, is what `git worktree add` left before it wrote HEAD: a .git
// file naming an entry of the reservation's repository that an unfinished
// add of the directory left (unfinishedEntry) and that names the directory
// back, as Git writes gitdir before the .git file. Without HEAD, Git cannot
// open the directory, and halfMadeCheckout cannot tell it from anyone's.
func checkoutBeforeHead(item managedWorkspace) (entry string, stopped bool, err error) {
	common, _, _, ok := splitGitCommon(item.Common)
	if !ok {
		return "", false, nil
	}
	link, err := readAdminFile(filepath.Join(item.Directory, ".git"))
	if err != nil {
		return "", false, ignoreMissing(err)
	}
	target, ok := strings.CutPrefix(link, "gitdir: ")
	if !ok {
		return "", false, nil
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(item.Directory, target)
	}
	entry = filepath.Clean(target)
	if filepath.Dir(entry) != filepath.Join(common, "worktrees") {
		return "", false, nil
	}
	proven, named, err := unfinishedEntry(entry, item.Directory)
	return entry, proven && named, err
}

// halfMadeCheckout proves that a reservation's directory is its own linked
// worktree, at the reserved commit, holding a subset of that commit's files
// with their committed contents: a checkout that `git worktree add` had not
// finished. A new, changed or ignored file is someone's work and fails it.
func halfMadeCheckout(ctx context.Context, item managedWorkspace) error {
	if err := checkManagedRepo(ctx, item.Directory, item.Common); err != nil {
		return err
	}
	if backlink, err := managedWorktreeBacklink(ctx, item.Directory); err != nil || backlink != filepath.Join(item.Directory, ".git") {
		return errManagedConflict
	}
	if head, err := managedOID(ctx, item.Directory, "rev-parse", "HEAD"); err != nil || head != item.Base {
		return errManagedConflict
	}
	scratch, err := os.MkdirTemp("", "ez-code-index-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	// Compare with the commit itself, not with an index Git may have left
	// half-written.
	index := filepath.Join(scratch, "index")
	if _, err = managedGit(ctx, item.Directory, index, 1024, "read-tree", item.Base); err != nil {
		return err
	}
	if _, err = managedGit(ctx, item.Directory, index, 64<<10, "update-index", "-q", "--refresh"); err != nil && !gitExit(err, 1) {
		return err
	}
	changed, err := managedGit(ctx, item.Directory, index, 1<<20, "diff-files", "--name-status", "--no-renames", "-z")
	if err != nil {
		return err
	}
	fields := strings.Split(strings.TrimSuffix(string(changed), "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		if fields[i] != "D" {
			return errors.New("the directory holds changed files")
		}
	}
	// Without --exclude-standard: ignored files are someone's files too.
	others, err := managedGit(ctx, item.Directory, index, 4096, "ls-files", "--others", "-z")
	if err != nil {
		return err
	}
	if len(others) != 0 {
		return errors.New("the directory holds files outside the reserved commit")
	}
	return nil
}
