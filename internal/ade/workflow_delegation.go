package ade

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

type workflowDelegationTarget struct {
	workflowStepRef
	Alias       string       `json:"alias"`
	Node        string       `json:"node,omitempty"`
	Destination workflowStep `json:"destination,omitempty"`
}
type workflowDelegation struct {
	ID       string
	Issuer   string
	Receipt  string
	Binding  string
	Scope    workflowScope
	FollowUp bool
	Approved bool
}
type workflowProposalView struct {
	ID          string       `json:"id"`
	Task        string       `json:"task"`
	Goal        string       `json:"goal"`
	Destination workflowStep `json:"destination"`
	Approved    bool         `json:"approved"`
}

func (wf workflowStored) proposalViews() []workflowProposalView {
	result := []workflowProposalView{}
	for _, entry := range wf.Delegations {
		result = append(result, workflowProposalView{entry.ID, entry.Issuer, entry.Scope.Goal, entry.Scope.Steps[0], entry.Approved})
	}
	return result
}
func (w *workflows) pinDelegationTarget(alias *workflowDelegationTarget) (string, error) {
	d := &alias.Destination
	p, release, err := w.provider(*d)
	if err != nil {
		return "", err
	}
	defer release()
	catalog := p.choices()
	d.Model = chooseWorkflowValue(catalog.models, d.Model, "")
	d.Agent = chooseWorkflowValue(catalog.agents, d.Agent, "")
	if d.Model == "" || d.Agent == "" {
		return "", errWorkflowInput
	}
	alias.Model, alias.Agent = d.Model, d.Agent
	return p.handoffBinding()
}
func (w *workflows) nativeAdmission() nativeWorkflowAdmission {
	return nativeWorkflowAdmission{lookup: w.lookupNativeWorkflow, propose: w.proposeNativeWorkflow}
}
func (w *workflows) lookupNativeWorkflow(ctx context.Context, p *Provider, session string) (nativeWorkflowIssuer, error) {
	rows, err := w.list(ctx, true)
	if err != nil {
		return nativeWorkflowIssuer{}, err
	}
	for _, wf := range rows {
		for i, t := range wf.Record.Tasks {
			state := wf.States[i]
			if (t.Status != "running" && t.Status != "dispatching" && t.Status != "uncertain") || !state.Spec.ReviewOnly || state.Target.Session != session || t.Destination.Project != p.projectID || t.Destination.Workspace != p.workspaceID || t.Destination.Provider != p.ID {
				continue
			}
			if err := p.verifyHandoffTarget(state.Spec, state.Target, false); err != nil {
				return nativeWorkflowIssuer{}, err
			}
			return nativeWorkflowIssuer{state.Spec, state.Target}, nil
		}
	}
	return nativeWorkflowIssuer{}, errWorkflowScope
}

func (w *workflows) proposeNativeWorkflow(ctx context.Context, p *Provider, issuer nativeWorkflowIssuer, call nativeWorkflowCall, request nativeDelegationRequest) (string, error) {
	if !issuer.Spec.AllowDelegation || call.Epoch != p.epoch || !attentionID(call.Message) || !attentionID(call.ID) {
		return "", errWorkflowScope
	}
	receipts := handoffDigest([]string{p.ID, issuer.Target.Session, issuer.Spec.TaskID, call.Epoch, call.Message, call.ID})
	rows, err := w.list(ctx, true)
	if err != nil {
		return "", err
	}
	for _, candidate := range rows {
		i := workflowTaskIndex(candidate, issuer.Spec.TaskID)
		if i < 0 {
			continue
		}
		for attempt := 0; attempt < 4; attempt++ {
			wf, err := w.load(ctx, candidate.Record.ID)
			if err != nil {
				return "", err
			}
			for _, existing := range wf.Delegations {
				if existing.Receipt == receipts {
					return "Delegation proposal " + existing.ID + " is awaiting approval.", nil
				}
			}
			if wf.Cancel || len(wf.Record.Tasks) >= workflowDAGLimit || len(wf.Delegations) >= 2 {
				return "", errWorkflowLimit
			}
			task, state := wf.Record.Tasks[i], wf.States[i]
			if workflowTaskSettled(task.Status) || state.Spec != issuer.Spec || state.Target.Binding != issuer.Target.Binding || state.Target.Session != issuer.Target.Session || task.Destination.Project != p.projectID || task.Destination.Workspace != p.workspaceID || task.Destination.Provider != p.ID {
				return "", errWorkflowScope
			}
			pos := slices.IndexFunc(wf.Offers, func(a workflowDelegationTarget) bool {
				return a.Node == task.Destination.Key && a.Alias == request.Target
			})
			if pos < 0 {
				return "", errWorkflowScope
			}
			alias := wf.Offers[pos]
			dest := alias.Destination
			dest.Key = fmt.Sprintf("follow-up-%d", len(wf.Delegations)+1)
			dest.After = []string{task.Destination.Key}
			fileRefs := make([]workflowFileRef, 0, len(request.Files))
			for _, path := range request.Files {
				if !validReviewPath(path) {
					return "", errWorkflowInput
				}
				fileRefs = append(fileRefs, workflowFileRef{Workspace: p.workspaceID, Path: path})
			}
			scope, err := freezeDelegation(workflowSession{p.ID + "~" + issuer.Target.Session, p.projectID, p.workspaceID, p.ID, issuer.Spec.Title}, p.workspace, dest, request.Goal, request.Summary, fileRefs)
			if err != nil {
				return "", err
			}
			proposal := workflowDelegation{ID: token(), Issuer: task.ID, Receipt: receipts, Scope: scope, Binding: wf.DelegationBindings[alias.Node+"/"+alias.Alias]}
			if !workflowProposalFits(wf, proposal) {
				return "", errWorkflowLimit
			}
			wf.Delegations = append(wf.Delegations, proposal)
			if err = w.update(ctx, &wf); err == nil {
				return "Delegation proposal " + proposal.ID + " is awaiting approval.", nil
			}
			if !errors.Is(err, errWorkflowConflict) {
				return "", err
			}
		}
		return "", errWorkflowConflict
	}
	return "", errWorkflowScope
}
func freezeDelegation(source workflowSession, directory string, dest workflowStep, goal, summary string, refs []workflowFileRef) (workflowScope, error) {
	goal = strings.TrimSpace(goal)
	result := workflowScope{Source: source, Goal: goal, Summary: summary, Steps: []workflowStep{dest}, Files: []workflowFile{}}
	if goal == "" || len(goal) > 900 || len(summary) > 4096 || len(refs) > 6 {
		return workflowScope{}, errWorkflowInput
	}
	if len(refs) == 0 {
		return result, nil
	}
	root, err := openWorkspaceRoot(directory)
	if err != nil {
		return workflowScope{}, errWorkflowScope
	}
	defer root.Close()
	seen := map[string]bool{}
	total := 0
	for _, ref := range refs {
		if ref.Workspace != source.Workspace || len(ref.Path) > 512 || seen[ref.Path] {
			return workflowScope{}, errWorkflowInput
		}
		seen[ref.Path] = true
		data, size, err := readWorkspaceBytes(root, ref.Path, 8192)
		total += len(data)
		if err != nil || total > 32768 || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
			return workflowScope{}, errWorkflowInput
		}
		result.Files = append(result.Files, workflowFile{workflowFileRef: ref, Project: source.Project, Size: size, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), Text: string(data)})
	}
	return result, nil
}
func workflowProposalFits(wf workflowStored, proposal workflowDelegation) bool {
	if !wf.Record.Parallel || wf.Cancel || len(wf.Record.Tasks) >= workflowDAGLimit {
		return false
	}
	nodes := []workflowNode{}
	for _, t := range wf.Record.Tasks {
		d := t.Destination
		nodes = append(nodes, workflowNode{Key: d.Key, Mode: d.Mode, After: d.After})
	}
	d := proposal.Scope.Steps[0]
	nodes = append(nodes, workflowNode{Key: d.Key, Mode: d.Mode, After: d.After})
	return validateWorkflowDAG(nodes) == nil
}
func (w *workflows) delegationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/workflows/{workflow}/follow-up", w.followUp)
	mux.HandleFunc("POST /api/workflows/{workflow}/proposals/{proposal}/preview", w.delegationPreview)
	mux.HandleFunc("POST /api/workflows/{workflow}/proposals/{proposal}/approve", w.delegationApprove)
}
func (w *workflows) followUp(rw http.ResponseWriter, r *http.Request) {
	var in struct{ Task, Goal, Summary string }
	if err := workflowJSON(r, &in); err != nil {
		workflowError(rw, err)
		return
	}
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
	i := workflowTaskIndex(wf, in.Task)
	if i < 0 || !wf.Record.Parallel || wf.Cancel || len(wf.Delegations) >= 2 || slices.ContainsFunc(wf.Delegations, func(d workflowDelegation) bool { return d.FollowUp }) {
		workflowError(rw, errWorkflowConflict)
		return
	}
	task := wf.Record.Tasks[i]
	if !workflowTaskSettled(task.Status) || task.Destination.Mode != "write" {
		workflowError(rw, errWorkflowConflict)
		return
	}
	dest := task.Destination
	dest.Key, dest.After = fmt.Sprintf("follow-up-%d", len(wf.Delegations)+1), nil
	scope, err := freezeDelegation(wf.Scope.Source, "", dest, in.Goal, in.Summary, nil)
	if err != nil {
		workflowError(rw, err)
		return
	}
	proposal := workflowDelegation{ID: token(), Issuer: task.ID, Scope: scope, Binding: wf.Bindings[i], FollowUp: true}
	if !workflowProposalFits(wf, proposal) {
		workflowError(rw, errWorkflowConflict)
		return
	}
	wf.Delegations = append(wf.Delegations, proposal)
	if err = w.update(r.Context(), &wf); err != nil {
		workflowError(rw, err)
		return
	}
	workflowHTTP(rw, 201, obj{"proposal": proposal.ID, "workflow": wf.view("")})
}
func (w *workflows) delegationPreview(rw http.ResponseWriter, r *http.Request) {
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
	i := slices.IndexFunc(wf.Delegations, func(d workflowDelegation) bool { return d.ID == r.PathValue("proposal") })
	if i < 0 {
		workflowError(rw, sql.ErrNoRows)
		return
	}
	proposal := wf.Delegations[i]
	if proposal.Approved || !workflowProposalFits(wf, proposal) {
		workflowError(rw, errWorkflowConflict)
		return
	}
	offer, err := w.offer(workflowOffer{workflowStored: workflowStored{Record: workflowRecord{ID: wf.Record.ID}}, Task: proposal.ID})
	if err != nil {
		workflowError(rw, err)
		return
	}
	workflowHTTP(rw, 200, obj{"preview": offer.ID, "expiresAt": offer.Expires, "crossProject": false, "scope": proposal.Scope})
}
func (w *workflows) delegationApprove(rw http.ResponseWriter, r *http.Request) {
	var grant workflowGrant
	if err := workflowJSON(r, &grant); err != nil {
		workflowError(rw, err)
		return
	}
	id, proposalID := r.PathValue("workflow"), r.PathValue("proposal")
	if _, err := w.take(grant, id, proposalID); err != nil {
		workflowError(rw, err)
		return
	}
	wf, err := w.load(r.Context(), id)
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
	i := slices.IndexFunc(wf.Delegations, func(d workflowDelegation) bool { return d.ID == proposalID })
	if i < 0 {
		workflowError(rw, sql.ErrNoRows)
		return
	}
	proposal := &wf.Delegations[i]
	if proposal.Approved || !workflowProposalFits(wf, *proposal) {
		workflowError(rw, errWorkflowConflict)
		return
	}
	d := proposal.Scope.Steps[0]
	p, unpin, err := w.provider(d)
	if err != nil {
		workflowError(rw, err)
		return
	}
	binding, err := p.handoffBinding()
	unpin()
	if err != nil || binding != proposal.Binding {
		workflowError(rw, errWorkflowScope)
		return
	}
	d.Index = len(wf.Record.Tasks)
	proposal.Approved = true
	wf.Record.Tasks = append(wf.Record.Tasks, workflowTask{ID: token(), Index: d.Index, Destination: d, Status: "pending", Stage: "create"})
	wf.States = append(wf.States, workflowTaskState{Input: &proposal.Scope})
	wf.Bindings = append(wf.Bindings, proposal.Binding)
	wf.Scope.Steps = append(wf.Scope.Steps, d)
	workflowDAGReduce(&wf)
	if err := w.update(r.Context(), &wf); err != nil {
		workflowError(rw, err)
		return
	}
	w.notify()
	workflowHTTP(rw, 200, obj{"workflow": wf.view("")})
}
