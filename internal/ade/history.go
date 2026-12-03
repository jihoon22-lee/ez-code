package ade

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	defaultHistoryLimit = 60
	maxHistoryLimit     = 100
	maxHistoryCursor    = 8192
)

var errHistoryCursor = errors.New("native history cursor is no longer available")

type historyCursor struct {
	Native string
	Anchor string
}

type historyContext struct {
	Generation string
	Key        string
	Project    string
	Workspace  string
	Directory  string
	Provider   string
	Epoch      string
	Session    string
}

func (scope historyContext) cursorContext() []byte {
	payload, _ := json.Marshal(scope)
	return append([]byte("ez-code/session-history/1\x00"), payload...)
}

func (scope historyContext) sealCursor(aead cipher.AEAD, cursor historyCursor) (string, error) {
	if aead == nil {
		return "", errors.New("history cursor encryption is unavailable")
	}
	secret, err := json.Marshal(cursor)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return "", err
	}
	value := base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, secret, scope.cursorContext()))
	if len(value) > maxHistoryCursor {
		return "", errors.New("history cursor is too long")
	}
	return value, nil
}

func (scope historyContext) readCursor(aead cipher.AEAD, value string) (historyCursor, bool) {
	if value == "" {
		return historyCursor{}, true
	}
	if aead == nil || len(value) > maxHistoryCursor {
		return historyCursor{}, false
	}
	envelope, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(envelope) <= aead.NonceSize() {
		return historyCursor{}, false
	}
	nonce := envelope[:aead.NonceSize()]
	payload, err := aead.Open(nil, nonce, envelope[len(nonce):], scope.cursorContext())
	if err != nil {
		return historyCursor{}, false
	}
	var cursor historyCursor
	if err = json.Unmarshal(payload, &cursor); err != nil || !historyNativeCursor(cursor.Native) || !historyMessageID(cursor.Anchor) {
		return historyCursor{}, false
	}
	return cursor, true
}

func historyNativeCursor(value string) bool {
	return value != "" && len(value) <= 4096 && strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) == -1
}

func historyMessageID(id string) bool {
	return id != "" && len(id) <= 512 && id != "." && id != ".." && !strings.ContainsAny(id, "/\\") &&
		strings.IndexFunc(id, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) == -1
}

func (p *Provider) historyItemID(item obj, session string) string {
	if p.v2() {
		if owner, present := item["sessionID"]; present && owner != session {
			return ""
		}
		return str(item["id"])
	}
	info := object(item["info"])
	if info["sessionID"] != session {
		return ""
	}
	id := str(info["id"])
	for _, value := range rows(item["parts"]) {
		part := object(value)
		if owner, present := part["sessionID"]; present && owner != session {
			return ""
		}
		if parent, present := part["messageID"]; present && parent != id {
			return ""
		}
	}
	return id
}

func (p *Provider) historyPage(ctx context.Context, session string, cursor historyCursor, limit int, timeline bool) ([]historyMessage, historyCursor, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	path := p.sessionPath(session) + "/message"
	query := url.Values{"limit": {strconv.Itoa(limit)}}
	if p.v2() {
		if cursor.Native == "" {
			query.Set("order", "desc")
		} else {
			query.Set("cursor", cursor.Native)
		}
	} else if cursor.Native != "" {
		query.Set("before", cursor.Native)
	}
	response, err := p.request(ctx, http.MethodGet, path+"?"+query.Encode(), nil)
	if err != nil {
		if cursor.Native != "" && nativeStatus(err) == http.StatusBadRequest {
			return nil, historyCursor{}, errHistoryCursor
		}
		return nil, historyCursor{}, err
	}
	defer response.Body.Close()
	var value any
	if err := json.NewDecoder(io.LimitReader(response.Body, 32<<20)).Decode(&value); err != nil {
		return nil, historyCursor{}, errors.New("invalid native history response")
	}
	items, ok := p.unwrap(value).([]any)
	if !ok || len(items) > limit {
		return nil, historyCursor{}, errors.New("invalid native history page")
	}

	var older historyCursor
	if p.v2() {
		cursorFields := object(object(value)["cursor"])
		if cursorFields == nil {
			return nil, historyCursor{}, errors.New("invalid native history continuation")
		}
		if candidate := cursorFields["next"]; candidate != nil {
			next, ok := candidate.(string)
			if !ok || !historyNativeCursor(next) {
				return nil, historyCursor{}, errors.New("invalid native history continuation")
			}
			if len(items) == limit {
				older.Native = next
			}
		}
		if len(items) == 0 && cursor.Native != "" {
			// V2 returns an empty page both at EOF and if the anchor was
			// deleted. Only the latter invalidates an otherwise valid cursor.
			if _, err := p.nativeMessage(ctx, session, cursor.Anchor); err != nil {
				if nativeStatus(err) == http.StatusNotFound {
					return nil, historyCursor{}, errHistoryCursor
				}
				return nil, historyCursor{}, err
			}
		}
		slices.Reverse(items)
	} else {
		older.Native, err = v1HistoryCursor(response.Header, path)
		if err != nil {
			return nil, historyCursor{}, err
		}
	}
	if older.Native != "" {
		if len(items) == 0 || older.Native == cursor.Native {
			return nil, historyCursor{}, errors.New("invalid native history continuation")
		}
		older.Anchor = p.historyItemID(object(items[0]), session)
	}
	messages := []historyMessage{}
	positions := map[string]int{}
	for _, value := range items {
		item := object(value)
		id := p.historyItemID(item, session)
		if !historyMessageID(id) {
			return nil, historyCursor{}, errors.New("invalid native history message ownership")
		}
		if message, visible := p.conversationMessage(item, timeline); visible {
			if i, found := positions[id]; found {
				messages[i] = message
			} else {
				positions[id] = len(messages)
				messages = append(messages, message)
			}
		}
	}
	return messages, older, nil
}

// V1 sends the same cursor in both headers. Use the legacy Link only as
// a source for the opaque token, never as a request URL.
func v1HistoryCursor(headers http.Header, path string) (string, error) {
	const invalid = "invalid native history continuation"
	if cursor := headers.Get("X-Next-Cursor"); cursor != "" {
		if !historyNativeCursor(cursor) {
			return "", errors.New(invalid)
		}
		return cursor, nil
	}
	for _, header := range headers.Values("Link") {
		for _, link := range strings.Split(header, ",") {
			urlPart, attributes, found := strings.Cut(strings.TrimSpace(link), ">")
			if !found || !strings.HasPrefix(urlPart, "<") {
				continue
			}
			attrs := strings.Split(attributes, ";")
			next := slices.ContainsFunc(attrs, func(attr string) bool {
				name, value, ok := strings.Cut(strings.TrimSpace(attr), "=")
				return ok && strings.EqualFold(name, "rel") && strings.Trim(value, `"`) == "next"
			})
			if !next {
				continue
			}
			address, err := url.Parse(urlPart[1:])
			if err != nil || address.EscapedPath() != path || address.User != nil || address.Fragment != "" ||
				(address.Scheme != "" && address.Scheme != "http" && address.Scheme != "https") {
				return "", errors.New(invalid)
			}
			query, err := url.ParseQuery(address.RawQuery)
			if err != nil || len(query["before"]) != 1 || !historyNativeCursor(query.Get("before")) {
				return "", errors.New(invalid)
			}
			return query.Get("before"), nil
		}
	}
	return "", nil
}

func (s *State) historyReady(key string) (historyContext, *Provider, cipher.AEAD, uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row := s.sessions[key]
	p := s.providers[row.Provider]
	workspace, registered := s.projects[row.Project].workspace(row.Workspace)
	if row.Key != key || p == nil || !registered || workspace.ID != row.Workspace ||
		!historyMessageID(row.Native) || !s.importAllows(workspace.ID, p.ID, row.Native) {
		return historyContext{}, nil, nil, 0, false
	}
	scope := historyContext{
		Generation: s.generation, Key: key, Project: row.Project, Workspace: workspace.ID, Directory: workspace.Directory,
		Provider: p.ID, Epoch: p.epoch, Session: row.Native,
	}
	return scope, p, s.imports.cursor, s.revision, s.health[p.ID].API
}

func (s *State) historyCurrent(scope historyContext, p *Provider) bool {
	current, currentProvider, _, _, _ := s.historyReady(scope.Key)
	return currentProvider == p && current == scope
}

func historyQuery(r *http.Request) (int, string, bool) {
	limit := defaultHistoryLimit
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return 0, "", false
	}
	for key, values := range query {
		if len(values) != 1 || key != "cursor" && key != "limit" && !(key == "timeline" && values[0] == "1") {
			return 0, "", false
		}
	}
	if query.Has("limit") {
		limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 1 || limit > maxHistoryLimit {
			return 0, "", false
		}
	}
	return limit, query.Get("cursor"), true
}

func (s *State) historyRoutes(mux *http.ServeMux) {
	stale := func(w http.ResponseWriter) {
		http.Error(w, "대화 기록이 변경되었습니다. 최신 기록을 다시 불러오세요.", http.StatusConflict)
	}
	mux.HandleFunc("GET /api/sessions/{key}/messages", func(w http.ResponseWriter, r *http.Request) {
		limit, opaque, ok := historyQuery(r)
		if !ok {
			http.Error(w, "대화 기록 조회 범위를 확인하세요.", http.StatusBadRequest)
			return
		}
		scope, p, aead, revision, online := s.historyReady(r.PathValue("key"))
		if p == nil {
			http.NotFound(w, r)
			return
		}
		cursor, ok := scope.readCursor(aead, opaque)
		if !ok {
			stale(w)
			return
		}
		if !online {
			writeJSON(w, obj{"messages": []Message{}, "revision": revision, "epoch": scope.Epoch, "offline": true})
			return
		}
		provider := p.inWorkspace(scope.Project, Workspace{ID: scope.Workspace, Directory: scope.Directory})
		messages, older, err := provider.historyPage(r.Context(), scope.Session, cursor, limit, r.URL.Query().Get("timeline") == "1")
		if !s.historyCurrent(scope, p) || errors.Is(err, errHistoryCursor) {
			stale(w)
			return
		}
		if err != nil {
			if nativeStatus(err) == http.StatusNotFound {
				http.NotFound(w, r)
			} else {
				nativeError(w, err)
			}
			return
		}
		result := obj{"messages": messages, "revision": revision, "epoch": scope.Epoch}
		if older.Native != "" {
			sealed, err := scope.sealCursor(aead, older)
			if err != nil {
				http.Error(w, "이전 기록의 조회 위치를 저장할 수 없습니다.", http.StatusInternalServerError)
				return
			}
			result["older"] = sealed
		}
		writeJSON(w, result)
	})
	mux.HandleFunc("GET /api/sessions/{key}/messages/{messageID}", func(w http.ResponseWriter, r *http.Request) {
		scope, p, _, revision, online := s.historyReady(r.PathValue("key"))
		id := r.PathValue("messageID")
		if p == nil || !historyMessageID(id) {
			http.NotFound(w, r)
			return
		}
		if !online {
			http.Error(w, "Provider가 오프라인입니다.", http.StatusServiceUnavailable)
			return
		}
		provider := p.inWorkspace(scope.Project, Workspace{ID: scope.Workspace, Directory: scope.Directory})
		item, err := provider.nativeMessage(r.Context(), scope.Session, id)
		if !s.historyCurrent(scope, p) {
			stale(w)
			return
		}
		if err != nil {
			if nativeStatus(err) == http.StatusNotFound {
				http.NotFound(w, r)
			} else {
				nativeError(w, err)
			}
			return
		}
		message, visible := provider.conversationMessage(item, r.URL.Query().Get("timeline") == "1")
		if !visible {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, obj{"message": message, "revision": revision, "epoch": scope.Epoch})
	})
}
