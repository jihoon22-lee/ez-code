package ade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type workflowInput struct {
	DAG     []workflowNode    `json:"dag"`
	Source  string            `json:"source"`
	Goal    string            `json:"goal"`
	Summary string            `json:"summary"`
	Files   []workflowFileRef `json:"files"`
	Steps   []workflowStepRef `json:"steps"`
}
type workflowGrant struct {
	Preview           string `json:"preview"`
	AllowCrossProject bool   `json:"allowCrossProject"`
}

var errWorkflowInput = errors.New("Workflow 입력을 확인해 주세요.")

func (w *workflows) routes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/workflows/preview", w.preview)
	w.delegationRoutes(mux)
	mux.HandleFunc("DELETE /api/workflows/previews/{preview}", w.dropPreview)
	mux.HandleFunc("POST /api/workflows", w.create)
	mux.HandleFunc("GET /api/workflows", w.index)
	mux.HandleFunc("GET /api/workflows/{workflow}", w.show)
	mux.HandleFunc("POST /api/workflows/{workflow}/cancel", w.change)
	mux.HandleFunc("POST /api/workflows/{workflow}/continue", w.change)
	mux.HandleFunc("POST /api/workflows/{workflow}/tasks/{task}/return-preview", w.returnPreview)
	mux.HandleFunc("POST /api/workflows/{workflow}/tasks/{task}/return", w.returnResult)
}
func workflowJSON(r *http.Request, value any) error {
	data, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	if err != nil || len(data) > 65536 || !utf8.Valid(data) {
		return errWorkflowInput
	}
	reader := json.NewDecoder(bytes.NewReader(data))
	reader.DisallowUnknownFields()
	var extra any
	if err := reader.Decode(value); err != nil {
		return errWorkflowInput
	}
	if err := reader.Decode(&extra); err != io.EOF {
		return errWorkflowInput
	}
	return nil
}
func workflowHTTP(rw http.ResponseWriter, status int, value any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.Header().Set("Cache-Control", "no-store")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(value)
}
func workflowError(rw http.ResponseWriter, err error) {
	status, message := 500, "Workflow 처리 중 오류가 발생했습니다."
	switch {
	case errors.Is(err, errWorkflowInput):
		status, message = 400, err.Error()
	case errors.Is(err, sql.ErrNoRows):
		status, message = 404, "Workflow를 찾을 수 없습니다."
	case errors.Is(err, errWorkflowScope), errors.Is(err, errWorkflowConflict), errors.Is(err, errWorkflowLimit):
		status, message = 409, err.Error()
	}
	workflowHTTP(rw, status, obj{"error": message})
}
func (w *workflows) workspace(id string) (string, Workspace, bool) {
	for _, project := range w.s.projects {
		if dir, ok := project.workspace(id); ok {
			return project.ID, dir, true
		}
	}
	return "", Workspace{}, false
}
func chooseWorkflowValue(values []string, value, fallback string) string {
	if value == "" {
		value = fallback
	}
	if value == "" && len(values) == 1 {
		value = values[0]
	}
	if slices.Contains(values, value) {
		return value
	}
	return ""
}
func (w *workflows) plan(ctx context.Context, input workflowInput) (workflowOffer, error) {
	if len(input.DAG) > 0 {
		if len(input.Steps) > 0 {
			return workflowOffer{}, errWorkflowInput
		}
		if err := validateWorkflowDAG(input.DAG); err != nil {
			return workflowOffer{}, err
		}
		for _, node := range input.DAG {
			input.Steps = append(input.Steps, node.workflowStepRef)
		}
	}
	scope := workflowScope{Goal: strings.TrimSpace(input.Goal), Summary: input.Summary, Files: []workflowFile{}, Steps: []workflowStep{}}
	if scope.Goal == "" || len(scope.Goal) > 900 || len(scope.Summary) > 4096 || len(input.Steps) < 1 || len(input.DAG) == 0 && len(input.Steps) > 4 || len(input.Files) > 6 {
		return workflowOffer{}, errWorkflowInput
	}
	w.s.mu.Lock()
	source, ok := w.s.sessions[input.Source]
	if !ok || source.Workspace == "" {
		w.s.mu.Unlock()
		return workflowOffer{}, errWorkflowScope
	}
	scope.Source = workflowSessionOf(source)
	files := []Workspace{}
	targets := []workflowDelegationTarget{}
	for _, ref := range input.Files {
		project, dir, ok := w.workspace(ref.Workspace)
		if !ok || project != source.Project {
			w.s.mu.Unlock()
			return workflowOffer{}, errWorkflowScope
		}
		files = append(files, dir)
		scope.Files = append(scope.Files, workflowFile{workflowFileRef: ref, Project: project})
	}
	for i, ref := range input.Steps {
		project, dir, ok := w.workspace(ref.Workspace)
		if !ok || ref.Provider == "" {
			w.s.mu.Unlock()
			return workflowOffer{}, errWorkflowScope
		}
		d := workflowStep{workflowStepRef: ref, Index: i, Project: project, Directory: dir.Directory, CrossProject: project != source.Project, ReturnRequiresApproval: project != source.Project}
		d.UsesPreviousResult = i > 0 && scope.Steps[i-1].Project == project && project == source.Project
		if len(input.DAG) > 0 {
			if project != source.Project {
				w.s.mu.Unlock()
				return workflowOffer{}, errWorkflowScope
			}
			node := input.DAG[i]
			d.Key, d.Mode, d.After, d.UsesPreviousResult = node.Key, node.Mode, node.After, false
			for _, alias := range node.Delegates {
				owner, target, ok := w.workspace(alias.Workspace)
				if !ok || owner != source.Project || alias.Provider == "" {
					w.s.mu.Unlock()
					return workflowOffer{}, errWorkflowScope
				}
				alias.Node = node.Key
				alias.Destination = workflowStep{workflowStepRef: alias.workflowStepRef, Project: owner, Directory: target.Directory, Mode: "write"}
				targets = append(targets, alias)
				d.DelegateAliases = append(d.DelegateAliases, alias)
			}
		}
		scope.Steps = append(scope.Steps, d)
	}
	w.s.mu.Unlock()
	wf := workflowStored{Scope: scope, Offers: targets}
	unlock, err := w.lock(wf)
	if err != nil {
		return workflowOffer{}, err
	}
	defer unlock()
	var total int
	seen := map[workflowFileRef]bool{}
	for i := range wf.Scope.Files {
		file := &wf.Scope.Files[i]
		if len(file.Path) > 512 || seen[file.workflowFileRef] {
			return workflowOffer{}, errWorkflowInput
		}
		seen[file.workflowFileRef] = true
		root, err := openWorkspaceRoot(files[i].Directory)
		if err != nil {
			return workflowOffer{}, errWorkflowScope
		}
		data, size, err := readWorkspaceBytes(root, file.Path, 8193)
		root.Close()
		total += len(data)
		if err != nil || size > 8192 || len(data) > 8192 || total > 32768 || !utf8.Valid(data) || strings.ContainsRune(string(data), 0) {
			return workflowOffer{}, errWorkflowInput
		}
		file.Text, file.Size, file.SHA256 = string(data), size, fmt.Sprintf("%x", sha256.Sum256(data))
	}
	cross := false
	for i := range wf.Scope.Steps {
		d := &wf.Scope.Steps[i]
		p, release, err := w.provider(*d)
		if err != nil {
			return workflowOffer{}, err
		}
		catalog := p.choices()
		if d.Mode == "review" && !p.nativeReviewCapability().Available {
			release()
			return workflowOffer{}, errWorkflowScope
		}
		binding, err := p.handoffBinding()
		release()
		if err != nil {
			return workflowOffer{}, errWorkflowScope
		}
		d.Model = chooseWorkflowValue(catalog.models, d.Model, "")
		d.Agent = chooseWorkflowValue(catalog.agents, d.Agent, "")
		if d.Model == "" || d.Agent == "" {
			return workflowOffer{}, errWorkflowInput
		}
		wf.Bindings = append(wf.Bindings, binding)
		cross = cross || d.CrossProject
	}
	wf.DelegationBindings = map[string]string{}
	for i := range wf.Offers {
		alias := &wf.Offers[i]
		binding, err := w.pinDelegationTarget(alias)
		if err != nil {
			return workflowOffer{}, err
		}
		wf.DelegationBindings[alias.Node+"/"+alias.Alias] = binding
	}
	for i := range wf.Scope.Steps {
		d := &wf.Scope.Steps[i]
		for j, alias := range d.DelegateAliases {
			for _, bound := range wf.Offers {
				if bound.Node == alias.Node && bound.Alias == alias.Alias {
					d.DelegateAliases[j] = bound
				}
			}
		}
	}
	return workflowOffer{workflowStored: wf, Cross: cross}, ctx.Err()
}
func (w *workflows) offer(offer workflowOffer) (workflowOffer, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	for id, old := range w.offers {
		if old.Expires <= now.UnixMilli() {
			delete(w.offers, id)
		}
	}
	if len(w.offers) >= 32 {
		return workflowOffer{}, errWorkflowLimit
	}
	offer.ID, offer.Expires = token(), now.Add(5*time.Minute).UnixMilli()
	w.offers[offer.ID] = offer
	return offer, nil
}
func (w *workflows) take(grant workflowGrant, workflow, task string) (workflowOffer, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	offer, ok := w.offers[grant.Preview]
	if !ok || offer.Expires <= time.Now().UnixMilli() || offer.Cross && !grant.AllowCrossProject || offer.Record.ID != workflow || offer.Task != task {
		return workflowOffer{}, errWorkflowConflict
	}
	delete(w.offers, grant.Preview)
	return offer, nil
}
func (w *workflows) preview(rw http.ResponseWriter, r *http.Request) {
	var input workflowInput
	if err := workflowJSON(r, &input); err != nil {
		workflowError(rw, err)
		return
	}
	draft, err := w.plan(r.Context(), input)
	if err == nil {
		draft, err = w.offer(draft)
	}
	if err != nil {
		workflowError(rw, err)
		return
	}
	workflowHTTP(rw, 200, obj{"preview": draft.ID, "expiresAt": draft.Expires, "crossProject": draft.Cross, "scope": draft.Scope})
}
func (w *workflows) dropPreview(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	delete(w.offers, r.PathValue("preview"))
	w.mu.Unlock()
	rw.WriteHeader(204)
}
func (w *workflows) create(rw http.ResponseWriter, r *http.Request) {
	var grant workflowGrant
	if err := workflowJSON(r, &grant); err != nil {
		workflowError(rw, err)
		return
	}
	offer, err := w.take(grant, "", "")
	if err != nil {
		workflowError(rw, err)
		return
	}
	wf := offer.workflowStored
	release, err := w.lock(wf)
	if err != nil {
		workflowError(rw, err)
		return
	}
	defer release()
	w.s.mu.Lock()
	source, exists := w.s.sessions[wf.Scope.Source.Session]
	w.s.mu.Unlock()
	if !exists || source.Project != wf.Scope.Source.Project || source.Workspace != wf.Scope.Source.Workspace || source.Provider != wf.Scope.Source.Provider {
		workflowError(rw, errWorkflowScope)
		return
	}
	for i, d := range wf.Scope.Steps {
		p, release, err := w.provider(d)
		if err != nil {
			workflowError(rw, err)
			return
		}
		binding, err := p.handoffBinding()
		release()
		if err != nil || binding != wf.Bindings[i] {
			workflowError(rw, errWorkflowScope)
			return
		}
	}
	now := time.Now().UnixMilli()
	wf.Record = workflowRecord{Parallel: wf.Scope.Steps[0].Mode != "", ID: token(), Source: wf.Scope.Source, Goal: wf.Scope.Goal, Status: "pending", Created: now, Updated: now}
	for i, d := range wf.Scope.Steps {
		wf.Record.Tasks = append(wf.Record.Tasks, workflowTask{ID: token(), Index: i, Destination: d, Status: "pending", Stage: "create", ReturnRequired: d.ReturnRequiresApproval})
		wf.States = append(wf.States, workflowTaskState{})
	}
	if err := w.insert(r.Context(), wf); err != nil {
		workflowError(rw, err)
		return
	}
	workflowHTTP(rw, 201, obj{"workflow": wf.view("")})
}
func (w *workflows) index(rw http.ResponseWriter, r *http.Request) {
	rows, err := w.list(r.Context(), false)
	if err != nil {
		workflowError(rw, err)
		return
	}
	session := r.URL.Query().Get("session")
	result := []workflowRecord{}
	for _, wf := range rows {
		if session != "" && wf.Record.Source.Session != session && !slices.ContainsFunc(wf.Record.Tasks, func(t workflowTask) bool { return t.Session == session }) {
			continue
		}
		release, err := w.lock(wf)
		if err != nil {
			continue
		}
		result = append(result, wf.view(session))
		release()
	}
	workflowHTTP(rw, 200, obj{"workflows": result})
}
func (w *workflows) show(rw http.ResponseWriter, r *http.Request) {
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
	workflowHTTP(rw, 200, obj{"workflow": wf.view(r.URL.Query().Get("session"))})
}
func workflowTaskIndex(wf workflowStored, id string) int {
	return slices.IndexFunc(wf.Record.Tasks, func(t workflowTask) bool { return t.ID == id })
}
func (w *workflows) returnPreview(rw http.ResponseWriter, r *http.Request) {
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
	i := workflowTaskIndex(wf, r.PathValue("task"))
	if i < 0 {
		workflowError(rw, sql.ErrNoRows)
		return
	}
	task := wf.Record.Tasks[i]
	d := task.Destination
	if task.Result == nil || !task.ReturnRequired || task.Returned || task.Session == "" {
		workflowError(rw, errWorkflowConflict)
		return
	}
	scope := workflowReturnScope{workflowSession{task.Session, d.Project, d.Workspace, d.Provider, wf.States[i].Spec.Title}, wf.Record.Source, task.Result, task.Truncated}
	offer, err := w.offer(workflowOffer{workflowStored: workflowStored{Record: workflowRecord{ID: wf.Record.ID}}, Task: task.ID, Return: &scope, Cross: true})
	if err != nil {
		workflowError(rw, err)
		return
	}
	workflowHTTP(rw, 200, obj{"preview": offer.ID, "expiresAt": offer.Expires, "crossProject": true, "scope": scope})
}
func (w *workflows) returnResult(rw http.ResponseWriter, r *http.Request) {
	var grant workflowGrant
	if err := workflowJSON(r, &grant); err != nil {
		workflowError(rw, err)
		return
	}
	id, taskID := r.PathValue("workflow"), r.PathValue("task")
	offer, err := w.take(grant, id, taskID)
	if err != nil {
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
	i := workflowTaskIndex(wf, taskID)
	if i < 0 {
		workflowError(rw, sql.ErrNoRows)
		return
	}
	task := &wf.Record.Tasks[i]
	if offer.Return == nil || task.Result == nil || task.Returned || task.Session != offer.Return.Source.Session || *task.Result != *offer.Return.Result || task.Truncated != offer.Return.Truncated {
		workflowError(rw, errWorkflowConflict)
		return
	}
	task.Returned = true
	if err := w.update(r.Context(), &wf); err != nil {
		workflowError(rw, err)
		return
	}
	workflowHTTP(rw, 200, obj{"workflow": wf.view("")})
}
