package ade

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
)

const workflowDAGLimit = 8
const workflowDAGDepth = 4
const workflowParallel = 4

type workflowNode struct {
	workflowStepRef
	Key       string                     `json:"key"`
	Mode      string                     `json:"mode"`
	After     []string                   `json:"after"`
	Delegates []workflowDelegationTarget `json:"delegates"`
}
type workflowComposed struct {
	Task      string   `json:"task"`
	Key       string   `json:"key"`
	Status    string   `json:"status"`
	Result    *Message `json:"result,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

func workflowNodeKey(key string) bool {
	if key == "" || len(key) > 24 {
		return false
	}
	for i, ch := range key {
		if ch >= 'a' && ch <= 'z' || i > 0 && (ch >= '0' && ch <= '9' || ch == '-') {
			continue
		}
		return false
	}
	return true
}
func validateWorkflowDAG(dag []workflowNode) error {
	if len(dag) < 1 || len(dag) > workflowDAGLimit {
		return errWorkflowInput
	}
	nodes := map[string]workflowNode{}
	for _, node := range dag {
		if _, exists := nodes[node.Key]; exists || !workflowNodeKey(node.Key) || node.Mode != "write" && node.Mode != "review" || len(node.After) >= workflowDAGLimit || len(node.Delegates) > 2 || len(node.Delegates) > 0 && node.Mode != "review" {
			return errWorkflowInput
		}
		seen := map[string]bool{}
		for _, alias := range node.Delegates {
			if !workflowNodeKey(alias.Alias) || seen[alias.Alias] {
				return errWorkflowInput
			}
			seen[alias.Alias] = true
		}
		nodes[node.Key] = node
	}
	visiting := map[string]bool{}
	depth := map[string]int{}
	var check func(string) (int, error)
	check = func(key string) (int, error) {
		if depth[key] > 0 {
			return depth[key], nil
		}
		node, ok := nodes[key]
		if !ok || visiting[key] {
			return 0, errWorkflowInput
		}
		visiting[key] = true
		best := 1
		seen := map[string]bool{}
		for _, dep := range node.After {
			if seen[dep] {
				return 0, errWorkflowInput
			}
			seen[dep] = true
			prior, err := check(dep)
			if err != nil {
				return 0, err
			}
			best = max(best, prior+1)
		}
		delete(visiting, key)
		if best > workflowDAGDepth {
			return 0, errWorkflowInput
		}
		depth[key] = best
		return best, nil
	}
	for _, node := range dag {
		if _, err := check(node.Key); err != nil {
			return err
		}
	}
	return nil
}
func workflowTaskSettled(status string) bool {
	switch status {
	case "succeeded", "reviewed", "failed", "blocked", "cancelled", "interrupted", "result-ready":
		return true
	}
	return false
}
func workflowDAGDependencies(wf workflowStored, index int) []workflowTask {
	deps := []workflowTask{}
	for _, key := range wf.Record.Tasks[index].Destination.After {
		i := slices.IndexFunc(wf.Record.Tasks, func(t workflowTask) bool { return t.Destination.Key == key })
		if i >= 0 {
			deps = append(deps, wf.Record.Tasks[i])
		}
	}
	return deps
}
func workflowDAGReady(wf workflowStored, index int) bool {
	for _, dep := range workflowDAGDependencies(wf, index) {
		if dep.Status != "succeeded" && dep.Status != "reviewed" {
			return false
		}
	}
	return true
}
func workflowDAGReduce(wf *workflowStored) {
	for changed := true; changed; {
		changed = false
		for i := range wf.Record.Tasks {
			t := &wf.Record.Tasks[i]
			if t.Status != "pending" {
				continue
			}
			if wf.Cancel {
				t.Status = "cancelled"
				changed = true
				continue
			}
			for _, dep := range workflowDAGDependencies(*wf, i) {
				switch dep.Status {
				case "failed", "blocked", "cancelled", "interrupted":
					t.Status = "blocked"
					changed = true
				}
			}
		}
	}
	var pending, running, uncertain, review, reviewed, failed bool
	for _, t := range wf.Record.Tasks {
		switch t.Status {
		case "pending":
			pending = true
		case "dispatching", "running":
			running = true
		case "uncertain":
			uncertain = true
		case "result-ready":
			review = true
		case "reviewed":
			reviewed = true
		case "failed", "blocked", "cancelled", "interrupted":
			failed = true
		}
	}
	switch {
	case wf.Cancel && (pending || running || uncertain):
		wf.Record.Status = "cancel_requested"
	case wf.Cancel:
		wf.Record.Status = "cancelled"
	case uncertain:
		wf.Record.Status = "uncertain"
	case running:
		wf.Record.Status = "running"
	case pending && slices.ContainsFunc(wf.Record.Tasks, func(t workflowTask) bool { return t.Status == "pending" && workflowDAGReady(*wf, t.Index) }):
		wf.Record.Status = "pending"
	case review:
		wf.Record.Status = "review"
	case pending:
		wf.Record.Status = "pending"
	case failed:
		wf.Record.Status = "failed"
	case reviewed:
		wf.Record.Status = "reviewed"
	default:
		wf.Record.Status = "succeeded"
	}
}
func (w *workflows) saveTask(ctx context.Context, wf *workflowStored, i int) error {
	if !wf.Record.Parallel {
		return w.update(ctx, wf)
	}
	intended := wf.Record.Tasks[i]
	state := wf.States[i]
	for attempt := 0; attempt < 8; attempt++ {
		current, err := w.load(ctx, wf.Record.ID)
		if err != nil {
			return err
		}
		if current.States[i].Revision != state.Revision || current.Cancel && !wf.Cancel && intended.Status == "dispatching" {
			return errWorkflowConflict
		}
		current.Record.Tasks[i] = intended
		current.States[i] = state
		current.States[i].Revision++
		workflowDAGReduce(&current)
		if err = w.update(ctx, &current); err == nil {
			wf.States[i].Revision++
			return nil
		}
		if !errors.Is(err, errWorkflowConflict) {
			return err
		}
	}
	return errWorkflowConflict
}
func (w *workflows) advanceBatch(ctx context.Context, rows []workflowStored) {
	sem := make(chan struct{}, workflowParallel)
	var wait sync.WaitGroup
	for _, wf := range rows {
		if !wf.Record.Parallel {
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				wait.Wait()
				return
			}
			wait.Go(func() { defer func() { <-sem }(); w.advance(ctx, wf) })
			continue
		}
		for i, t := range wf.Record.Tasks {
			if workflowTaskSettled(t.Status) || !wf.Cancel && t.Status == "pending" && !workflowDAGReady(wf, i) {
				continue
			}
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				wait.Wait()
				return
			}
			wait.Go(func() {
				defer func() { <-sem }()
				current, err := w.load(ctx, wf.Record.ID)
				if err != nil || workflowTaskSettled(current.Record.Tasks[i].Status) || !current.Cancel && current.Record.Tasks[i].Status == "pending" && !workflowDAGReady(current, i) {
					return
				}
				w.advanceTask(ctx, current, i)
			})
		}
	}
	wait.Wait()
}
func workflowResultSelection(wf workflowStored, key string) int {
	if key != "" {
		return workflowTaskIndex(wf, key)
	}
	i := -1
	for index, t := range wf.Record.Tasks {
		if t.Status == "result-ready" {
			if i >= 0 {
				return -1
			}
			i = index
		}
	}
	return i
}
func (wf workflowStored) composed(row workflowRecord) []workflowComposed {
	if !row.Parallel {
		return nil
	}
	output := make([]workflowComposed, 0, len(row.Tasks))
	for _, task := range row.Tasks {
		output = append(output, workflowComposed{Task: task.ID, Key: task.Destination.Key, Status: task.Status, Result: task.Result, Truncated: task.Truncated})
	}
	return output
}
func renderDAGDependencies(summary *strings.Builder, wf workflowStored, index int) {
	remaining := 18000
	for _, dep := range workflowDAGDependencies(wf, index) {
		if dep.Result == nil {
			continue
		}
		n := min(remaining, len(dep.Result.Text))
		for n > 0 && n < len(dep.Result.Text) && dep.Result.Text[n]&0xc0 == 0x80 {
			n--
		}
		if n == 0 {
			break
		}
		summary.WriteString("\nResult from " + dep.Destination.Key + ":\n")
		summary.WriteString(dep.Result.Text[:n])
		if n < len(dep.Result.Text) || dep.Truncated {
			summary.WriteString("\n[truncated]")
		}
		remaining -= n
	}
}

func (w *workflows) changeDAG(rw http.ResponseWriter, r *http.Request, wf workflowStored) {
	if strings.HasSuffix(r.URL.Path, "/continue") {
		var selection struct {
			Task string `json:"task"`
		}
		if r.ContentLength != 0 {
			if err := workflowJSON(r, &selection); err != nil {
				workflowError(rw, err)
				return
			}
		}
		i := workflowResultSelection(wf, selection.Task)
		if i < 0 || wf.Cancel || wf.Record.Tasks[i].Status != "result-ready" {
			workflowError(rw, errWorkflowConflict)
			return
		}
		wf.Record.Tasks[i].Status = "reviewed"
		wf.States[i].Revision++
	} else {
		if !slices.Contains([]string{"pending", "running", "uncertain", "review", "cancel_requested"}, wf.Record.Status) {
			workflowError(rw, errWorkflowConflict)
			return
		}
		wf.Cancel = true
		for i := range wf.Record.Tasks {
			if wf.Record.Tasks[i].Status == "result-ready" {
				wf.Record.Tasks[i].Status = "reviewed"
				wf.States[i].Revision++
			}
		}
	}
	workflowDAGReduce(&wf)
	if err := w.update(r.Context(), &wf); err != nil {
		workflowError(rw, err)
		return
	}
	w.notify()
	workflowHTTP(rw, 200, obj{"workflow": wf.view("")})
}
