package ade

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// removalAskLimit is for one Provider to say what goes on in one Workspace.
// Changed in tests.
var removalAskLimit = 20 * time.Second

// removal looks at everything there is in the Workspaces that go. It changes
// nothing and stops at nothing: one Provider that does not answer hides none of
// the rest. With deciding, no Provider that was asked can be stopped or started
// until release is called.
func (s *State) removal(ctx context.Context, project Project, target string, deciding bool) (found projectRemoval, release func()) {
	look := removalLook{s: s, project: project, target: target, workspaces: project.leaving(target), busy: map[string]*busySession{}, asked: map[string]bool{}}
	release = look.providers(ctx, deciding)
	look.sessions()
	look.worktrees(ctx)
	look.waiting(ctx)
	return look.found(), release
}

// removalLook collects what removal finds.
type removalLook struct {
	s          *State
	project    Project
	target     string
	workspaces []Workspace

	busy   map[string]*busySession // by key
	asked  map[string]bool         // what a Provider answered about, as Provider~Workspace
	blocks []removalBlock
	clears []removalClear
	grants int
}

// busySession is a session that is at something, with what its agents are at:
// that is shown in it.
type busySession struct {
	title                            string
	runs                             bool
	commands, permissions, questions int
	other                            []string
}

func (b *busySession) reason() string {
	var reasons []string
	if b.runs {
		reasons = append(reasons, "실행 중")
	}
	for _, part := range []struct {
		n    int
		text string
	}{{b.commands, "명령 %d개 실행 중"}, {b.permissions, "승인 요청 %d개"}, {b.questions, "질문 %d개"}} {
		if part.n > 0 {
			reasons = append(reasons, fmt.Sprintf(part.text, part.n))
		}
	}
	return strings.Join(append(reasons, b.other...), " · ")
}

// at is the session that row works for. Callers hold State.mu.
func (l *removalLook) at(row Session) *busySession {
	key := l.s.rootSessionLocked(row)
	if l.busy[key] == nil {
		l.busy[key] = &busySession{title: cmp.Or(l.s.sessions[key].Title, row.Title)}
	}
	return l.busy[key]
}

func (b *busySession) also(reason string) {
	if !slices.Contains(b.other, reason) {
		b.other = append(b.other, reason)
	}
}

// here reports whether something of a Project and a Workspace goes.
func (l *removalLook) here(project, workspace string) bool {
	return project == l.project.ID && (l.target == "" || workspace == l.target)
}

// unknown says that nobody can tell what a Provider does.
func (l *removalLook) unknown(p *Provider, reason string) {
	l.blocks = append(l.blocks, removalBlock{Kind: "provider", Title: p.Name, Provider: p.ID, Reason: reason})
}

// providers has every Provider that runs say what it does in the Workspaces,
// all of them at the same time, and looks itself at what the others left.
func (l *removalLook) providers(ctx context.Context, deciding bool) (release func()) {
	s := l.s
	var held []func()
	var ended []*Provider
	running := map[string]bool{} // by profile
	var answers []*providerActivity
	var asking sync.WaitGroup
	for _, p := range s.providerList() {
		if c := s.control(p.ID); c != nil {
			if !c.admission.TryRLock() {
				running[p.Profile] = true
				l.unknown(p, "시작하거나 멈추는 중입니다.")
				continue
			}
			unlock := c.admission.RUnlocker()
			s.mu.Lock()
			current := s.providers[p.ID]
			over := c.ended()
			ready := c.lifecycle == "running" && current != nil && current.epoch == p.epoch && s.health[p.ID].API
			s.mu.Unlock()
			if deciding {
				held = append(held, unlock)
			} else {
				unlock() // Whoever wants to stop it need not wait for its answer.
			}
			if over {
				ended = append(ended, p)
				continue
			}
			running[p.Profile] = true
			if !ready {
				l.unknown(p, errActivityUnknown.Error())
				continue
			}
		}
		answer := &providerActivity{provider: p, work: map[string]map[string]nativeWork{}}
		answers = append(answers, answer)
		asking.Go(func() { answer.ask(ctx, s, l.project.ID, l.workspaces) })
	}
	for _, p := range ended {
		// Two registrations of one agent can share a profile, and then nothing
		// tells their processes apart. The one that runs answers for itself.
		if !running[p.Profile] {
			l.leftBy(p)
		}
	}
	asking.Wait()
	l.take(answers)
	return func() {
		for _, release := range held {
			release()
		}
	}
}

// ended reports whether no process of a Provider is left: it was stopped, or
// failed and is not started again. Callers hold its admission and State.mu.
func (c *providerControl) ended() bool {
	if c.autoRestart || c.lifecycle != "stopped" && c.lifecycle != "failed" {
		return false
	}
	select {
	case <-c.done: // closed once the process was reaped
		return true
	default:
		return c.done == nil // none since the Daemon started (see nativeRecords)
	}
}

// leftBy looks for commands that run on after the end of the Provider whose agent
// started them. Nobody can be asked about them any more.
func (l *removalLook) leftBy(p *Provider) {
	carriers, err := profileCarriers(p.Profile)
	if err != nil {
		l.unknown(p, errActivityUnknown.Error())
		return
	}
	if len(carriers) > 0 && nativeRecordsOf(l.s.lifetime).lost() {
		l.unknown(p, fmt.Sprintf("이전에 실행한 프로세스가 끝났는지 확인하지 못했습니다 (PID %s).", strings.Trim(fmt.Sprint(carriers), "[]")))
		return
	}
	for _, command := range commandsAmong(carriers, l.workspaces) {
		l.blocks = append(l.blocks, removalBlock{Kind: "command", Title: clippedText(command.line, 60), Provider: p.ID,
			Reason: fmt.Sprintf("에이전트가 끝난 뒤에도 실행 중입니다 (PID %d).", command.pid)})
	}
}

// providerActivity is what one Provider said of the Workspaces of a Project.
type providerActivity struct {
	provider *Provider
	work     map[string]map[string]nativeWork // by Workspace and Native session
	shells   []runningShell
	blocks   []removalBlock
}

func (a *providerActivity) ask(ctx context.Context, s *State, project string, workspaces []Workspace) {
	p := a.provider
	for _, ws := range workspaces {
		scope := p.inWorkspace(project, ws)
		if err := scope.untrusted(); heldAbove(err) {
			// The Project had the answer, so the Provider may run something
			// there, and it cannot be asked now.
			if len(a.blocks) == 0 {
				a.blocks = append(a.blocks, removalBlock{Kind: "trust", Title: p.Name, Provider: p.ID, Workspace: ws.ID, Reason: trustSentence(err)})
			}
			continue
		} else if err != nil {
			continue // Nothing of it runs there (see configTrust), whatever an old row says.
		}
		if err := a.askAbout(ctx, s, scope); err != nil {
			reason := errActivityUnknown
			if err == errUnplacedRequest || err == errUnlinkedSession {
				reason = err
			}
			a.blocks = append(a.blocks, removalBlock{Kind: "provider", Title: p.Name, Provider: p.ID, Reason: reason.Error()})
			return // The next Workspace would only take as long again.
		}
	}
}

func (a *providerActivity) askAbout(ctx context.Context, s *State, scope *Provider) error {
	ctx, cancel := context.WithTimeout(ctx, removalAskLimit)
	defer cancel()
	work, err := s.sessionsAtWork(ctx, scope)
	if err != nil {
		return err
	}
	// A tool moved to the background runs on after its session's run.
	var running []obj
	if scope.supportsSessionControls() {
		if running, err = scope.runningShells(ctx); err != nil {
			return err
		}
	}
	a.work[scope.workspaceID] = work
	for _, info := range running {
		a.shells = append(a.shells, runningShell{scope.ID, str(info["id"]), shellSession(info), str(info["command"]), str(info["cwd"])})
	}
	return nil
}

// take sorts what the Providers said by whose it is. A Native instance can list
// the commands of sibling worktrees or of other folders: only the ones of these
// Workspaces count.
func (l *removalLook) take(answers []*providerActivity) {
	l.s.mu.Lock()
	defer l.s.mu.Unlock()
	seen := map[string]bool{}
	for _, answer := range answers {
		l.blocks = append(l.blocks, answer.blocks...)
		id := answer.provider.ID
		for workspace, sessions := range answer.work {
			l.asked[id+"~"+workspace] = true
			for native, work := range sessions {
				key := id + "~" + native
				row, listed := l.s.sessions[key]
				if !listed {
					row = Session{Key: key, Provider: id, Native: native, ParentNative: work.parent, Title: work.title}
				}
				busy := l.at(row)
				busy.runs = busy.runs || work.running
				busy.permissions += work.waits.Permissions
				busy.questions += work.waits.Questions
			}
		}
		for _, shell := range answer.shells {
			if seen[shell.provider+"~"+shell.id] {
				continue
			}
			seen[shell.provider+"~"+shell.id] = true
			row, known := l.s.sessions[shell.provider+"~"+shell.session]
			switch {
			case shell.session != "" && known:
				if l.here(row.Project, row.Workspace) {
					l.at(row).commands++
				}
			case insideWorkspaces(shell.cwd, l.workspaces):
				l.blocks = append(l.blocks, removalBlock{Kind: "command", Title: clippedText(shell.command, 60), Provider: shell.provider, Reason: "명령 실행 중"})
			}
		}
	}
}

// sessions adds what only the Daemon knows of them: a message on its way, a form
// and a transfer that wait for the user.
func (l *removalLook) sessions() {
	s := l.s
	var waiting []string
	for _, ws := range l.workspaces {
		waiting = append(waiting, s.surfaces.waiting(l.project.ID, ws.ID)...)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, key := range waiting {
		row := s.sessions[key]
		row.Key = key
		l.at(row).also("화면 입력을 기다림")
	}
	for key := range s.submitting {
		if row := s.sessions[key]; l.here(row.Project, row.Workspace) {
			l.at(row).runs = true
		}
	}
	for _, item := range s.transfers.pending("") {
		row := s.sessions[item.Session]
		if l.here(row.Project, row.Workspace) || slices.ContainsFunc(item.Items, func(part transferPart) bool { return l.here(part.Target, part.SourceWorkspace) }) {
			row.Key = item.Session
			l.at(row).also("다른 프로젝트로 보낼 내용의 승인을 기다림")
		}
	}
}

// worktrees finds those ez-code made from or as one of the Workspaces: they are
// reclaimed first, which looks at the work in them.
func (l *removalLook) worktrees(ctx context.Context) {
	rows, err := l.s.registry.db.QueryContext(ctx, "SELECT "+managedColumns+" FROM managed_worktrees WHERE project=? AND status NOT IN ('removed','archived') ORDER BY rowid", l.project.ID)
	if err != nil {
		l.unread("Worktree")
		return
	}
	items, err := scanManaged(rows)
	if err != nil {
		l.unread("Worktree")
		return
	}
	for _, item := range items {
		if !l.here(item.Project, item.Source) && !l.here(item.Project, item.Workspace) || abandonedReservation(item) {
			continue
		}
		branch := cmp.Or(checkedOutBranch(ctx, Workspace{Directory: item.Directory}), item.CreatedBranch, item.ID)
		l.blocks = append(l.blocks, removalBlock{Kind: "worktree", Title: branch, Workspace: item.Workspace, Reason: "정리하지 않은 Worktree"})
	}
}

// waiting finds what goes with the registration.
func (l *removalLook) waiting(ctx context.Context) {
	db := l.s.registry.db
	where := " WHERE project=? AND (?='' OR workspace=?) "
	args := []any{l.project.ID, l.target, l.target}
	err := eachRow(ctx, db, "SELECT id,workspace,CASE title WHEN '' THEN text ELSE title END FROM prompt_schedules"+where+"ORDER BY created,id", args, func(scan func(...any) error) error {
		var id, workspace, title string
		if err := scan(&id, &workspace, &title); err != nil {
			return err
		}
		l.clears = append(l.clears, removalClear{ID: "schedule:" + id, Kind: "schedule", Title: clippedText(title, 120), Workspace: workspace})
		return nil
	})
	if err != nil {
		l.unread("예약")
	}
	if err := l.messages(ctx, where, args); err != nil {
		l.unread("대기 중인 메시지")
	}
	for _, ws := range l.workspaces {
		for _, view := range l.s.terminals.active(ws.ID) {
			l.clears = append(l.clears, removalClear{ID: "terminal:" + view.ID, Kind: "terminal", Title: view.Cwd, Workspace: ws.ID})
		}
	}
	runs, err := l.s.commands.active(ctx, l.project.ID, l.target)
	if err != nil {
		l.unread("실행 중인 명령")
	}
	for _, run := range runs {
		l.clears = append(l.clears, removalClear{ID: "run:" + run.ID, Kind: "run", Title: run.Name, Workspace: run.Workspace})
	}
	if l.grants, err = l.s.grantsAbout(ctx, l.project.ID, l.target); err != nil {
		l.unread("허락")
	}
}

// messages lists those that wait to be sent. Ones that nobody can send or see any
// more go without a word: their session is proven to be gone, or is in a store
// its Provider no longer uses.
func (l *removalLook) messages(ctx context.Context, where string, args []any) error {
	type message struct{ id, session, workspace, text, state string }
	var all []message
	err := eachRow(ctx, l.s.registry.db, "SELECT id,session,workspace,text,state FROM prompt_queue"+where+"ORDER BY position,id", args, func(scan func(...any) error) error {
		var m message
		if err := scan(&m.id, &m.session, &m.workspace, &m.text, &m.state); err != nil {
			return err
		}
		all = append(all, m)
		return nil
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, removalAskLimit)
	defer cancel()
	gone := map[[2]string]bool{}
	for _, m := range all {
		l.s.mu.Lock()
		key, active := l.s.activeKey(m.session)
		row, listed := l.s.sessions[key]
		l.s.mu.Unlock()
		if !active {
			continue
		}
		owner := [2]string{key, m.workspace}
		if _, known := gone[owner]; !known {
			gone[owner] = l.s.queueOwnerGone(ctx, key, l.project.ID, m.workspace)
		}
		switch {
		case gone[owner]:
		case (m.state == "sending" || m.state == "checking") && listed && l.asked[row.Provider+"~"+row.Workspace]:
			// It may have arrived. The session shows which, and the message can be
			// taken back there. Without the session or an answer of its Provider
			// nothing can come of it any more.
			l.s.mu.Lock()
			l.at(row).also("보낸 메시지가 도착했는지 확인하는 중")
			l.s.mu.Unlock()
		default:
			l.clears = append(l.clears, removalClear{ID: "prompt:" + m.id, Kind: "prompt", Title: clippedText(m.text, 120), Workspace: m.workspace})
		}
	}
	return nil
}

func (l *removalLook) unread(what string) {
	l.blocks = append(l.blocks, removalBlock{Kind: "unread", Title: what, Reason: "읽지 못했습니다."})
}

func eachRow(ctx context.Context, db *sql.DB, query string, args []any, row func(scan func(...any) error) error) error {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows.Scan); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (l *removalLook) found() projectRemoval {
	for key, busy := range l.busy {
		l.blocks = append(l.blocks, removalBlock{Kind: "session", Title: busy.title, Session: key, Reason: busy.reason()})
	}
	slices.SortFunc(l.blocks, func(a, b removalBlock) int {
		return cmp.Or(cmp.Compare(slices.Index(removalKinds, a.Kind), slices.Index(removalKinds, b.Kind)),
			cmp.Compare(a.Title, b.Title), cmp.Compare(a.Session+a.Provider, b.Session+b.Provider))
	})
	found := projectRemoval{Blocks: l.blocks, Clears: l.clears, Grants: l.grants}
	if found.Blocks == nil {
		found.Blocks = []removalBlock{}
	}
	if found.Clears == nil {
		found.Clears = []removalClear{}
	}
	return found
}
