package ade

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"ez-code/internal/commands"
	"ez-code/internal/githubhost"
)

// workspaceFlow is how far the work in a Workspace has come: what has changed
// since it began, whether the checks passed on that, and whether it is on
// GitHub. The pull request of its branch comes on its own (pullView).
type workspaceFlow struct {
	Git        bool   `json:"git"`
	Repository string `json:"repository,omitempty"` // [host/]owner/name of registered GitHub origin
	Login      bool   `json:"login,omitempty"`      // the user lets ez-code ask GitHub about it
	Branch     string `json:"branch,omitempty"`     // "" when none is checked out
	Default    string `json:"default,omitempty"`    // the branch that work goes back to
	Head       string `json:"head,omitempty"`       // "" before the first commit
	Tree       string `json:"tree,omitempty"`       // the files as they are now
	// The work is compared with the commit Base, where it left BaseBranch.
	Base       string        `json:"base,omitempty"`
	BaseBranch string        `json:"baseBranch,omitempty"`
	Ahead      int           `json:"ahead,omitempty"`    // commits since
	Commits    []flowCommit  `json:"commits,omitempty"`  // the last of them, the latest first
	Changed    flowNumbers   `json:"changed"`            // since Base, with what is not committed
	Open       flowNumbers   `json:"open"`               // not committed
	Pushed     string        `json:"pushed,omitempty"`   // the commit origin has of the branch
	Unpushed   int           `json:"unpushed,omitempty"` // commits origin does not have
	Worktree   *flowWorktree `json:"worktree,omitempty"` // it is one ez-code made
	Checks     []flowCheck   `json:"checks"`             // every registered one
	Prepare    *commands.Run `json:"prepare,omitempty"`  // the last preparation
}

type flowCommit struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
}

type flowNumbers struct {
	Files   int  `json:"files,omitempty"`
	Added   int  `json:"added,omitempty"`
	Deleted int  `json:"deleted,omitempty"`
	More    bool `json:"more,omitempty"` // that is not all of it
}

type flowWorktree struct {
	ID     string `json:"id"`
	Source string `json:"source"` // the Workspace it was made from
	Status string `json:"status"`
}

type flowCheck struct {
	ID   string        `json:"id"`
	Name string        `json:"name"`
	Run  *commands.Run `json:"run,omitempty"` // the last one here
	// Stale: the files are no longer those it ran on, or nobody knows.
	Stale bool       `json:"stale,omitempty"`
	Retry *flowRetry `json:"retry,omitempty"`
}

const flowCommitsShown = 30

// flowCache has the numbers of the last comparisons. Those of two trees never
// change.
type flowCache struct {
	mu   sync.Mutex
	have map[string]flowNumbers
}

func (c *flowCache) get(key string, compare func() (flowNumbers, error)) (flowNumbers, error) {
	c.mu.Lock()
	numbers, ok := c.have[key]
	c.mu.Unlock()
	if ok {
		return numbers, nil
	}
	numbers, err := compare()
	if err != nil {
		return numbers, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.have == nil || len(c.have) >= 256 {
		c.have = map[string]flowNumbers{}
	}
	c.have[key] = numbers
	return numbers, nil
}

func (s *State) flowRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/workspaces/{workspace}/flow", s.showFlow)
	mux.HandleFunc("GET /api/workspaces/{workspace}/changes", s.showChanges)
}

func (s *State) showFlow(w http.ResponseWriter, r *http.Request) {
	project, ws, release, ok := s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 2*gitReadTimeout)
	defer cancel()
	flow, err := s.flow(ctx, project, ws)
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, flow)
}

func (s *State) flow(ctx context.Context, project Project, ws Workspace) (workspaceFlow, error) {
	flow := workspaceFlow{Checks: []flowCheck{}}
	root, err := openWorkspaceRoot(ws.Directory)
	if err != nil {
		return flow, err
	}
	defer root.Close()
	g, available, err := discoverGit(ctx, root)
	if err != nil {
		return flow, err
	}
	if available {
		flow.Git = true
		if err := s.flowGit(ctx, g, ws, &flow); err != nil {
			return flow, err
		}
	}
	flow.Login = project.githubConnected(flow.Repository)
	return flow, s.flowChecks(ctx, project, ws, &flow)
}

// flowPlace finds out where a Workspace stands among the branches: which one is
// checked out, where work goes back to, and where this work began.
func (s *State) flowPlace(ctx context.Context, g gitWorkspace, ws Workspace, flow *workspaceFlow) error {
	var err error
	if flow.Branch, err = g.checkedOut(ctx); err != nil {
		return err
	}
	flow.Head = g.head
	if flow.Default, err = g.defaultBranch(ctx); err != nil {
		return err
	}
	if repository, err := workspaceRepository(ctx, ws); err == nil {
		host, _ := githubhost.Split(repository)
		if s.registry.githubRegistered(ctx, host) {
			flow.Repository = repository
		}
	}
	source, start := "", ""
	if s.registry != nil {
		made, err := s.managedTrees.madeAs(ctx, ws.ID)
		if err != nil {
			return err
		}
		if made.ID != "" {
			flow.Worktree = &flowWorktree{made.ID, made.Source, made.Status}
			source, start = made.Branch, made.Base
		}
	}
	base, err := g.base(ctx, flow.Branch, flow.Default, source, start)
	if err != nil {
		return err
	}
	flow.Base, flow.BaseBranch, flow.Ahead = base.Commit, base.Branch, base.Ahead
	return nil
}

func (s *State) flowGit(ctx context.Context, g gitWorkspace, ws Workspace, flow *workspaceFlow) error {
	if err := s.flowPlace(ctx, g, ws, flow); err != nil {
		return err
	}
	if flow.Ahead > 0 {
		out, err := g.git(ctx, 256<<10, "log", "--no-decorate", "--no-show-signature", "-z", "--format=%H%x1f%s", "-n", strconv.Itoa(flowCommitsShown), "HEAD", "^"+flow.Base)
		if err != nil {
			return err
		}
		for entry := range strings.SplitSeq(string(out), "\x00") {
			if hash, subject, ok := strings.Cut(entry, "\x1f"); ok {
				flow.Commits = append(flow.Commits, flowCommit{hash, clippedText(subject, 300)})
			}
		}
	}
	if err := g.flowPushed(ctx, flow); err != nil {
		return err
	}
	side, err := openSideGit(ctx, g)
	if err != nil {
		return err
	}
	defer side.close()
	own, compared, err := side.trees(ctx)
	if flow.Tree = own; err != nil || flow.Head == "" {
		return err
	}
	since := func(commit string) (flowNumbers, error) {
		return s.flowNumbers.get(g.prefix+"\x00"+commit+"\x00"+compared, func() (numbers flowNumbers, err error) {
			list, more, err := side.changes(ctx, commit, compared)
			numbers.Files, numbers.More = len(list), more
			for _, item := range list {
				numbers.Added += item.Added
				numbers.Deleted += item.Deleted
			}
			return numbers, err
		})
	}
	if flow.Open, err = since(flow.Head); err != nil {
		return err
	}
	flow.Changed, err = since(flow.Base)
	return err
}

// flowPushed says what of the branch is on origin, as far as this repository
// knows.
func (g gitWorkspace) flowPushed(ctx context.Context, flow *workspaceFlow) error {
	flow.Unpushed = flow.Ahead
	if flow.Branch == "" {
		return nil
	}
	ref := originBranch + flow.Branch
	commits, _, err := g.refsOf(ctx, ref)
	if err != nil || commits[ref] == "" || flow.Head == "" {
		return err
	}
	flow.Pushed = commits[ref]
	out, err := g.git(ctx, 64, "rev-list", "--count", "HEAD", "^"+flow.Pushed)
	if err != nil {
		return err
	}
	flow.Unpushed, err = strconv.Atoi(strings.TrimSpace(string(out)))
	return err
}

// checkedOut is the branch that is checked out, "" for a commit without one.
func (g gitWorkspace) checkedOut(ctx context.Context) (string, error) {
	out, err := g.git(ctx, 4096, "symbolic-ref", "--quiet", "HEAD")
	if gitExit(err, 1) {
		return "", nil
	}
	return strings.TrimPrefix(strings.TrimSuffix(string(out), "\n"), localBranch), err
}

func (s *State) flowChecks(ctx context.Context, project Project, ws Workspace, flow *workspaceFlow) error {
	list, err := s.commands.runs.Commands(ctx, project.ID)
	if err != nil {
		return err
	}
	last, err := s.commands.runs.Latest(ctx, ws.ID)
	if err != nil {
		return err
	}
	runs := map[string]*commands.Run{}
	for i, run := range last {
		runs[run.Command] = &last[i]
	}
	for _, c := range list {
		run := runs[c.ID]
		if c.Kind == commands.Prepare {
			flow.Prepare = run
			continue
		}
		flow.Checks = append(flow.Checks, flowCheck{ID: c.ID, Name: c.Name, Run: run, Stale: run != nil && (run.Tree == "" || run.Tree != flow.Tree), Retry: s.retryOf(run)})
	}
	return nil
}

// flowChanges is the list of files that differ from a commit.
type flowChanges struct {
	Base  string       `json:"base"`
	Tree  string       `json:"tree"`
	Files []baseChange `json:"files"`
	More  bool         `json:"more,omitempty"`
}

// showChanges compares the Workspace with the commit its flow names. It
// is given back, so that the list and the diffs of its files are about one.
func (s *State) showChanges(w http.ResponseWriter, r *http.Request) {
	base := r.URL.Query().Get("base")
	if !validGitOID(base) {
		http.Error(w, "비교할 커밋을 확인하세요.", http.StatusBadRequest)
		return
	}
	_, ws, release, ok := s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 2*gitReadTimeout)
	defer cancel()
	out, err := changesSince(ctx, ws, base)
	if errors.Is(err, errNoCommit) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		gitUnavailable(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

var errNoCommit = errors.New("the repository has no such commit")

// changesSince compares the files of a Workspace with a commit.
func changesSince(ctx context.Context, ws Workspace, base string) (out flowChanges, err error) {
	out.Base = base
	err = sinceBase(ctx, ws, base, func(side *sideGit, tree string) (err error) {
		out.Tree = tree
		if out.Files, out.More, err = side.changes(ctx, base, tree); len(out.Files) > gitChangeLimit {
			out.Files, out.More = out.Files[:gitChangeLimit], true
		}
		return err
	})
	return out, err
}

// patchSince is the same as one patch, of which at most limit bytes are read.
func patchSince(ctx context.Context, ws Workspace, base string, limit int) (patch string, more bool, err error) {
	err = sinceBase(ctx, ws, base, func(side *sideGit, tree string) error {
		out, err := side.run(ctx, limit, "diff-tree", "-r", "-p", "--no-color", "--no-renames", "--no-ext-diff", "--no-textconv", "--relative", base, tree, "--")
		if more = errors.Is(err, errGitOutputLimit); more {
			err = nil
		}
		patch = strings.ToValidUTF8(string(out), "\uFFFD")
		return err
	})
	return patch, more, err
}

// sinceBase calls do with the files of a Workspace as a tree, if it has the
// commit they are to be compared with.
func sinceBase(ctx context.Context, ws Workspace, base string, do func(side *sideGit, tree string) error) error {
	root, err := openWorkspaceRoot(ws.Directory)
	if err != nil {
		return err
	}
	defer root.Close()
	g, available, err := discoverGit(ctx, root)
	if err != nil {
		return err
	}
	if !available || !g.hasCommit(ctx, base) {
		return errNoCommit
	}
	side, err := openSideGit(ctx, g)
	if err != nil {
		return err
	}
	defer side.close()
	_, tree, err := side.trees(ctx)
	if err != nil {
		return err
	}
	return do(side, tree)
}

func (g gitWorkspace) hasCommit(ctx context.Context, commit string) bool {
	_, err := g.git(ctx, 128, "rev-parse", "--quiet", "--verify", commit+"^{commit}")
	return err == nil
}
