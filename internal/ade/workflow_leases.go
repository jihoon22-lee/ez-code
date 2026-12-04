package ade

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var errWorkspaceWriteReserved = errors.New("작업 경로에 실행 중이거나 확인이 필요한 쓰기 작업이 있습니다.")

func initWorkflowLeaseTables(tx *sql.Tx) error {
	_, err := tx.Exec(`CREATE TABLE IF NOT EXISTS workflow_write_leases(
 physical TEXT PRIMARY KEY, workflow TEXT NOT NULL, task TEXT NOT NULL UNIQUE,
 project TEXT NOT NULL, workspace TEXT NOT NULL);
 CREATE TABLE IF NOT EXISTS workflow_task_slots(task TEXT PRIMARY KEY,workflow TEXT NOT NULL)`)
	return err
}

func workspacePhysical(workspace Workspace) (string, error) {
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		return "", errWorkflowScope
	}
	defer root.Close()
	var stat unix.Stat_t
	if err := unix.Fstat(int(root.Fd()), &stat); err != nil {
		return "", errWorkflowScope
	}
	return fmt.Sprintf("%016x:%016x", stat.Dev, stat.Ino), nil
}

func (w *workflows) lockWorkspaceWrites(workspaces ...Workspace) (func(), []string, error) {
	keys := []string{}
	for _, workspace := range workspaces {
		key, err := workspacePhysical(workspace)
		if err != nil {
			return nil, nil, err
		}
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	for _, key := range keys {
		if w.writing[key] {
			return nil, nil, errWorkspaceWriteReserved
		}
	}
	for _, key := range keys {
		w.writing[key] = true
	}
	return func() {
		w.writeMu.Lock()
		for _, key := range keys {
			delete(w.writing, key)
		}
		w.writeMu.Unlock()
	}, keys, nil
}

func (w *workflows) admitWorkspaceWrite(ctx context.Context, workspace Workspace) (func(), error) {
	return w.admitWorkspaceWrites(ctx, workspace)
}

func (w *workflows) admitWorkspaceWrites(ctx context.Context, workspaces ...Workspace) (func(), error) {
	if w == nil {
		return func() {}, nil
	}
	release, keys, err := w.lockWorkspaceWrites(workspaces...)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		var exists int
		err := w.s.registry.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflow_write_leases WHERE physical=?)`, key).Scan(&exists)
		if err != nil || exists != 0 {
			release()
			return nil, errWorkspaceWriteReserved
		}
	}
	for _, ws := range workspaces {
		var exists int
		err := w.s.registry.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflow_write_leases WHERE workspace=?)`, ws.ID).Scan(&exists)
		if err != nil || exists != 0 {
			release()
			return nil, errWorkspaceWriteReserved
		}
	}
	if err := w.legacyWorkspaceWrite(ctx, workspaces, keys); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (w *workflows) legacyWorkspaceWrite(ctx context.Context, workspaces []Workspace, keys []string) error {
	rows, err := w.list(ctx, true)
	if err != nil {
		return errWorkspaceWriteReserved
	}
	for _, wf := range rows {
		if wf.Record.Parallel {
			continue
		}
		for _, task := range wf.Record.Tasks {
			if (task.Status != "running" && task.Status != "dispatching" && task.Status != "uncertain") && !(task.Status == "pending" && task.Stage == "prompt") {
				continue
			}
			for _, ws := range workspaces {
				if ws.ID == task.Destination.Workspace {
					return errWorkspaceWriteReserved
				}
			}
			key, err := workspacePhysical(Workspace{ID: task.Destination.Workspace, Directory: task.Destination.Directory})
			if err == nil && slices.Contains(keys, key) {
				return errWorkspaceWriteReserved
			}
		}
	}
	return nil
}

func (w *workflows) workspaceReserved(ctx context.Context, workspace Workspace) (bool, error) {
	if w == nil {
		return false, nil
	}
	key, err := workspacePhysical(workspace)
	if err != nil {
		return true, err
	}
	var exists int
	err = w.s.registry.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflow_write_leases WHERE physical=? OR workspace=?)`, key, workspace.ID).Scan(&exists)
	return exists != 0 || err != nil, err
}

func (w *workflows) workspaceWriteReady(ctx context.Context, workspace Workspace, exceptSession string) error {
	return w.workspaceWriteReadyFor(ctx, workspace, exceptSession, "")
}

// When dispatch already has a provider admission pin, keep it while checking
// other providers to avoid taking a second read lock behind a queued writer.
func (w *workflows) workspaceWriteReadyFor(ctx context.Context, workspace Workspace, exceptSession, pinnedProvider string) error {
	key, err := workspacePhysical(workspace)
	if err != nil {
		return err
	}
	s := w.s
	type workspaceScope struct {
		project   string
		workspace Workspace
	}
	var candidates []workspaceScope
	s.mu.Lock()
	for _, project := range s.projects {
		for _, candidate := range project.Workspaces {
			candidates = append(candidates, workspaceScope{project.ID, candidate})
		}
	}
	s.mu.Unlock()
	aliases := map[string]bool{}
	dirs := map[string]bool{}
	var own workspaceScope
	for _, candidate := range candidates {
		if candidate.workspace.ID == workspace.ID {
			own = candidate
		}
		if physical, err := workspacePhysical(candidate.workspace); err == nil && physical == key {
			aliases[candidate.workspace.ID] = true
			dirs[candidate.workspace.Directory] = true
		}
	}
	if own.project == "" || !aliases[workspace.ID] {
		return errWorkflowScope
	}
	s.mu.Lock()
	for submitted := range s.submitting {
		if session := s.sessions[submitted]; aliases[session.Workspace] && submitted != exceptSession {
			s.mu.Unlock()
			return errWorkspaceWriteReserved
		}
	}
	s.mu.Unlock()
	for _, terminal := range s.terminals.active() {
		if aliases[terminal.Workspace] {
			return errWorkspaceWriteReserved
		}
	}
	for candidate := range aliases {
		for _, scope := range candidates {
			if scope.workspace.ID == candidate && s.surfaces != nil && s.surfaces.hasPending(scope.project, candidate) {
				return errWorkspaceWriteReserved
			}
		}
	}
	for _, p := range s.providerList() {
		s.mu.Lock()
		control := s.controls[p.ID]
		stopped := control != nil && s.providers[p.ID] == p && control.lifecycle == "stopped" && p.pid == 0 && s.health[p.ID] == (Health{})
		s.mu.Unlock()
		if stopped {
			continue
		}
		scoped := p.inWorkspace(own.project, workspace)
		if p.ID != pinnedProvider {
			release := func() {}
			var err error
			scoped, release, err = w.provider(workflowStep{workflowStepRef: workflowStepRef{Workspace: workspace.ID, Provider: p.ID}, Project: own.project, Directory: workspace.Directory})
			if err != nil {
				return errWorkspaceWriteReserved
			}
			defer release()
		}
		if err := workflowNativeIdle(ctx, scoped, dirs, exceptSession); err != nil {
			return err
		}
	}
	return nil
}

func workflowNativeIdle(ctx context.Context, p *Provider, directories map[string]bool, exceptSession string) error {
	active, err := p.activity(ctx)
	if err != nil {
		return errWorkspaceWriteReserved
	}
	pending, err := p.attentionRequests(ctx)
	if err != nil {
		return errWorkspaceWriteReserved
	}
	busy := map[string]bool{}
	for id, status := range active {
		if executing(status) && p.ID+"~"+id != exceptSession {
			busy[id] = true
		}
	}
	for _, request := range pending {
		busy[request.Native] = true
	}
	known := map[string]bool{}
	for directory := range directories {
		scoped := p.inWorkspace(p.projectID, Workspace{ID: p.workspaceID, Directory: directory})
		items, err := scoped.list(ctx)
		if err != nil || len(items) > 512 {
			return errWorkspaceWriteReserved
		}
		for _, item := range items {
			row := object(item)
			id, dir := str(row["id"]), p.sessionDirectory(row)
			if dir == "" {
				return errWorkspaceWriteReserved
			}
			if busy[id] && directories[dir] {
				return errWorkspaceWriteReserved
			}
			known[id] = true
			if p.v2() && directories[dir] {
				if err := workflowV2SessionIdle(ctx, scoped, id); err != nil {
					return err
				}
			}
		}
	}
	for id := range busy {
		if known[id] {
			continue
		}
		raw, err := p.call(ctx, http.MethodGet, p.sessionPath(id), nil)
		row := object(p.unwrap(raw))
		dir := p.sessionDirectory(row)
		if err != nil || row["id"] != id || strings.TrimSpace(dir) == "" || directories[dir] {
			return errWorkspaceWriteReserved
		}
	}
	return nil
}

func workflowV2SessionIdle(ctx context.Context, p *Provider, id string) error {
	jobs, err := p.executionJobs(ctx, id)
	if err != nil || (jobs == nil && !p.managed225JobsIdle(ctx, id)) {
		return errWorkspaceWriteReserved
	}
	for _, event := range jobs {
		info := object(object(event["data"])["info"])
		if info["status"] == "running" {
			return errWorkspaceWriteReserved
		}
	}
	v, err := p.call(ctx, http.MethodGet, p.sessionPath(id)+"/inbox", nil)
	queued, ok := p.unwrap(v).([]any)
	if err != nil || !ok || len(queued) != 0 {
		return errWorkspaceWriteReserved
	}
	return nil
}

func (w *workflows) reserveTaskWrite(ctx context.Context, wf *workflowStored, i int, p *Provider) (func(), bool, error) {
	t := wf.Record.Tasks[i]
	workspace := Workspace{ID: t.Destination.Workspace, Directory: t.Destination.Directory}
	release, keys, err := w.lockWorkspaceWrites(workspace)
	if err != nil {
		return nil, false, err
	}
	hold := false
	defer func() {
		if !hold {
			release()
		}
	}()
	var task string
	err = w.s.registry.db.QueryRowContext(ctx, `SELECT task FROM workflow_write_leases WHERE physical=?`, keys[0]).Scan(&task)
	if err == nil {
		if task != t.ID {
			return nil, false, errWorkspaceWriteReserved
		}
		hold = true
		return release, false, nil
	}
	if err != sql.ErrNoRows {
		return nil, false, err
	}
	if t.Status == "pending" && t.Stage == "create" {
		if err := w.legacyWorkspaceWrite(ctx, []Workspace{workspace}, keys); err != nil {
			return nil, false, err
		}
	}
	if err = w.workspaceWriteReadyFor(ctx, workspace, "", p.ID); err != nil {
		return nil, false, err
	}
	res, err := w.s.registry.db.ExecContext(ctx, `INSERT OR IGNORE INTO workflow_write_leases(physical,workflow,task,project,workspace)
 SELECT ?,?,?,?,? WHERE (SELECT COUNT(*) FROM workflow_write_leases)<4`, keys[0], wf.Record.ID, t.ID, t.Destination.Project, workspace.ID)
	if err != nil {
		return nil, false, err
	}
	if count, _ := res.RowsAffected(); count != 1 {
		return nil, false, errWorkspaceWriteReserved
	}
	hold = true
	return release, true, nil
}

// Called only when no durable dispatch intent or Native request was started
// by this attempt. The caller still holds the workspace gate for a write.
func (w *workflows) releaseUndeliveredReservations(parent context.Context, workflow, task string, slot, write bool) {
	if !slot && !write {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 3*time.Second)
	defer cancel()
	if write {
		_, _ = w.s.registry.db.ExecContext(ctx, "DELETE FROM workflow_write_leases WHERE workflow=? AND task=?", workflow, task)
	}
	if slot {
		w.releaseTaskSlot(ctx, workflow, task)
	}
}

func (w *workflows) releaseCompletedWrites(ctx context.Context) {
	rows, err := w.s.registry.db.QueryContext(ctx, `SELECT physical,workflow,task,project,workspace FROM workflow_write_leases LIMIT 5`)
	if err != nil {
		return
	}
	type writeLease struct{ physical, workflow, task, project, workspace string }
	var leases []writeLease
	for rows.Next() {
		var lease writeLease
		if rows.Scan(&lease.physical, &lease.workflow, &lease.task, &lease.project, &lease.workspace) != nil {
			rows.Close()
			return
		}
		leases = append(leases, lease)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return
	}
	for _, lease := range leases {
		wf, err := w.load(ctx, lease.workflow)
		if err != nil {
			continue
		}
		i := workflowTaskIndex(wf, lease.task)
		if i < 0 || !workflowTaskSettled(wf.Record.Tasks[i].Status) {
			continue
		}
		destination := wf.Record.Tasks[i].Destination
		if destination.Project != lease.project || destination.Workspace != lease.workspace {
			continue
		}
		// Reclaim may already have detached a different task's workspace. This
		// lease owns one physical workspace and can be settled independently.
		lock := w.s.projectLock(lease.project)
		if lock == nil || !lock.TryRLock() {
			continue
		}
		w.s.mu.Lock()
		workspace, registered := w.s.projects[lease.project].workspace(lease.workspace)
		w.s.mu.Unlock()
		if !registered || workspace.Directory != destination.Directory {
			lock.RUnlock()
			continue
		}
		gate, keys, err := w.lockWorkspaceWrites(workspace)
		if err == nil {
			probe, finish := context.WithTimeout(ctx, 8*time.Second)
			if keys[0] == lease.physical && w.workspaceWriteReady(probe, workspace, "") == nil {
				_, _ = w.s.registry.db.ExecContext(probe, `DELETE FROM workflow_write_leases WHERE physical=? AND task=?`, lease.physical, lease.task)
			}
			finish()
			gate()
		}
		lock.RUnlock()
	}
}

func (w *workflows) reserveTaskSlot(ctx context.Context, workflow, task string) (bool, error) {
	var exists int
	err := w.s.registry.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM workflow_task_slots WHERE task=? AND workflow=?)`, task, workflow).Scan(&exists)
	if err != nil || exists != 0 {
		return false, err
	}
	claim, err := w.s.registry.db.ExecContext(ctx, `INSERT OR IGNORE INTO workflow_task_slots(task,workflow)
 SELECT ?,? WHERE (SELECT COUNT(*) FROM workflow_task_slots)<4`, task, workflow)
	if err != nil {
		return false, err
	}
	if count, _ := claim.RowsAffected(); count != 1 {
		return false, errWorkflowLimit
	}
	return true, nil
}

func (w *workflows) releaseTaskSlot(ctx context.Context, workflow, task string) {
	_, _ = w.s.registry.db.ExecContext(ctx, `DELETE FROM workflow_task_slots WHERE task=? AND workflow=?`, task, workflow)
}
func (w *workflows) releaseCompletedSlots(ctx context.Context) {
	rows, err := w.s.registry.db.QueryContext(ctx, `SELECT workflow_task_slots.workflow,workflow_task_slots.task,COALESCE(workflows.payload,'')
 FROM workflow_task_slots LEFT JOIN workflows ON workflow_task_slots.workflow=workflows.id`)
	if err != nil {
		return
	}
	var expired [][2]string
	for rows.Next() {
		var workflow, task string
		var payload []byte
		if rows.Scan(&workflow, &task, &payload) != nil {
			rows.Close()
			return
		}
		if len(payload) == 0 {
			expired = append(expired, [2]string{workflow, task})
			continue
		}
		var wf workflowStored
		if json.Unmarshal(payload, &wf) != nil {
			continue
		}
		i := workflowTaskIndex(wf, task)
		if i >= 0 && workflowTaskSettled(wf.Record.Tasks[i].Status) {
			expired = append(expired, [2]string{workflow, task})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return
	}
	for _, key := range expired {
		w.releaseTaskSlot(ctx, key[0], key[1])
	}
}
