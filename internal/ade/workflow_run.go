package ade

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"time"
)

func (w *workflows) run(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		if rows, err := w.list(ctx, true); err == nil {
			w.advanceBatch(ctx, rows)
		}
		w.releaseCompletedWrites(ctx)
		w.releaseCompletedSlots(ctx)
		select {
		case <-tick.C:
		case <-w.wake:
		case <-ctx.Done():
			return
		}
	}
}
func workflowCurrent(wf workflowStored) int {
	for i, t := range wf.Record.Tasks {
		if t.Status != "succeeded" && t.Status != "reviewed" {
			return i
		}
	}
	return -1
}
func stopWorkflow(wf *workflowStored, status, taskStatus string) {
	wf.Record.Status = status
	i := workflowCurrent(*wf)
	if i < 0 {
		return
	}
	wf.Record.Tasks[i].Status = taskStatus
	for j := i + 1; j < len(wf.Record.Tasks); j++ {
		wf.Record.Tasks[j].Status = "blocked"
	}
}
func (w *workflows) change(rw http.ResponseWriter, r *http.Request) {
	wf, err := w.load(r.Context(), r.PathValue("workflow"))
	if err != nil {
		workflowError(rw, err)
		return
	}
	release, err := w.lock(wf)
	if err != nil {
		workflowError(rw, err)
		return
	}
	defer release()
	i := workflowCurrent(wf)
	if wf.Record.Parallel {
		w.changeDAG(rw, r, wf)
		return
	}
	if i < 0 {
		workflowError(rw, errWorkflowConflict)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/continue") {
		if wf.Cancel || wf.Record.Status != "review" || wf.Record.Tasks[i].Status != "result-ready" {
			workflowError(rw, errWorkflowConflict)
			return
		}
		wf.Record.Tasks[i].Status = "reviewed"
		wf.Record.Status = "pending"
		if i == len(wf.Record.Tasks)-1 {
			wf.Record.Status = "reviewed"
		}
	} else {
		switch wf.Record.Status {
		case "pending", "running", "uncertain", "review", "cancel_requested":
		default:
			workflowError(rw, errWorkflowConflict)
			return
		}
		wf.Cancel = true
		wf.Record.Status = "cancel_requested"
	}
	if err := w.update(r.Context(), &wf); err != nil {
		workflowError(rw, err)
		return
	}
	w.notify()
	workflowHTTP(rw, 200, obj{"workflow": wf.view("")})
}
func buildWorkflowSpec(wf workflowStored, i int) nativeHandoffSpec {
	t := wf.Record.Tasks[i]
	scope := wf.Scope
	if i < len(wf.States) && wf.States[i].Input != nil {
		scope = *wf.States[i].Input
	}
	var input strings.Builder
	fmt.Fprintf(&input, "Goal (%d bytes):\n%s\nSummary (%d bytes):\n%s\n", len(scope.Goal), scope.Goal, len(scope.Summary), scope.Summary)
	for _, file := range scope.Files {
		fmt.Fprintf(&input, "File %q in workspace %q (%d bytes, SHA-256 %s):\n%s\n", file.Path, file.Workspace, file.Size, file.SHA256, file.Text)
	}
	if i > 0 && t.Destination.UsesPreviousResult {
		if previous := wf.Record.Tasks[i-1]; previous.Result != nil {
			fmt.Fprintf(&input, "Previous reviewed output (%d bytes, truncated: %t):\n%s\n", len(previous.Result.Text), previous.Truncated, previous.Result.Text)
		}
	}
	if len(t.Destination.DelegateAliases) > 0 {
		input.WriteString("\nYou may propose a task for one of these approved destination selectors. Proposals require user approval before execution:")
		for _, alias := range t.Destination.DelegateAliases {
			fmt.Fprintf(&input, " %q", alias.Alias)
		}
		input.WriteByte('\n')
	}
	if wf.Record.Parallel && (i >= len(wf.States) || wf.States[i].Input == nil) {
		renderDAGDependencies(&input, wf, i)
	}
	return nativeHandoffSpec{ReviewOnly: t.Destination.Mode == "review", AllowDelegation: len(t.Destination.DelegateAliases) > 0, TaskID: t.ID, Title: "Handoff " + t.ID[:12], Agent: t.Destination.Agent, Model: t.Destination.Model, Text: input.String(), IntentAt: time.Now().UnixMilli()}
}
func (w *workflows) advance(ctx context.Context, wf workflowStored) {
	if wf.Record.Status == "review" {
		return
	}
	i := workflowCurrent(wf)
	if i < 0 {
		return
	}
	w.advanceTask(ctx, wf, i)
}
func (w *workflows) advanceTask(ctx context.Context, wf workflowStored, i int) {
	t, state := &wf.Record.Tasks[i], &wf.States[i]
	release, err := w.lock(wf)
	if err != nil {
		return
	}
	defer release()
	if wf.Cancel && (t.Status == "pending" || t.Status == "result-ready") {
		settleWorkflowTask(&wf, i, "cancelled", "cancelled")
		_ = w.saveTask(ctx, &wf, i)
		return
	}
	if t.Status == "dispatching" {
		t.Status = "uncertain"
		if !wf.Cancel {
			wf.Record.Status = "uncertain"
		}
		if w.saveTask(ctx, &wf, i) != nil {
			return
		}
	}
	p, releaseProvider, err := w.provider(t.Destination)
	if err != nil {
		return
	}
	defer releaseProvider()
	binding, err := p.handoffBinding()
	if err != nil || binding != wf.Bindings[i] {
		return
	}
	step, finish := context.WithTimeout(ctx, 8*time.Second)
	defer finish()
	if t.Status == "pending" {
		fresh, err := w.reserveTaskSlot(step, wf.Record.ID, t.ID)
		if err != nil {
			return
		}
		initial := t.Stage == "create"
		claimedWrite := false
		if t.Destination.Mode != "review" {
			unlock, claimed, err := w.reserveTaskWrite(step, &wf, i, p)
			if err != nil {
				if fresh {
					w.releaseUndeliveredReservations(ctx, wf.Record.ID, t.ID, true, false)
				}
				return
			}
			defer unlock()
			claimedWrite = claimed
		} else if !p.nativeReviewCapability().Available {
			if fresh {
				w.releaseUndeliveredReservations(ctx, wf.Record.ID, t.ID, true, false)
			}
			return
		}
		if !w.dispatch(step, p, &wf, i) {
			// A failed write-ahead save cannot have sent the Native request.
			// Initial create reservations left by a stopped daemon are safe to
			// release too. A prompt can have earlier durable ownership.
			w.releaseUndeliveredReservations(ctx, wf.Record.ID, t.ID,
				fresh || initial, t.Destination.Mode != "review" && (claimedWrite || initial))
		}
		return
	}
	before := *t
	oldState := *state
	oldStatus := wf.Record.Status
	seen, err := p.observeHandoff(step, state.Spec, state.Target)
	if err != nil {
		return
	}
	state.Target = seen.Target
	if seen.Target.Session != "" {
		if err := w.indexChild(step, p, state, t); err != nil {
			return
		}
	}
	if t.Stage == "create" {
		if seen.Accepted {
			t.Stage = "prompt"
		} else {
			if seen.Target.Session == "" || seen.Evidence != "native.session" {
				return
			}
			if wf.Cancel {
				settleWorkflowTask(&wf, i, "cancelled", "cancelled")
			} else {
				t.Stage, t.Status = "prompt", "pending"
				wf.Record.Status = "pending"
			}
			_ = w.saveTask(ctx, &wf, i)
			return
		}
	}
	if !seen.Accepted {
		if wf.Cancel && state.CancelAcknowledged && state.QueuedAtCancel && seen.Evidence == "native.session" {
			settleWorkflowTask(&wf, i, "cancelled", "cancelled")
			_ = w.saveTask(ctx, &wf, i)
		}
		return
	}
	state.Accepted = true
	w.applyObservation(&wf, i, seen)
	if wf.Cancel && (seen.State == handoffQueued || seen.State == handoffAccepted || seen.State == handoffRunning) && !state.CancelSent {
		state.CancelSent = true
		state.QueuedAtCancel = seen.State == handoffQueued
		t.Status, t.Stage = "dispatching", "cancel"
		if w.saveTask(ctx, &wf, i) != nil {
			return
		}
		ack, err := p.cancelHandoff(step, state.Spec, state.Target)
		t.Status = "uncertain"
		if err == nil && ack.Requested {
			t.Evidence = "native.cancel"
			state.CancelAcknowledged = true
			state.Target = ack.Target
		}
		_ = w.saveTask(ctx, &wf, i)
		return
	}
	if !reflect.DeepEqual(before, *t) || oldState != *state || oldStatus != wf.Record.Status {
		_ = w.saveTask(ctx, &wf, i)
	}
}
func (w *workflows) indexChild(ctx context.Context, p *Provider, state *workflowTaskState, t *workflowTask) error {
	if t.Session != "" {
		return nil
	}
	row, verified, err := p.handoffSession(ctx, state.Spec, state.Target)
	if err != nil {
		return err
	}
	if err := w.s.allowCreatedSession(t.Destination.Workspace, p.ID, verified.Session); err != nil {
		return err
	}
	state.Target = verified
	t.Session = p.ID + "~" + verified.Session
	w.s.mu.Lock()
	_, known := w.s.sessions[t.Session]
	w.s.mu.Unlock()
	if !known {
		w.s.save(p, row, "", nil)
	}
	return nil
}
func (w *workflows) dispatch(ctx context.Context, p *Provider, wf *workflowStored, i int) bool {
	t, state := &wf.Record.Tasks[i], &wf.States[i]
	catalog := p.choices()
	if chooseWorkflowValue(catalog.models, t.Destination.Model, "") == "" || chooseWorkflowValue(catalog.agents, t.Destination.Agent, "") == "" {
		return false
	}
	if t.Stage == "create" {
		state.Spec = buildWorkflowSpec(*wf, i)
		target, err := p.prepareHandoff(state.Spec)
		if err != nil {
			if errors.Is(err, errHandoffInvalid) {
				settleWorkflowTask(wf, i, "failed", "failed")
				_ = w.saveTask(ctx, wf, i)
			}
			return false
		}
		state.Target = target
	} else {
		_, target, err := p.handoffSession(ctx, state.Spec, state.Target)
		if err != nil {
			return false
		}
		state.Target = target
		if err := w.indexChild(ctx, p, state, t); err != nil {
			return false
		}
	}
	t.Status, wf.Record.Status = "dispatching", "running"
	if w.saveTask(ctx, wf, i) != nil {
		return false
	}
	if t.Stage == "create" {
		target, err := p.createHandoff(ctx, state.Spec, state.Target)
		if err == nil {
			state.Target = target
			t.Stage, t.Status, t.Evidence = "prompt", "pending", "native.session"
			wf.Record.Status = "pending"
			_ = w.saveTask(ctx, wf, i)
			return true
		}
		w.dispatchError(ctx, wf, i, err)
		return true
	}
	seen, err := p.sendHandoff(ctx, state.Spec, state.Target)
	if err != nil {
		w.dispatchError(ctx, wf, i, err)
		return true
	}
	state.Target, state.Accepted = seen.Target, seen.Accepted
	w.applyObservation(wf, i, seen)
	_ = w.saveTask(ctx, wf, i)
	return true
}
func (w *workflows) dispatchError(ctx context.Context, wf *workflowStored, i int, err error) {
	t := &wf.Record.Tasks[i]
	if errors.Is(err, errHandoffRejected) || errors.Is(err, errHandoffInvalid) {
		settleWorkflowTask(wf, i, "failed", "failed")
	} else {
		t.Status, wf.Record.Status = "uncertain", "uncertain"
	}
	_ = w.saveTask(ctx, wf, i)
}
func (w *workflows) applyObservation(wf *workflowStored, i int, seen nativeHandoffObservation) {
	t := &wf.Record.Tasks[i]
	if seen.Result != nil && (t.Result == nil || *t.Result != *seen.Result) {
		t.Result = seen.Result
	}
	t.Truncated = seen.Truncated
	if seen.Evidence != "" {
		t.Evidence = seen.Evidence
	}
	switch seen.State {
	case handoffSucceeded:
		t.Status = "succeeded"
		if wf.Record.Parallel {
			return
		}
		if i+1 == len(wf.Record.Tasks) {
			wf.Record.Status = "succeeded"
		} else if wf.Cancel {
			settleWorkflowTask(wf, i, "cancelled", "cancelled")
		} else {
			wf.Record.Status = "pending"
		}
	case handoffResultReady:
		t.Status, wf.Record.Status = "result-ready", "review"
		if wf.Cancel {
			settleWorkflowTask(wf, i, "cancelled", "cancelled")
		}
	case handoffFailed:
		settleWorkflowTask(wf, i, "failed", "failed")
	case handoffInterrupted:
		if wf.Cancel {
			settleWorkflowTask(wf, i, "cancelled", "cancelled")
		} else {
			settleWorkflowTask(wf, i, "failed", "interrupted")
		}
	default:
		t.Status, wf.Record.Status = "running", "running"
		if wf.Cancel {
			wf.Record.Status = "cancel_requested"
		}
	}
}

func settleWorkflowTask(wf *workflowStored, i int, workflowStatus, taskStatus string) {
	if !wf.Record.Parallel {
		stopWorkflow(wf, workflowStatus, taskStatus)
		return
	}
	wf.Record.Tasks[i].Status = taskStatus
}
