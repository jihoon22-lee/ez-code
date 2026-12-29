package ade

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"time"
)

// The pins and composer drafts a user's browsers share.
//
// Each browser keeps its own copy and renders from it. The Daemon holds one
// more, and a browser treats it as it treats another tab: it sends what the
// user edited there and takes over what changed elsewhere (see
// web/src/lib/shared-sync.ts). Two things make that safe against answers
// that arrive late:
//
//   - every change gets a revision greater than any given before, for drafts
//     and pins together;
//   - a cleared draft and a removed pin stay as rows with an empty value, so
//     that "it was cleared" is newer than the text it cleared. A row goes
//     only with its session (purgedSessionTables).
//
// A draft is text the user has not sent. It is stored in the registry and so
// is part of a store backup; it is written to no log, diagnostics event,
// telemetry span or stream event.

const (
	sharedDrafts = "draft"
	sharedPins   = "pin"
	// sharedDraftBytes is the longest draft kept. A longer one stays in the
	// browser that holds it.
	sharedDraftBytes = 128 << 10
	// sharedKeys is how many sessions may have a row of one kind. Rows go
	// with their sessions, so this is reached only by an instance with more
	// sessions than that carrying a draft or a pin each.
	sharedKeys = 4096
)

var (
	errSharedFull = errors.New("공유할 수 있는 항목 수를 넘었습니다.")
)

// sharedValue is one row: a draft's text, or "1" for a pin; "" when cleared.
type sharedValue struct {
	Session       string
	Value         string
	Revision      int64
	HasReferences bool
}

// sharedRevisionFloor is the wall clock in microseconds. A revision is the
// greater of it and one more than the newest row's, so a revision given after
// a restart, or after a rollback restored an older registry, is still greater
// than any a browser has seen. It stays below 2^53 until the year 2255.
func sharedRevisionFloor() int64 { return time.Now().UnixMicro() }

// writeShared stores value for one session under kind and returns the row's
// revision. With ifAbsent it writes only when the session has no row of that
// kind, and reports whether it did; the revision is then the existing row's.
// The statement is one write, so two writers cannot be given one revision.
func (r *projectRegistry) writeShared(ctx context.Context, kind, session, value string, ifAbsent bool) (revision int64, taken bool, err error) {
	return r.writeSharedValue(ctx, kind, session, value, ifAbsent, false)
}

func (r *projectRegistry) writeSharedValue(ctx context.Context, kind, session, value string, ifAbsent, hasReferences bool) (revision int64, taken bool, err error) {
	conflict := "DO UPDATE SET value=excluded.value, revision=excluded.revision, updated=excluded.updated, has_references=excluded.has_references"
	if ifAbsent {
		conflict = "DO NOTHING"
	}
	now := time.Now()
	err = r.db.QueryRowContext(ctx, `INSERT INTO shared_values(kind,session,value,revision,updated,has_references)
		SELECT ?1,?2,?3, max(?4, 1+coalesce((SELECT max(revision) FROM shared_values),0)), ?5, ?7
		WHERE EXISTS(SELECT 1 FROM shared_values WHERE kind=?1 AND session=?2)
			OR (SELECT count(*) FROM shared_values WHERE kind=?1) < ?6
		ON CONFLICT(kind,session) `+conflict+` RETURNING revision`,
		kind, session, value, sharedRevisionFloor(), now.UnixMilli(), sharedKeys, hasReferences).Scan(&revision)
	if err == nil {
		return revision, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	// Nothing was written: the row was there already (an offer), or there is
	// no room for a new one.
	err = r.db.QueryRowContext(ctx, "SELECT revision FROM shared_values WHERE kind=? AND session=?", kind, session).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, errSharedFull
	}
	return revision, false, err
}

// dropSharedRevision removes only the single row written at revision for kind,
// preventing a transient unregister/reload race from wiping pins or prior drafts.
func (r *projectRegistry) dropSharedRevision(ctx context.Context, kind, session string, revision int64) error {
	_, err := r.db.ExecContext(ctx, "DELETE FROM shared_values WHERE kind=? AND session=? AND revision=?", kind, session, revision)
	return err
}

// listShared lists the rows of one kind; of one session only when session is not "".
func (r *projectRegistry) listShared(ctx context.Context, kind, session string) ([]sharedValue, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT session,value,revision,has_references FROM shared_values WHERE kind=?1 AND (?2='' OR session=?2) ORDER BY session", kind, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []sharedValue{}
	for rows.Next() {
		var v sharedValue
		if err = rows.Scan(&v.Session, &v.Value, &v.Revision, &v.HasReferences); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type sharedDraftRow struct {
	Session       string `json:"session"`
	Text          string `json:"text"`
	HasReferences bool   `json:"hasReferences,omitempty"`
	Revision      int64  `json:"revision"`
}

type sharedPinRow struct {
	Session  string `json:"session"`
	Pinned   bool   `json:"pinned"`
	Revision int64  `json:"revision"`
}

func (s *State) sharedRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/shared", func(w http.ResponseWriter, r *http.Request) {
		// ?session= reads one session's rows: what a browser reads after a
		// `shared` event about a draft with text (shared-state-v2).
		session := r.URL.Query().Get("session")
		if session != "" {
			s.mu.Lock()
			if row, ok := s.sessions[session]; ok {
				session = row.storedKey()
			} else {
				id, _, _ := splitSessionKey(session)
				if p := s.providers[id]; p != nil {
					session = p.storedKey(session)
				}
			}
			s.mu.Unlock()
		}
		drafts, err := s.registry.listShared(r.Context(), sharedDrafts, session)
		var pins []sharedValue
		if err == nil {
			pins, err = s.registry.listShared(r.Context(), sharedPins, session)
		}
		if err != nil {
			refuseWithCode(w, codeStoreUnavailable, "공유한 초안과 고정을 읽지 못했습니다.", http.StatusServiceUnavailable)
			return
		}
		out := struct {
			Stores map[string]string `json:"stores,omitempty"`
			Drafts []sharedDraftRow  `json:"drafts"`
			Pins   []sharedPinRow    `json:"pins"`
		}{make(map[string]string), make([]sharedDraftRow, 0, len(drafts)), make([]sharedPinRow, 0, len(pins))}
		s.mu.Lock()
		for id, p := range s.providers {
			out.Stores[id] = p.storageScope
		}
		for _, v := range drafts {
			public, ok := s.visibleSharedKey(v.Session)
			if !ok {
				continue
			}
			out.Drafts = append(out.Drafts, sharedDraftRow{Session: public, Text: v.Value, Revision: v.Revision, HasReferences: v.HasReferences})
		}
		for _, v := range pins {
			public, ok := s.visibleSharedKey(v.Session)
			if !ok {
				continue
			}
			out.Pins = append(out.Pins, sharedPinRow{public, v.Value != "", v.Revision})
		}
		s.mu.Unlock()
		// A draft is the user's unsent text: no cache keeps it.
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, out)
	})
	mux.HandleFunc("PUT /api/sessions/{key}/draft", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Text          string `json:"text"`
			HasReferences bool   `json:"hasReferences,omitempty"`
			IfAbsent      bool   `json:"ifAbsent"`
		}
		// JSON may write one byte of text as six.
		if !inputLimit(w, r, &in, 6*sharedDraftBytes+4096) {
			return
		}
		if len(in.Text) > sharedDraftBytes {
			http.Error(w, "초안이 너무 길어 다른 기기와 공유하지 않습니다.", http.StatusRequestEntityTooLarge)
			return
		}
		s.putSharedAfter(w, r, sharedDrafts, in.Text, in.IfAbsent, in.HasReferences, nil)
	})
	mux.HandleFunc("PUT /api/sessions/{key}/pin", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Pinned   bool `json:"pinned"`
			IfAbsent bool `json:"ifAbsent"`
		}
		if !input(w, r, &in) {
			return
		}
		value := ""
		if in.Pinned {
			value = "1"
		}
		s.putSharedAfter(w, r, sharedPins, value, in.IfAbsent, false, nil)
	})
}

// checked lets tests interleave session removal with the database write.
func (s *State) putSharedAfter(w http.ResponseWriter, r *http.Request, kind, value string, ifAbsent, hasReferences bool, checked func()) {
	key := r.PathValue("key")
	s.mu.Lock()
	row, known := s.sessions[key]
	provider, _, _ := splitSessionKey(key)
	p := s.providers[provider]
	s.mu.Unlock()
	if p != nil && !acceptSessionStore(w, r, p.storageScope) || known && !acceptSessionStore(w, r, row.StorageScope) {
		return
	}
	if !known {
		http.NotFound(w, r)
		return
	}
	if checked != nil {
		checked()
	}
	revision, taken, err := s.registry.writeSharedValue(r.Context(), kind, row.storedKey(), value, ifAbsent, hasReferences)
	switch {
	case errors.Is(err, errSharedFull):
		http.Error(w, err.Error(), http.StatusConflict)
		return
	case err != nil:
		// The value stays in the browser, which sends it again.
		refuseWithCode(w, codeStoreUnavailable, "초안과 고정을 저장하지 못했습니다.", http.StatusServiceUnavailable)
		return
	}
	s.mu.Lock()
	current, known := s.sessions[key]
	_, active := s.activeKey(row.storedKey())
	if !active || known && current.StorageScope != row.StorageScope {
		s.mu.Unlock()
		refuseWithCode(w, codeSessionStoreChanged, "세션 저장소가 변경되었습니다.", http.StatusConflict)
		return
	}
	if known && taken {
		s.emitSharedLocked(kind, key, value, revision, hasReferences)
	}
	s.mu.Unlock()
	if !known {
		// The session went while the row was written. Remove only the single
		// row written at this revision so a transient unregister or provider
		// reload never wipes pins or other shared rows.
		if taken {
			if err := s.registry.dropSharedRevision(context.WithoutCancel(r.Context()), kind, row.storedKey(), revision); err != nil {
				log.Printf("could not remove the shared value of a session that is gone: %v", err)
			}
		}
		http.NotFound(w, r)
		return
	}
	writeJSON(w, obj{"revision": revision, "taken": taken})
}

// emitSharedLocked announces a row that changed. It says which row, and the
// value itself where it holds no unsent text (shared-state-v2): a pin, and a
// draft that was cleared. A browser then takes the row over without reading
// anything; for a draft with text it reads that one session's rows.
func (s *State) emitSharedLocked(kind, session, value string, revision int64, hasReferences bool) {
	data := obj{"kind": kind, "session": session, "revision": revision}
	switch {
	case kind == sharedPins:
		data["pinned"] = value != ""
	case value == "" && !hasReferences:
		data["cleared"] = true
	}
	s.emit("", "shared", data)
}

// clearDraftForPrompt empties a session's shared draft for a prompt the
// Daemon just took from that draft (the prompt asked with clearDraft), so the
// browser that sent it needs no request of its own to say the draft is empty.
// It returns the row's revision, or 0 when nothing was written (the store
// failed, or the session went); the browser then clears it itself.
func (s *State) clearDraftForPrompt(ctx context.Context, session string) int64 {
	revision, _, err := s.registry.writeShared(ctx, sharedDrafts, session, "", false)
	if err != nil {
		log.Printf("could not clear the shared draft of a prompt that was taken: %v", err)
		return 0
	}
	s.mu.Lock()
	key, active := s.activeKey(session)
	if !active {
		s.mu.Unlock()
		return 0
	}
	_, known := s.sessions[key]
	if known {
		s.emitSharedLocked(sharedDrafts, key, "", revision, false)
	}
	s.mu.Unlock()
	if !known {
		// As in putSharedAfter: clean up only this draft revision, never pins.
		if err := s.registry.dropSharedRevision(context.WithoutCancel(ctx), sharedDrafts, session, revision); err != nil {
			log.Printf("could not remove the shared draft of a session that is gone: %v", err)
		}
		return 0
	}
	return revision
}

// An unregistered Provider has no active store. Keep its unsent text
// private until the same registration is available again.
func (s *State) visibleSharedKey(stored string) (string, bool) {
	key, active := s.activeKey(stored)
	provider, _, _ := splitSessionKey(key)
	_, known := s.sessions[key]
	return key, active && (known || s.providers[provider] != nil)
}

// sharedStateWrite reports the two requests that store a draft or a pin. An
// update still holds them back, but they are not Daemon activity: typing in a
// composer after an update must not stand in the way of a rollback. A
// rollback that restores the registry loses only the Daemon's copy of what
// was typed since; each browser still holds its own.
func sharedStateWrite(next http.Handler, r *http.Request) bool {
	switch routePattern(next, r) {
	case "PUT /api/sessions/{key}/draft", "PUT /api/sessions/{key}/pin":
		return true
	}
	return false
}
