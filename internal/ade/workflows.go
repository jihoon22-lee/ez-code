package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"
)

var errWorkflowScope = errors.New("등록된 Workflow 범위를 확인할 수 없습니다.")
var errWorkflowConflict = errors.New("Workflow 요청이 만료되었거나 이미 처리되었습니다.")
var errWorkflowLimit = errors.New("진행 중인 Workflow 한도를 초과했습니다.")

type workflowSession struct {
	Session   string `json:"session"`
	Project   string `json:"project"`
	Workspace string `json:"workspace"`
	Provider  string `json:"provider"`
	Title     string `json:"title"`
}

func workflowSessionOf(s Session) workflowSession {
	return workflowSession{s.Key, s.Project, s.Workspace, s.Provider, s.Title}
}

type workflowFileRef struct {
	Workspace string `json:"workspace"`
	Path      string `json:"path"`
}
type workflowFile struct {
	workflowFileRef
	Project string `json:"project"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Text    string `json:"text"`
}
type workflowStepRef struct {
	Workspace string `json:"workspace"`
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	Agent     string `json:"agent"`
}
type workflowStep struct {
	workflowStepRef
	Key                    string                     `json:"key,omitempty"`
	Mode                   string                     `json:"mode,omitempty"`
	After                  []string                   `json:"after,omitempty"`
	DelegateAliases        []workflowDelegationTarget `json:"delegates,omitempty"`
	Index                  int                        `json:"index"`
	Project                string                     `json:"project"`
	Directory              string                     `json:"directory"`
	CrossProject           bool                       `json:"crossProject"`
	UsesPreviousResult     bool                       `json:"usesPreviousResult"`
	ReturnRequiresApproval bool                       `json:"returnRequiresApproval"`
}
type workflowScope struct {
	Source  workflowSession `json:"source"`
	Goal    string          `json:"goal"`
	Summary string          `json:"summary"`
	Files   []workflowFile  `json:"files"`
	Steps   []workflowStep  `json:"steps"`
}
type workflowTask struct {
	ID             string       `json:"id"`
	Index          int          `json:"index"`
	Destination    workflowStep `json:"destination"`
	Session        string       `json:"session,omitempty"`
	Status         string       `json:"status"`
	Stage          string       `json:"stage,omitempty"`
	Evidence       string       `json:"evidence,omitempty"`
	Result         *Message     `json:"result,omitempty"`
	Truncated      bool         `json:"truncated,omitempty"`
	ReturnRequired bool         `json:"returnRequired,omitempty"`
	Returned       bool         `json:"returned,omitempty"`
}
type workflowRecord struct {
	Proposals []workflowProposalView `json:"proposals,omitempty"`
	Parallel  bool                   `json:"parallel,omitempty"`
	Composed  []workflowComposed     `json:"composed,omitempty"`
	ID        string                 `json:"id"`
	Source    workflowSession        `json:"source"`
	Goal      string                 `json:"goal"`
	Status    string                 `json:"status"`
	Created   int64                  `json:"created"`
	Updated   int64                  `json:"updated"`
	Tasks     []workflowTask         `json:"tasks"`
}
type workflowTaskState struct {
	Input              *workflowScope
	Revision           int64
	Spec               nativeHandoffSpec
	Target             nativeHandoffTarget
	Accepted           bool
	CancelSent         bool
	CancelAcknowledged bool
	QueuedAtCancel     bool
}
type workflowStored struct {
	Delegations        []workflowDelegation
	Offers             []workflowDelegationTarget
	DelegationBindings map[string]string
	Record             workflowRecord
	Scope              workflowScope
	Bindings           []string
	States             []workflowTaskState
	Cancel             bool
	Version            int64
}
type workflowReturnScope struct {
	Source      workflowSession `json:"source"`
	Destination workflowSession `json:"destination"`
	Result      *Message        `json:"result"`
	Truncated   bool            `json:"truncated"`
}
type workflowOffer struct {
	workflowStored
	Return  *workflowReturnScope
	ID      string
	Task    string
	Expires int64
	Cross   bool
}
type workflows struct {
	writeMu sync.Mutex
	writing map[string]bool
	s       *State
	mu      sync.Mutex
	offers  map[string]workflowOffer
	wake    chan struct{}
}

func newWorkflows(s *State) *workflows {
	return &workflows{s: s, writing: map[string]bool{}, offers: map[string]workflowOffer{}, wake: make(chan struct{}, 1)}
}
func initWorkflowTables(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS workflows(id TEXT PRIMARY KEY, status TEXT NOT NULL, updated INTEGER NOT NULL, version INTEGER NOT NULL, payload BLOB NOT NULL);
 CREATE INDEX IF NOT EXISTS workflow_status ON workflows(status,updated);
 CREATE TABLE IF NOT EXISTS workflow_workspaces(workflow TEXT NOT NULL REFERENCES workflows(id) ON DELETE CASCADE,project TEXT NOT NULL,workspace TEXT NOT NULL, PRIMARY KEY(workflow,project,workspace));
 CREATE INDEX IF NOT EXISTS workflow_workspace_scope ON workflow_workspaces(project,workspace)`)
	if err != nil {
		return err
	}
	return initWorkflowLeaseTables(tx)
}

const workflowActiveSQL = "('pending','running','uncertain','review','cancel_requested')"

func (w *workflows) active(project, workspace string) bool {
	if w == nil {
		return false
	}
	var found int
	err := w.s.registry.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM workflow_workspaces a JOIN workflows b ON b.id=a.workflow WHERE a.project=? AND (?='' OR a.workspace=?) AND b.status IN `+workflowActiveSQL+`)`, project, workspace, workspace).Scan(&found)
	if err != nil || found != 0 {
		return true
	}
	err = w.s.registry.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM workflow_write_leases WHERE project=? AND (?='' OR workspace=?))`, project, workspace, workspace).Scan(&found)
	return err != nil || found != 0
}
func (wf workflowStored) scopes() map[string]string {
	scopes := map[string]string{wf.Scope.Source.Workspace: wf.Scope.Source.Project}
	for _, f := range wf.Scope.Files {
		scopes[f.Workspace] = f.Project
	}
	for _, a := range wf.Offers {
		scopes[a.Destination.Workspace] = a.Destination.Project
	}
	for _, d := range wf.Scope.Steps {
		scopes[d.Workspace] = d.Project
	}
	return scopes
}
func (w *workflows) lock(wf workflowStored) (func(), error) {
	scopes := wf.scopes()
	projects := []string{}
	for _, id := range scopes {
		if !slices.Contains(projects, id) {
			projects = append(projects, id)
		}
	}
	slices.Sort(projects)
	unlocks := []func(){}
	done := func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}
	for _, id := range projects {
		l := w.s.projectLock(id)
		if l == nil || !l.TryRLock() {
			done()
			return nil, errWorkflowScope
		}
		unlocks = append(unlocks, l.RUnlock)
	}
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	for workspace, project := range scopes {
		if _, ok := w.s.projects[project].workspace(workspace); !ok {
			done()
			return nil, errWorkflowScope
		}
	}
	return done, nil
}
func (w *workflows) provider(d workflowStep) (*Provider, func(), error) {
	s := w.s
	s.mu.Lock()
	c := s.controls[d.Provider]
	s.mu.Unlock()
	unlock := func() {}
	if c != nil {
		if !c.admission.TryRLock() {
			return nil, unlock, errWorkflowScope
		}
		unlock = c.admission.RUnlock
	}
	s.mu.Lock()
	p := s.providers[d.Provider]
	ready := s.health[d.Provider].API && (c == nil || c.lifecycle == "running")
	dir, ok := s.projects[d.Project].workspace(d.Workspace)
	s.mu.Unlock()
	if p == nil || !ready || !ok || dir.Directory != d.Directory {
		unlock()
		return nil, func() {}, errWorkflowScope
	}
	return p.inWorkspace(d.Project, dir), unlock, nil
}
func (w *workflows) load(ctx context.Context, id string) (workflowStored, error) {
	var wf workflowStored
	var body []byte
	var version int64
	err := w.s.registry.db.QueryRowContext(ctx, "SELECT payload,version FROM workflows WHERE id=?", id).Scan(&body, &version)
	if err == nil {
		err = json.Unmarshal(body, &wf)
		wf.Version = version
	}
	return wf, err
}
func (w *workflows) update(ctx context.Context, wf *workflowStored) error {
	wf.Record.Updated = time.Now().UnixMilli()
	data, err := json.Marshal(wf)
	if err != nil {
		return err
	}
	result, err := w.s.registry.db.ExecContext(ctx, "UPDATE workflows SET payload=?,status=?,updated=?,version=version+1 WHERE id=? AND version=? AND (status IN "+workflowActiveSQL+" OR ? NOT IN "+workflowActiveSQL+" OR (SELECT COUNT(*) FROM workflows WHERE status IN "+workflowActiveSQL+")<16)", data, wf.Record.Status, wf.Record.Updated, wf.Record.ID, wf.Version, wf.Record.Status)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return errWorkflowConflict
	}
	wf.Version++
	w.changed(wf.Record)
	return nil
}
func (w *workflows) changed(row workflowRecord) {
	w.s.mu.Lock()
	w.s.emit(row.Source.Session, "workflow", obj{"id": row.ID, "source": row.Source.Session})
	for _, task := range row.Tasks {
		if task.Session != "" {
			w.s.emit(task.Session, "workflow", obj{"id": row.ID, "source": row.Source.Session, "session": task.Session})
		}
	}
	w.s.mu.Unlock()
}
func (w *workflows) notify() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}
func (w *workflows) insert(ctx context.Context, wf workflowStored) error {
	tx, err := w.s.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM workflows WHERE status IN "+workflowActiveSQL).Scan(&count); err != nil {
		return err
	}
	if count >= 16 {
		return errWorkflowLimit
	}
	data, err := json.Marshal(wf)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO workflows(id,status,updated,version,payload) VALUES(?,?,?,0,?)", wf.Record.ID, wf.Record.Status, wf.Record.Updated, data); err != nil {
		return err
	}
	for workspace, project := range wf.scopes() {
		if _, err = tx.ExecContext(ctx, "INSERT INTO workflow_workspaces(workflow,project,workspace) VALUES(?,?,?)", wf.Record.ID, project, workspace); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM workflow_workspaces WHERE workflow IN (SELECT id FROM workflows WHERE id NOT IN (SELECT workflow FROM workflow_write_leases) AND status NOT IN "+workflowActiveSQL+" ORDER BY updated DESC,id DESC LIMIT -1 OFFSET 100)"); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM workflows WHERE status NOT IN "+workflowActiveSQL+" AND id NOT IN (SELECT workflow FROM workflow_workspaces) AND id NOT IN (SELECT workflow FROM workflow_write_leases)"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	w.changed(wf.Record)
	w.notify()
	return nil
}
func (w *workflows) list(ctx context.Context, active bool) ([]workflowStored, error) {
	query := "SELECT payload,version FROM workflows ORDER BY updated DESC,id LIMIT 116"
	if active {
		query = "SELECT payload,version FROM workflows WHERE status IN " + workflowActiveSQL + " ORDER BY updated,id LIMIT 16"
	}
	rows, err := w.s.registry.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := []workflowStored{}
	for rows.Next() {
		var wf workflowStored
		var data []byte
		var version int64
		if err := rows.Scan(&data, &version); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &wf); err != nil {
			return nil, err
		}
		wf.Version = version
		results = append(results, wf)
	}
	return results, rows.Err()
}
func (wf workflowStored) view(session string) workflowRecord {
	row := wf.Record
	row.Tasks = slices.Clone(row.Tasks)
	for i := range row.Tasks {
		if task := &row.Tasks[i]; task.ReturnRequired && !task.Returned && (session == "" || session != task.Session) {
			task.Result = nil
		}
	}
	row.Composed = wf.composed(row)
	row.Proposals = wf.proposalViews()
	return row
}
