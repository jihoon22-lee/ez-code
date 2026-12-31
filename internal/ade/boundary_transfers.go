package ade

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// What ez-code itself carries across the Project boundary.
//
// A composer reference names a file of a registered Workspace, or the result
// of another session (its last assistant message). One from another
// Workspace of the session's own Project is taken as it is. One from another
// Project is a transfer the user approves first: the prompt is refused with
// 409 Ez-Error project-boundary, before any receipt is written, and
// Ez-Approval names a pending approval. The same card as a permission
// request answers it (POST /api/sessions/{key}/boundary/{id}); a prompt
// sent again naming the approval (Grants) is taken once. The browser that has
// the message answers with it instead (Consent). Content of a Project that the
// user allows for good is not asked about (project_access.go).
// The Daemon reads the file itself, through the Workspace's root, as for a
// reference in the session's own Workspace.

// transferLimit bounds the approvals a Daemon keeps; transferLife is how long
// one lasts unanswered or unused.
const (
	transferLimit = 64
	transferLife  = 15 * time.Minute
	// sessionResultLimit bounds a session result as a file reference.
	sessionResultLimit = 256 << 10
)

// What the user answers with a message (nativePromptOptions.Consent).
const (
	sendOnce     = "once"
	sendRemember = "remember" // keeps an accessSend for each Project the user was shown
)

// errProjectBoundary is the refusal of a prompt whose reference needs the
// user's approval first (codeProjectBoundary); boundaryRefusal carries the
// approval.
var errProjectBoundary = errors.New("다른 Project의 내용을 이 세션으로 보내려면 먼저 허락해야 합니다. 요청을 확인하세요.")

var errSendUnsaved = errors.New("허락을 저장하지 못해 메시지를 보내지 않았습니다. 다시 시도하세요.")

type boundaryRefusal struct{ approval string }

func (e *boundaryRefusal) Error() string { return errProjectBoundary.Error() }
func (e *boundaryRefusal) Is(target error) bool {
	return target == errProjectBoundary
}

// A batch is exactly what one prompt would carry. Keep identities and a
// fingerprint, never a second copy of the referenced files or session output.
type transferPart struct {
	Kind            string          `json:"kind"`
	Value           string          `json:"value"`
	SourceWorkspace string          `json:"sourceWorkspace"`
	Target          string          `json:"target"`
	TargetName      string          `json:"targetName"`
	SourceName      string          `json:"sourceName,omitempty"`
	Bytes           int64           `json:"bytes"`
	Included        int64           `json:"included"`
	Partial         bool            `json:"partial,omitempty"`
	selection       nativeReference // as picked, before resolving a nested Workspace
	stamp           string
	digest          string
}

// The first reference remains visible to clients reading the old fields.
// Approving a batch also requires acknowledging the number of items shown.
type transferApproval struct {
	ID string `json:"id"`
	// Session is the session the content would be sent to.
	Session string `json:"session"`
	// Kind is "file" or "session"; Value the file's path in SourceWorkspace,
	// or the key of the session whose result it is.
	Kind            string `json:"kind"`
	Value           string `json:"value"`
	SourceWorkspace string `json:"sourceWorkspace"`
	// Target is the Project the content comes from, TargetName its name;
	// SourceName the session's title for a result.
	Target     string         `json:"target"`
	TargetName string         `json:"targetName"`
	SourceName string         `json:"sourceName,omitempty"`
	Items      []transferPart `json:"items,omitempty"`
	Preview    string         `json:"preview,omitempty"`
	request    string
	signature  string
	// Status is pending, approved (once), rejected, changed or used.
	Status  string    `json:"status"`
	Created time.Time `json:"created"`
	expires time.Time
}

type transferStore struct {
	mu    sync.Mutex
	items map[string]*transferApproval
}

func (t *transferStore) prune(now time.Time) {
	for id, item := range t.items {
		if now.After(item.expires) {
			delete(t.items, id)
		}
	}
}

func (item transferApproval) matches(ref transferApproval) bool {
	return item.Session == ref.Session && item.Target == ref.Target && item.Kind == ref.Kind &&
		item.Value == ref.Value && item.SourceWorkspace == ref.SourceWorkspace &&
		item.request == ref.request && item.signature == ref.signature && slices.Equal(item.Items, ref.Items)
}

// ask coalesces only retries of this exact message, never another draft.
func (t *transferStore) ask(item transferApproval, notify func(string)) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if t.items == nil {
		t.items = map[string]*transferApproval{}
	}
	t.prune(now)
	active := 0
	var oldest *transferApproval
	for id, open := range t.items {
		if open.Status == "pending" && open.matches(item) {
			return id, nil
		}
		if open.Status == "pending" || open.Status == "approved" {
			if open.Session != item.Session || item.request == "" || open.request != item.request {
				active++
				continue
			}
			// A different selection on this input supersedes even an
			// answered review. Switching back must not resurrect consent.
			open.Status = "changed"
		}
		if oldest == nil || open.Created.Before(oldest.Created) {
			oldest = open
		}
	}
	// Keep enough recent answers to explain a refusal on the writer's
	// device, but do not keep unbounded previews for completed transfers.
	if len(t.items) >= 2*transferLimit && oldest != nil {
		delete(t.items, oldest.ID)
	}
	if active >= transferLimit {
		return "", errors.New("확인을 기다리는 전송 요청이 너무 많습니다. 요청에 답한 뒤 다시 시도하세요.")
	}
	item.ID, item.Status, item.Created, item.expires = "bt_"+token()[:24], "pending", now, now.Add(transferLife)
	t.items[item.ID] = &item
	if notify != nil {
		// A quiet session may have no other event to refresh either browser.
		key, id := item.Session, item.ID
		time.AfterFunc(transferLife, func() {
			t.mu.Lock()
			expired := t.items[id]
			delete(t.items, id)
			// An intervening list may have pruned this entry already.
			changed := expired == nil || expired.Status == "pending" || expired.Status == "approved"
			t.mu.Unlock()
			if changed {
				notify(key)
			}
		})
	}
	return item.ID, nil
}

// take uses one of the approvals for the message, which needs one for its
// Items. The user has to have seen all of these as they are, though not each of
// what was shown is still asked about. With answered, the message itself brings
// the answer to a pending one. The same message may come again: its receipt lets
// it through to Native once.
func (t *transferStore) take(ids []string, message transferApproval, answered bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.prune(time.Now())
	for _, id := range ids {
		item := t.items[id]
		if item == nil || item.Session != message.Session || item.request != message.request ||
			item.Status != "approved" && item.Status != "used" && !(answered && item.Status == "pending") {
			continue
		}
		unseen := func(part transferPart) bool { return !slices.Contains(item.Items, part) }
		if len(message.Items) > 0 && (item.signature != message.signature || slices.ContainsFunc(message.Items, unseen)) {
			continue
		}
		item.Status = "used"
		return true
	}
	return false
}

// shown are the Projects that an approval of this message names, unless it was
// refused or is out of date. What their files hold may have changed since: the
// user allows these Projects, not a file.
func (t *transferStore) shown(id string, message transferApproval) (projects []string) {
	item, ok := t.get(message.Session, id)
	if !ok || item.request != message.request || item.Status != "pending" && item.Status != "approved" && item.Status != "used" {
		return nil
	}
	for _, part := range item.Items {
		if !slices.Contains(projects, part.Target) {
			projects = append(projects, part.Target)
		}
	}
	return projects
}

func (t *transferStore) get(session, id string) (transferApproval, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.prune(time.Now())
	item := t.items[id]
	if item == nil || item.Session != session {
		return transferApproval{}, false
	}
	return *item, true
}

// answer settles a pending approval: "once" approves it, "reject" refuses it.
func (t *transferStore) answer(session, id, action string) (transferApproval, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.prune(time.Now())
	item := t.items[id]
	if item == nil || item.Session != session || item.Status != "pending" {
		return transferApproval{}, false
	}
	item.Status = "rejected"
	if action == "once" {
		item.Status = "approved"
	} else if action == "changed" {
		item.Status = "changed"
	}
	return *item, true
}

// list returns a single snapshot so answering on another device cannot
// put the same item in both the pending and the settled list.
func (t *transferStore) list(session string, includeAnswers bool) ([]transferApproval, map[string]string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.prune(time.Now())
	var out []transferApproval
	var answers map[string]string
	for id, item := range t.items {
		if session != "" && item.Session != session {
			continue
		}
		if item.Status == "pending" {
			out = append(out, *item)
		} else if includeAnswers && session != "" {
			if answers == nil {
				answers = map[string]string{}
			}
			answers[id] = item.Status
		}
	}
	slices.SortFunc(out, func(a, b transferApproval) int { return a.Created.Compare(b.Created) })
	return out, answers
}

func (t *transferStore) pending(session string) []transferApproval {
	items, _ := t.list(session, false)
	return items
}

// Remove grants together with either owner. Re-registering the directory
// must not restore an approval made before it was detached.
func (t *transferStore) forget(session, project, workspace string) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var changed []string
	for id, item := range t.items {
		if item.Session == session || slices.ContainsFunc(item.Items, func(p transferPart) bool {
			return (p.Kind == "session" && p.Value == session) || p.Target == project && (workspace == "" || p.SourceWorkspace == workspace)
		}) {
			changed = append(changed, item.Session)
			delete(t.items, id)
		}
	}
	return changed
}

func (s *State) transferChangedLocked(key string) {
	if row, ok := s.sessions[key]; ok {
		s.progressOf(row, time.Now().UnixMilli())
		s.showProgress(key)
	}
	s.emit("", "boundary", obj{"session": key, "transfer": true})
}

func (s *State) transferChanged(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.transferChangedLocked(key)
}

// describeTransfer never reads a file. A session result is inspected on
// the Daemon to describe precisely how much of its last reply would fit.
// Its fingerprint includes the omitted suffix so edits require new consent.
func (s *State) describeTransfer(ctx context.Context, ref nativeReference, from referenceSource) (transferPart, obj, error) {
	project, ws, source := from.project, from.workspace, from.session
	part := transferPart{Kind: ref.Kind, Value: from.value, SourceWorkspace: ws.ID, Target: project.ID, TargetName: project.Name, SourceName: source.Title, selection: ref}
	var file obj
	var err error
	if ref.Kind == "file" {
		part.Bytes, part.stamp, err = inspectReference(ws.Directory, part.Value)
		part.Included = part.Bytes
	} else {
		file, err = s.sessionResult(ctx, source, &part)
	}
	part.digest = handoffDigest([]any{ws.Directory, source.storedKey(), part.stamp})
	return part, file, err
}

func (s *State) transferCurrent(ctx context.Context, row Session, item transferApproval) error {
	for _, part := range item.Items {
		from, ok := s.resolveCrossRefTarget(row, part.selection)
		if ok && from.project.ID != row.Project {
			current, _, err := s.describeTransfer(ctx, part.selection, from)
			if err == nil && current == part {
				continue
			}
			var problem *referenceProblem
			if errors.As(err, &problem) {
				return problem
			}
		}
		if part.Kind == "file" {
			return referenceFailure(part.Value, errWorkspaceChanged)
		}
		return errors.New("전달할 세션 결과가 변경되었거나 확인할 수 없습니다. 다시 선택하고 새로 승인을 요청하세요.")
	}
	return nil
}

// nativeInput is Provider.nativeInput for row, with the references to other
// Workspaces resolved here: a file of another Workspace of row's Project,
// the result of a session of row's Project, and, once approved, either of
// another Project. Resolve files even for the session's own Workspace:
// the selected path can belong to a separately registered child Project.
func (s *State) nativeInput(ctx context.Context, p *Provider, row Session, opt nativePromptOptions, request, text, attachmentHash string, partialResults *int) (obj, string, error) {
	own := opt
	own.References = nil
	if len(opt.Grants) > 8 || opt.Consent != "" && (len(opt.Grants) != 1 || opt.Consent != sendOnce && opt.Consent != sendRemember) {
		return nil, "", errNativeInput
	}
	var files []any
	var foreign []transferPart
	var pending []deferredReference
	for _, ref := range opt.References {
		if ref.Kind != "session" && ref.Kind != "file" && ref.Workspace == p.workspaceID {
			own.References = append(own.References, ref)
			continue
		}
		if !p.manageSessions || len(opt.References) > referenceLimit || ref.Value == "" || ref.Kind != "file" && ref.Kind != "session" {
			return nil, "", errNativeInput
		}
		from, ok := s.resolveCrossRefTarget(row, ref)
		if !ok {
			return nil, "", errNativeInput
		}
		project, ws := from.project, from.workspace
		if project.ID == row.Project && ref.Kind == "file" {
			if ws.ID == p.workspaceID {
				if ws.Directory != p.workspace {
					return nil, "", referenceFailure(ref.Value, errWorkspaceChanged)
				}
				own.References = append(own.References, nativeReference{Kind: "file", Workspace: ws.ID, Value: from.value})
				continue
			}
			file, err := nativeFileReference(ws.Directory, from.value, "")
			if err != nil {
				return nil, "", err
			}
			files = append(files, file)
			continue
		}
		part, file, err := s.describeTransfer(ctx, ref, from)
		if err != nil {
			if s.transfers.invalidateApproved(row.Key, request, opt.Grants) {
				s.transferChanged(row.Key)
			}
			return nil, "", err
		}
		if part.Partial {
			*partialResults++
		}
		if project.ID != row.Project {
			foreign = append(foreign, part)
			if ref.Kind == "file" {
				pending = append(pending, deferredReference{len(files), part, ws.Directory})
			}
		}
		files = append(files, file)
	}
	// A pending transfer cannot silently become a local attachment when
	// a nested registration is removed between approval and submission.
	if len(opt.Grants) > 0 && len(foreign) == 0 {
		return nil, "", &referenceProblem{http.StatusConflict, "전달할 자료의 소속이 변경되었습니다. 다시 선택하세요."}
	}
	body, command, err := p.nativeInput(ctx, own)
	if err != nil || len(files) == 0 {
		return body, command, err
	}
	if len(foreign) > 0 {
		stamps := make([]string, len(foreign))
		for i, part := range foreign {
			stamps[i] = part.digest
		}
		message := transferApproval{
			Session: row.Key, request: request, Preview: clippedText(text, 160),
			signature: handoffDigest([]any{row.storedKey(), row.Project, row.Workspace, row.Model, row.Agent, row.Variant, text, attachmentHash, opt.Delivery, opt.References, foreign, stamps, body, files}),
		}
		if err := s.allowedToSend(ctx, row, opt, message, foreign); err != nil {
			return nil, "", err
		}
		if err := s.fillApprovedFiles(ctx, row, pending, files); err != nil {
			return nil, "", err
		}
	}
	body["files"] = append(rows(body["files"]), files...)
	return body, command, nil
}

// allowedToSend lets the parts of a message that are of other Projects through
// when the user allows them: for good, for this message, or in it. Of the rest it
// asks the user, and the message is refused with the approval to answer.
func (s *State) allowedToSend(ctx context.Context, row Session, opt nativePromptOptions, message transferApproval, foreign []transferPart) error {
	if opt.Consent == sendRemember {
		if shown := s.transfers.shown(opt.Grants[0], message); len(shown) > 0 {
			if err := s.allowAccess(ctx, row.Project, accessSend, shown...); err != nil {
				return errSendUnsaved
			}
		}
	}
	for _, part := range foreign {
		if !s.projectScope.allowed(row.Project, part.Target, accessSend) {
			message.Items = append(message.Items, part)
		}
	}
	if s.transfers.take(opt.Grants, message, opt.Consent != "") {
		s.transferChanged(row.Key)
		return nil
	}
	if len(message.Items) == 0 {
		return nil
	}
	first := message.Items[0]
	message.Kind, message.Value, message.SourceWorkspace, message.SourceName = first.Kind, first.Value, first.SourceWorkspace, first.SourceName
	message.Target, message.TargetName = first.Target, first.TargetName
	id, err := s.transfers.ask(message, s.transferChanged)
	if err != nil {
		return err
	}
	s.transferChanged(row.Key)
	return &boundaryRefusal{id}
}

type referenceSource struct {
	project   Project
	workspace Workspace
	session   Session
	value     string
}

// The picker can start from an ancestor Workspace. Bind the preview and
// the eventual read to the nearest registered owner of the chosen path.
// Directories are canonical registrations. The restricted Workspace reader
// rejects symlinks, so there is no link traversal to resolve here.
func (s *State) resolveCrossRefTarget(row Session, ref nativeReference) (referenceSource, bool) {
	if ref.Workspace == "" || ref.Kind == "file" && !validReviewPath(ref.Value) {
		return referenceSource{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var from referenceSource
	for _, project := range s.projects {
		if ws, ok := project.workspace(ref.Workspace); ok {
			from = referenceSource{project: project, workspace: ws, value: ref.Value}
			break
		}
	}
	if from.workspace.ID == "" {
		return referenceSource{}, false
	}
	if ref.Kind == "session" {
		source := s.sessions[ref.Value]
		if source.Key == "" || source.Key == row.Key || source.Workspace != from.workspace.ID || source.Project != from.project.ID {
			return referenceSource{}, false
		}
		from.session = source
		return from, true
	}
	path := filepath.Join(from.workspace.Directory, ref.Value)
	for _, project := range s.projects {
		for _, ws := range project.Workspaces {
			if len(ws.Directory) > len(from.workspace.Directory) {
				if relative, nested := strings.CutPrefix(path, ws.Directory+"/"); nested {
					from = referenceSource{project: project, workspace: ws, value: relative}
				}
			}
		}
	}
	return from, true
}

func (t *transferStore) invalidateApproved(session, request string, grants []string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	changed := false
	for _, id := range grants {
		item := t.items[id]
		if item != nil && item.Session == session && item.request == request && item.Status == "approved" {
			item.Status = "changed"
			changed = true
		}
	}
	return changed
}

const partialResultNote = "[세션 결과 일부 · 256 KiB 한도로 뒷부분을 생략했습니다.]\n\n"

// sessionResult is the last assistant message of source, up to
// sessionResultLimit, as a file part.
func (s *State) sessionResult(ctx context.Context, source Session, part *transferPart) (obj, error) {
	// A result that cannot be read is refused like any other reference
	// that cannot be taken.
	scoped, _ := s.projectScopeTarget(source.Key)
	if scoped == nil {
		return nil, errNativeInput
	}
	messages, err := scoped.messages(ctx, source.Native)
	if err != nil {
		return nil, errNativeInput
	}
	text := ""
	for _, message := range slices.Backward(messages) {
		if message.Role == "assistant" && strings.TrimSpace(message.Text) != "" {
			text = message.Text
			break
		}
	}
	if text == "" {
		return nil, errNativeInput
	}
	part.Bytes = int64(len(text))
	part.Included = part.Bytes
	part.stamp = handoffDigest(text)
	label := "세션 결과 - "
	if len(text) > sessionResultLimit {
		label = "세션 결과 일부 - "
		cut := sessionResultLimit - len(partialResultNote)
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		part.Partial = true
		part.Included = int64(cut)
		text = partialResultNote + text[:cut]
	}
	title := strings.TrimSpace(source.Title)
	if title == "" {
		title = source.Native
	}
	return obj{"name": label + title + ".md", "uri": "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte(text))}, nil
}

// refuseBoundary answers a prompt refused for its approval.
func refuseBoundary(w http.ResponseWriter, err error) bool {
	var problem *referenceProblem
	if errors.As(err, &problem) {
		http.Error(w, problem.message, problem.status)
		return true
	}
	if errors.Is(err, errSendUnsaved) {
		refuseWithCode(w, codeAccessUnsaved, err.Error(), http.StatusConflict)
		return true
	}
	var refusal *boundaryRefusal
	if !errors.As(err, &refusal) {
		return false
	}
	w.Header().Set("Ez-Approval", refusal.approval)
	refuseWithCode(w, codeProjectBoundary, errProjectBoundary.Error(), http.StatusConflict)
	return true
}

func (s *State) transferRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/sessions/{key}/boundary", func(w http.ResponseWriter, r *http.Request) {
		row, p := s.sessionLookup(w, r)
		if p == nil {
			return
		}
		pending, settled := s.transfers.list(row.Key, true)
		if pending == nil {
			pending = []transferApproval{}
		}
		writeJSON(w, obj{"transfers": pending, "settled": settled})
	})
	mux.HandleFunc("GET /api/sessions/{key}/boundary/{id}", func(w http.ResponseWriter, r *http.Request) {
		row, p := s.sessionLookup(w, r)
		if p == nil {
			return
		}
		item, ok := s.transfers.get(row.Key, r.PathValue("id"))
		if !ok {
			http.Error(w, "이미 처리되었거나 만료된 요청입니다.", http.StatusNotFound)
			return
		}
		writeJSON(w, item)
	})
	mux.HandleFunc("POST /api/sessions/{key}/boundary/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Action string
			Count  int
		}
		if !input(w, r, &in) {
			return
		}
		if in.Action != "once" && in.Action != "reject" {
			http.Error(w, "사용할 수 없는 응답입니다", http.StatusBadRequest)
			return
		}
		row, p := s.sessionLookup(w, r)
		if p == nil {
			return
		}
		id := r.PathValue("id")
		if in.Action == "once" {
			current, ok := s.transfers.get(row.Key, id)
			if !ok || current.Status != "pending" || len(current.Items) > 1 && len(current.Items) != in.Count {
				http.Error(w, "요청한 항목을 다시 확인하세요.", http.StatusConflict)
				return
			}
			if err := s.transferCurrent(r.Context(), row, current); err != nil {
				if _, changed := s.transfers.answer(row.Key, id, "changed"); changed {
					s.transferChanged(row.Key)
				}
				http.Error(w, err.Error(), http.StatusConflict)
				return
			}
		}
		item, ok := s.transfers.answer(row.Key, id, in.Action)
		if !ok {
			http.Error(w, "이미 처리되었거나 만료된 요청입니다.", http.StatusConflict)
			return
		}
		s.transferChanged(row.Key)
		writeJSON(w, item)
	})
}
