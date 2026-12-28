package ade

import (
	"cmp"
	"context"
	"errors"
	"log"
	"os/exec"
	"slices"
	"sync"
	"time"

	"ez-code/internal/forge"
	"ez-code/internal/githubhost"
	"ez-code/internal/tasks"
)

// How often GitHub is asked about a pull request while nobody looks: often
// while something moves, then less, then not at all until the user asks or
// work goes on in the Workspace. Nothing is ever sent to an agent from here.
const (
	pullMoving  = 2 * time.Minute  // checks run, or it changed within the last hour
	pullToday   = 10 * time.Minute // it changed within a day, or an agent may open one
	pullLater   = time.Hour        // it changed within a week
	pullsAnHour = 60               // requests of the watch
	// pullFresh is how old the answer to a page that opens may be.
	pullFresh   = 30 * time.Second
	pullTimeout = 25 * time.Second
)

// pullService knows the pull requests of the branches that are checked out in
// the registered Workspaces. What it knows is in memory only: GitHub has it.
type pullService struct {
	s         *State
	admission *releaseAdmission
	github    forge.Client
	now       func() time.Time
	wake      chan struct{}

	mu    sync.Mutex // taken last
	repos map[string]*pullRepository
	asked []time.Time // when the watch sent a request, within the last hour
}

type pullRepository struct {
	reading  sync.Mutex // one request at a time; taken before pullService.mu
	view     repositoryView
	branches map[string]pullView
	failures int
	next     time.Time // the watch waits until then after a failure
}

// repositoryView is a repository on GitHub, and what keeps ez-code from
// reading it.
type repositoryView struct {
	forge.Repository
	Read    int64  `json:"read"` // when GitHub last answered; 0: never
	Problem string `json:"problem,omitempty" ts:"'missing' | 'signed-out' | 'limited' | 'unreachable' | 'not-found' | 'refused'"`
	Message string `json:"message,omitempty"` // GitHub's own words
	Until   int64  `json:"until,omitempty"`   // limited: when it answers again
}

// pullView is what GitHub says of a branch. Without a pull there is none.
type pullView struct {
	Repository string      `json:"repository"`
	Branch     string      `json:"branch"`
	Pull       *forge.Pull `json:"pull,omitempty"`
	Read       int64       `json:"read"`
}

// pullUpdate is what the browsers hear of a repository. A new page gets one of
// each.
type pullUpdate struct {
	Repository repositoryView `json:"repository"`
	Pulls      []pullView     `json:"pulls"`
}

func newPullService(s *State, admission *releaseAdmission) *pullService {
	return &pullService{s: s, admission: admission, now: time.Now, wake: make(chan struct{}, 1), repos: map[string]*pullRepository{}}
}

// Keep the host in every key and link, but send only owner/name in requests
// to GitHub. The client is copied, never retargeted under another request.
func (p *pullService) clientFor(repository string) (forge.Client, string) {
	host, slug := githubhost.Split(repository)
	client := p.github
	client.Host = host
	command := client.Command
	client.Command = func(ctx context.Context, args ...string) (*exec.Cmd, error) {
		if !p.s.registry.githubRegistered(ctx, host) {
			return nil, errGitHubUnregistered
		}
		if command != nil {
			return command(ctx, args...)
		}
		return hostGitHubCommand(ctx, host, args...)
	}
	return client, slug
}

func (p *pullService) forgetHost(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for name := range p.repos {
		if h, _ := githubhost.Split(name); h == host {
			delete(p.repos, name)
		}
	}
}

// look has the watch look for what is due. It is safe without a service.
func (p *pullService) look() {
	if p == nil {
		return
	}
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *pullService) repository(name string) *pullRepository {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.repos[name]
	if r == nil {
		r = &pullRepository{view: repositoryView{Repository: forge.Repository{Name: name, Methods: []string{}}}, branches: map[string]pullView{}}
		p.repos[name] = r
	}
	return r
}

// known is what was last read of a branch.
func (p *pullService) known(repository, branch string) (repositoryView, pullView) {
	r := p.repository(repository)
	p.mu.Lock()
	defer p.mu.Unlock()
	view, ok := r.branches[branch]
	if !ok {
		view = pullView{Repository: repository, Branch: branch}
	}
	return r.view, view
}

func (p *pullService) updates() []pullUpdate {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := []pullUpdate{}
	for _, r := range p.repos {
		one := pullUpdate{Repository: r.view, Pulls: []pullView{}}
		for _, view := range r.branches {
			one.Pulls = append(one.Pulls, view)
		}
		slices.SortFunc(one.Pulls, func(a, b pullView) int { return cmp.Compare(a.Branch, b.Branch) })
		list = append(list, one)
	}
	slices.SortFunc(list, func(a, b pullUpdate) int { return cmp.Compare(a.Repository.Name, b.Repository.Name) })
	return list
}

// read asks GitHub about branches of a repository and tells the browsers. let
// admits what that writes to the tasks.
func (p *pullService) read(ctx context.Context, repository string, branches []string, let func() (func(), error)) error {
	r := p.repository(repository)
	r.reading.Lock()
	defer r.reading.Unlock()
	return p.readHeld(ctx, r, repository, branches, let)
}

func (p *pullService) readHeld(ctx context.Context, r *pullRepository, repository string, branches []string, let func() (func(), error)) error {
	ctx, cancel := context.WithTimeout(ctx, pullTimeout)
	defer cancel()
	client, slug := p.clientFor(repository)
	info, pulls, err := client.Read(ctx, slug, branches)
	now := p.now()
	update := pullUpdate{Pulls: []pullView{}}
	var found []pullView
	// Publish atomically with host removal. The answer may have been
	// in flight while the user removed and registered the domain again.
	p.s.mu.Lock()
	p.mu.Lock()
	if p.repos[repository] != r {
		p.mu.Unlock()
		p.s.mu.Unlock()
		return errGitHubUnregistered
	}
	if err != nil {
		r.failed(err, now)
	} else {
		name := r.view.Name // as the remote has it; GitHub's own may differ in case
		r.view = repositoryView{Repository: info, Read: now.UnixMilli()}
		r.view.Name = name
		r.failures, r.next = 0, time.Time{}
		for _, branch := range branches {
			view := pullView{Repository: name, Branch: branch, Read: now.UnixMilli()}
			if pull, ok := pulls[branch]; ok {
				pull.Repository = name
				pull.URL = githubhost.Web(name) + "/pull/" + itoa(pull.Number)
				view.Pull = &pull
				if before := r.branches[branch].Pull; before == nil || before.Number != pull.Number {
					found = append(found, view)
				}
			}
			r.branches[branch] = view
			update.Pulls = append(update.Pulls, view)
		}
	}
	update.Repository = r.view
	p.mu.Unlock()
	p.s.emit("", "pulls", update)
	p.s.mu.Unlock()
	for _, view := range found {
		if view.Pull.State == "open" {
			p.link(ctx, view, let)
		}
	}
	return err
}

func (r *pullRepository) failed(err error, now time.Time) {
	r.failures++
	e := &forge.Error{Problem: forge.Unreachable}
	errors.As(err, &e)
	r.view.Problem, r.view.Message, r.view.Until = string(e.Problem), e.Message, 0
	switch e.Problem {
	case forge.Limited:
		r.next, r.view.Until = e.Until, e.Until.UnixMilli()
	case forge.Unreachable:
		r.next = now.Add(min(pullMoving<<min(r.failures-1, 4), 30*time.Minute))
	default: // for the user to resolve
		r.next = now.Add(time.Hour)
	}
}

// link ties a pull request to the tasks that are worked on in the Workspaces of
// its branch, whoever opened it.
func (p *pullService) link(ctx context.Context, view pullView, let func() (func(), error)) {
	service := p.s.tasks
	if service == nil {
		return
	}
	link := tasks.Link{Kind: tasks.LinkPR, Target: view.Repository + "#" + itoa(view.Pull.Number), Label: view.Pull.Title}
	for _, at := range p.located(ctx) {
		if at.branch != view.Branch || at.repository != view.Repository {
			continue
		}
		place, err := service.place(ctx, at.project)
		if err == nil {
			err = service.store.LinkWork(ctx, place, p.s.workIn(at.workspace), link, let)
		}
		if err != nil {
			log.Printf("could not link the pull request %s to its task: %v", link.Target, err)
		}
	}
}

// pullPlace is a Workspace with a branch checked out that can have a pull
// request.
type pullPlace struct {
	project, repository, branch, loginHost string
	workspace                              Workspace
	worked                                 int64 // when a session last did something there
}

// places are those of the Projects whose user lets ez-code ask GitHub.
func (p *pullService) places() []pullPlace {
	var list []pullPlace
	s := p.s
	s.mu.Lock()
	for _, project := range s.projects {
		if !project.GitHubLogin {
			continue
		}
		for _, ws := range project.Workspaces {
			at := pullPlace{project: project.ID, workspace: ws, loginHost: project.GitHubLoginHost}
			for _, row := range s.sessions {
				if row.Workspace == ws.ID {
					at.worked = max(at.worked, row.Updated)
				}
			}
			list = append(list, at)
		}
	}
	s.mu.Unlock()
	return list
}

// located adds the repository and the branch, which are read from disk.
func (p *pullService) located(ctx context.Context) []pullPlace {
	list := p.places()
	out := list[:0]
	for _, at := range list {
		// Re-read origin before contacting a host, even if a previous
		// request to the workspace's old origin is still fresh.
		at.repository, _ = workspaceRepository(ctx, at.workspace)
		host, _ := githubhost.Split(at.repository)
		allowed, err := githubhost.Selected(at.loginHost)
		if err != nil || at.repository == "" || host != allowed || !p.s.registry.githubRegistered(ctx, host) {
			continue
		}
		if at.branch = checkedOutBranch(ctx, at.workspace); at.branch == "" {
			continue
		}
		if info, _ := p.known(at.repository, at.branch); info.Default == at.branch {
			continue // work goes back to it, not from it
		}
		out = append(out, at)
	}
	return out
}

// due is when a branch is to be read again, zero for never.
func (view pullView) due(worked int64, now time.Time) time.Time {
	if view.Read == 0 {
		return now
	}
	read := time.UnixMilli(view.Read)
	if view.Pull == nil || view.Pull.State != "open" {
		// An agent may open one, on the same branch after a merge too.
		if time.UnixMilli(worked).After(read.Add(-time.Hour)) && now.Sub(time.UnixMilli(worked)) < time.Hour {
			return read.Add(pullToday)
		}
		return time.Time{}
	}
	pull := view.Pull
	moved := max(pull.Updated, worked)
	for _, check := range pull.Runs {
		moved = max(moved, check.Started, check.Ended)
	}
	switch still := now.Sub(time.UnixMilli(moved)); {
	case still < time.Hour, still < 24*time.Hour && (pull.Checks == "running" || pull.Merge == "unknown"):
		return read.Add(pullMoving)
	case still < 24*time.Hour:
		return read.Add(pullToday)
	case still < 7*24*time.Hour:
		return read.Add(pullLater)
	}
	return time.Time{}
}

// run keeps what is known up to date until ctx is done.
func (p *pullService) run(ctx context.Context) {
	for {
		timer := time.NewTimer(p.step(ctx))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-p.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// step reads what is due and returns how long the watch may wait.
func (p *pullService) step(ctx context.Context) time.Duration {
	type branch struct {
		name string
		due  time.Time
	}
	now, by := p.now(), map[string][]branch{}
	for _, at := range p.located(ctx) {
		_, view := p.known(at.repository, at.branch)
		if due := view.due(at.worked, now); !due.IsZero() && !slices.ContainsFunc(by[at.repository], func(b branch) bool { return b.name == at.branch }) {
			by[at.repository] = append(by[at.repository], branch{at.branch, due})
		}
	}
	wait := time.Minute // Branches come and go without a word.
	for name, list := range by {
		r := p.repository(name)
		slices.SortFunc(list, func(a, b branch) int { return a.due.Compare(b.due) })
		p.mu.Lock()
		at := list[0].due
		if at.Before(r.next) {
			at = r.next
		}
		p.asked = slices.DeleteFunc(p.asked, func(t time.Time) bool { return now.Sub(t) >= time.Hour })
		if len(p.asked) >= pullsAnHour && at.Before(p.asked[0].Add(time.Hour)) {
			at = p.asked[0].Add(time.Hour)
		}
		if !at.After(now) {
			p.asked = append(p.asked, now)
		}
		p.mu.Unlock()
		if at.After(now) {
			wait = min(wait, at.Sub(now))
			continue
		}
		var branches []string
		for _, b := range list { // the others go along when their time is near
			if len(branches) < forge.MaxBranches && b.due.Before(now.Add(pullMoving)) {
				branches = append(branches, b.name)
			}
		}
		_ = p.read(ctx, name, branches, func() (func(), error) { return p.admission.enter(ctx) })
		wait = 0 // what is due next is known only now
	}
	return max(wait, time.Second)
}
