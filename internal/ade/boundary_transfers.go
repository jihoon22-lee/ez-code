package ade

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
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
// sent again naming the approval (Grants) is taken once.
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

// errProjectBoundary is the refusal of a prompt whose reference needs the
// user's approval first (codeProjectBoundary); boundaryRefusal carries the
// approval.
var errProjectBoundary = errors.New("다른 Project의 내용을 이 세션으로 보내려면 먼저 허락해야 합니다. 요청을 확인하세요.")

type boundaryRefusal struct{ approval string }

func (e *boundaryRefusal) Error() string { return errProjectBoundary.Error() }
func (e *boundaryRefusal) Is(target error) bool {
	return target == errProjectBoundary
}

// transferApproval is one transfer the user is asked about.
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
	Target     string `json:"target"`
	TargetName string `json:"targetName"`
	SourceName string `json:"sourceName,omitempty"`
	// Status is pending, approved (once), rejected or used.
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

// ask returns the pending approval for this reference of session, opening
// one when there is none.
func (t *transferStore) ask(item transferApproval) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := time.Now()
	if t.items == nil {
		t.items = map[string]*transferApproval{}
	}
	t.prune(now)
	for id, open := range t.items {
		if open.Status == "pending" && open.Session == item.Session && open.Kind == item.Kind && open.Value == item.Value && open.SourceWorkspace == item.SourceWorkspace {
			return id, nil
		}
	}
	if len(t.items) >= transferLimit {
		return "", errors.New("확인을 기다리는 전송 요청이 너무 많습니다. 요청에 답한 뒤 다시 시도하세요.")
	}
	item.ID, item.Status, item.Created, item.expires = "bt_"+token()[:24], "pending", now, now.Add(transferLife)
	t.items[item.ID] = &item
	return item.ID, nil
}

// use takes the approved approval, among ids, for this reference of
// session; each can be used once.
func (t *transferStore) use(ids []string, ref transferApproval) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.prune(time.Now())
	for _, id := range ids {
		item := t.items[id]
		if item != nil && item.Status == "approved" && item.Session == ref.Session && item.Kind == ref.Kind && item.Value == ref.Value && item.SourceWorkspace == ref.SourceWorkspace {
			item.Status = "used"
			return true
		}
	}
	return false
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
	}
	return *item, true
}

func (t *transferStore) pending(session string) []transferApproval {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.prune(time.Now())
	out := []transferApproval{}
	for _, item := range t.items {
		if item.Session == session && item.Status == "pending" {
			out = append(out, *item)
		}
	}
	slices.SortFunc(out, func(a, b transferApproval) int { return a.Created.Compare(b.Created) })
	return out
}

// nativeInput is Provider.nativeInput for row, with the references to other
// Workspaces resolved here: a file of another Workspace of row's Project,
// the result of a session of row's Project, and, once approved, either of
// another Project. References to row's own Workspace are left to p.
func (s *State) nativeInput(ctx context.Context, p *Provider, row Session, opt nativePromptOptions) (obj, string, error) {
	own := opt
	own.References = nil
	var files []any
	if len(opt.Grants) > 8 {
		return nil, "", errNativeInput
	}
	for _, ref := range opt.References {
		if ref.Kind != "session" && ref.Workspace == p.workspaceID {
			own.References = append(own.References, ref)
			continue
		}
		if !p.manageSessions || len(opt.References) > 8 || ref.Value == "" || ref.Kind != "file" && ref.Kind != "session" {
			return nil, "", errNativeInput
		}
		file, err := s.crossReference(ctx, row, ref, opt.Grants)
		if err != nil {
			return nil, "", err
		}
		files = append(files, file)
	}
	body, command, err := p.nativeInput(ctx, own)
	if err != nil || len(files) == 0 {
		return body, command, err
	}
	body["files"] = append(rows(body["files"]), files...)
	return body, command, nil
}

// crossReference reads one reference beyond the session's own Workspace,
// or refuses it with the approval it needs.
func (s *State) crossReference(ctx context.Context, row Session, ref nativeReference, grants []string) (obj, error) {
	s.mu.Lock()
	var source Session
	if ref.Kind == "session" {
		source = s.sessions[ref.Value]
	}
	var project Project
	var ws Workspace
	found := false
	for _, candidate := range s.projects {
		if w, ok := candidate.workspace(ref.Workspace); ok && ref.Workspace != "" {
			project, ws, found = candidate, w, true
			break
		}
	}
	s.mu.Unlock()
	if !found || ref.Kind == "session" && (source.Key == "" || source.Key == row.Key || source.Workspace != ws.ID || source.Project != project.ID) {
		return nil, errNativeInput
	}
	if project.ID != row.Project {
		item := transferApproval{Session: row.Key, Kind: ref.Kind, Value: ref.Value, SourceWorkspace: ws.ID, Target: project.ID, TargetName: project.Name, SourceName: source.Title}
		if !s.transfers.use(grants, item) {
			id, err := s.transfers.ask(item)
			if err != nil {
				return nil, err
			}
			s.mu.Lock()
			s.emit("", "boundary", obj{"session": row.Key})
			s.mu.Unlock()
			return nil, &boundaryRefusal{id}
		}
	}
	if ref.Kind == "file" {
		return nativeFileReference(ws.Directory, ref.Value)
	}
	return s.sessionResult(ctx, source)
}

// sessionResult is the last assistant message of source, up to
// sessionResultLimit, as a file part.
func (s *State) sessionResult(ctx context.Context, source Session) (obj, error) {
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
	if len(text) > sessionResultLimit {
		cut := sessionResultLimit
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut]
	}
	title := strings.TrimSpace(source.Title)
	if title == "" {
		title = source.Native
	}
	return obj{"name": "세션 결과 - " + title + ".md", "uri": "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte(text))}, nil
}

// refuseBoundary answers a prompt refused for its approval.
func refuseBoundary(w http.ResponseWriter, err error) bool {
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
		writeJSON(w, obj{"transfers": s.transfers.pending(row.Key)})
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
		var in struct{ Action string }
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
		item, ok := s.transfers.answer(row.Key, r.PathValue("id"), in.Action)
		if !ok {
			http.Error(w, "이미 처리되었거나 만료된 요청입니다.", http.StatusConflict)
			return
		}
		s.mu.Lock()
		s.emit("", "boundary", obj{"session": row.Key})
		s.mu.Unlock()
		writeJSON(w, item)
	})
}
