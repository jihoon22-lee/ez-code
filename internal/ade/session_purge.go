package ade

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

// purgedSessionTables lists every table that stores rows for one Native
// session and how the session is named there. A stored session key is
// unique across stores and registrations: a path that was unregistered and registered again leaves rows
// under project and workspace IDs that no longer exist.
//
// The order matters only for session_messages_index, whose full-text rows are
// removed first (see purgeSession).
var purgedSessionTables = []struct{ name, where string }{
	{"session_checkpoints", "session=:key"},
	{"checkpoint_failures", "session=:key"},
	{"checkpoint_restore_failures", "session=:key"},
	{"session_messages_index", "session=:key"},
	{"session_message_chunks", "session=:key"},
	{"message_index_progress", "session=:key"},
	{"agent_history_offsets", "native=:native"},
	{"session_plans", "session=:key"},
	{"prompt_queue", "session=:key"},
	{"session_archives", "session=:key"},
	{"read_only_reviews", "session=:key"},
	// The draft and the pin shared between the user's browsers.
	{"shared_values", "session=:key"},
	{"agent_session_names", "session=:key"},
	{"agent_session_settings", "session=:key"},
	{"agent_message_links", "session=:key"},
	{"claude_drafts", "session=:key"},
	{"agent_session_baselines", "session=:key"},
	// When the session's A2A task state last changed.
	{"a2a_task_state", "session=:key"},
	// What the session's last run did and whether the user has seen it.
	{"session_progress", "session=:key"},
	// Which pinned notes it has been told.
	{"note_deliveries", "session=:key"},
	{"session_roles", "session=:key"},
	{"check_rounds", "session=:key"},
	{"task_reviews", "session=:key"},
	{"work_openings", "session=:key"},
	{"session_resume", "session=:key"},
	// What the user let the session reach in another Project.
	{"boundary_grants", "session=:key"},
	// The uses of tools the user was not asked about.
	{"auto_answers", "session=:key"},
	// When the Daemon last wrote into it by itself.
	{"session_own_writes", "session=:key"},
	// Which tasks and notes name the session.
	{"task_links", "kind='session' AND target=:key"},
	{"execution_summary", "id=:provider AND profile=:profile AND session=:public"},
	{"attention_delivery", "provider=:provider AND profile=:profile AND session=:public"},
	{"generated_surfaces", "provider=:storedProvider AND native=:native"},
	// The allow-list entry of an imported session names a Native ID that no
	// longer exists. The Workspace stays restricted to its remaining entries.
	{"import_sessions", "provider=:storedProvider AND native=:native"},
	// Receipts are keyed by a digest of the provider scope and Native ID. Only
	// the current registration's digest can be computed; receipts of an
	// earlier registration of the path hold hashes and IDs, no prompt text.
	{"prompt_receipts", "binding=:binding"},
}

// keptSessionTables are session-keyed tables a purge leaves alone, with the reason.
var keptSessionTables = map[string]string{
	// Usage is an accounting record: tokens and cost spent by a session stay
	// reportable after the session is deleted (see usage_query.go).
	"usage_ledger":   "accounting record",
	"usage_sessions": "accounting record",
	// What the usage export has sent, and the tool calls it has still to
	// send. They go with the ledger rows they describe: without the sent
	// marks the exporter would send a kept row again.
	"usage_export":      "sent marks of kept ledger rows",
	"usage_turn_export": "sent marks of kept ledger rows",
	"usage_tool_export": "tool calls of kept ledger rows, sent or still to send",
	// A schedule is the user's own setting. One whose session is gone turns
	// itself off with the reason on its next run, where the user sees it and
	// deletes or retargets it (see scheduler.target).
	"prompt_schedules": "user setting, turned off with a reason",
	// What happened to a task or a note stays true: it names the session by its
	// title and holds nothing of the conversation.
	"task_history": "history of a task or a note of the Project",
	// Retrying a completed assignment after deletion must not open a new session.
	"work_requests": "request IDs that have already been used",
	// A Workspace's or a Project's panel outlives the session that wrote it:
	// it shows the writer as gone, and its buttons are refused (410).
	"scoped_surfaces": "belongs to its Workspace or Project",
}

func namedPurgeArgs(row Session, binding string) []any {
	return []any{sql.Named("key", row.storedKey()), sql.Named("public", row.Key), sql.Named("profile", row.storageProfile), sql.Named("storedProvider", storedKey(row.StorageScope, row.Provider)), sql.Named("provider", row.Provider), sql.Named("native", row.Native), sql.Named("binding", binding)}
}

// purgeSession removes what ez-code derived from a Native session that has
// been deleted for good: its checkpoints and their Git refs, indexed message
// text, plan, generated surfaces, queued prompts and the smaller records in
// purgedSessionTables. The rows go in one transaction.
//
// Call it only on proof that the Native session is gone: after the Native
// accepted the delete, or after it reported the deletion and confirmed it
// (purgeDeletedSession). A session missing from a list is no proof, since a
// provider whose list has not loaded has no rows either; unregistering a
// Project or removing a provider keeps the Native session and so keeps these.
//
// binding is the session's prompt_receipts key, or "" when it is unknown.
func (s *State) purgeSession(ctx context.Context, row Session, binding string) error {
	if s.registry == nil || s.registry.db == nil || row.Key == "" {
		return nil
	}
	// Serialized with checkpoint writers so a ref is not recreated from a
	// row this transaction deletes.
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()
	tx, err := s.registry.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	exists := func(table string) (bool, error) {
		var found bool
		err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)", table).Scan(&found)
		return found, err
	}
	// Each earlier registration of the path has its own ref prefix.
	owners := [][2]string{{row.Project, row.Workspace}}
	if found, err := exists("session_checkpoints"); err != nil {
		return err
	} else if found {
		rows, err := tx.Query("SELECT DISTINCT project,workspace FROM session_checkpoints WHERE session=?", row.storedKey())
		if err != nil {
			return err
		}
		for rows.Next() {
			var owner [2]string
			if err = rows.Scan(&owner[0], &owner[1]); err != nil {
				rows.Close()
				return err
			}
			owners = append(owners, owner)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
	}
	args, linked := namedPurgeArgs(row, binding), false
	for _, table := range purgedSessionTables {
		if table.name == "prompt_receipts" && binding == "" {
			continue
		}
		found, err := exists(table.name)
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		if table.name == "session_messages_index" {
			// The full-text table shares rowids with the index. Without the
			// FTS5 module it cannot be written; the next start with the
			// module rebuilds it from the index (applyMessageSearchTerms).
			var terms bool
			if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='message_search_terms')
				AND EXISTS(SELECT 1 FROM pragma_module_list WHERE name='fts5')`).Scan(&terms); err != nil {
				return err
			}
			if terms {
				if _, err = tx.Exec("DELETE FROM message_search_terms WHERE rowid IN (SELECT rowid FROM session_messages_index WHERE session=?)", row.storedKey()); err != nil {
					return err
				}
			}
		}
		if table.name == "session_message_chunks" {
			var terms bool
			if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='message_chunks_fts')
				AND EXISTS(SELECT 1 FROM pragma_module_list WHERE name='fts5')`).Scan(&terms); err != nil {
				return err
			}
			if terms {
				if _, err = tx.Exec("DELETE FROM message_chunks_fts WHERE rowid IN (SELECT rowid FROM session_message_chunks WHERE session=?)", row.storedKey()); err != nil {
					return err
				}
			}
		}
		gone, err := tx.Exec("DELETE FROM "+table.name+" WHERE "+table.where, args...)
		if err != nil {
			return fmt.Errorf("purge %s: %w", table.name, err)
		}
		if table.name == "task_links" {
			n, _ := gone.RowsAffected()
			linked = n > 0
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if linked && s.tasks != nil {
		s.tasks.refresh(ctx, row.Project)
	}
	s.historyCache.invalidateSession(row.Key)

	s.mu.Lock()
	for _, set := range []map[archiveKey]bool{s.archives, s.reviews} {
		for k := range set {
			if k.Session == row.storedKey() {
				delete(set, k)
			}
		}
	}
	_, active := s.activeKey(row.storedKey())
	for k := range s.deliveries {
		if active && k.Session == row.Key {
			delete(s.deliveries, k)
		}
	}
	for _, filter := range s.imports.filters {
		delete(filter[storedKey(row.StorageScope, row.Provider)], row.Native)
	}
	// A cache write that read the mark before this purge would store it
	// again; the next one deletes it.
	if _, ok := s.a2aMarks[row.Key]; active && ok {
		delete(s.a2aMarks, row.Key)
		s.a2aDirty[row.Key] = true
		s.cacheDirty[row.Provider] = true
	}
	if _, ok := s.progress[row.Key]; active && ok {
		delete(s.progress, row.Key)
		s.keepProgress(row)
	}
	s.projectScope.dropGrants(row.storedKey())
	s.ownWrites.forget(row.storedKey())
	dir := ""
	if ws, ok := s.projects[row.Project].workspace(row.Workspace); ok && row.Workspace != "" {
		dir = ws.Directory
	}
	s.mu.Unlock()

	// The rows are gone, so no later sync would find these refs. Removing
	// them is best effort and bounded: a ref left behind only delays Git's
	// collection of the trees in the user's repository.
	if dir != "" {
		git, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkpointGitTimeout)
		defer cancel()
		if err := removeCheckpointRefs(git, dir, row.storedKey(), owners); err != nil {
			log.Printf("could not remove the checkpoint refs of a deleted session: %v", err)
		}
	}
	return nil
}

func removeCheckpointRefs(ctx context.Context, dir, key string, owners [][2]string) error {
	if !checkpointRoot(ctx, dir) {
		return nil
	}
	var edits strings.Builder
	seen := map[string]bool{}
	for _, owner := range owners {
		for _, prefix := range []string{checkpointRefPrefix(owner[0], owner[1], key), checkpointKeepPrefix(owner[0], owner[1], key)} {
			if seen[prefix] {
				continue
			}
			seen[prefix] = true
			refs, err := checkpointRefs(ctx, dir, prefix)
			if err != nil {
				return err
			}
			for ref, oid := range refs {
				fmt.Fprintf(&edits, "delete %s %s\n", ref, oid)
			}
		}
	}
	if edits.Len() == 0 {
		return nil
	}
	_, err := gitCommandInput(ctx, dir, 1024, nil, strings.NewReader(edits.String()), "update-ref", "--stdin")
	return err
}

// purgeDeletedSession handles a Native `session.deleted` event for a session
// ez-code tracked. The caller holds State.mu, so the work is handed off.
//
// The event alone is not taken as proof: the purge is irreversible, and what
// the event means is fixed by the Native version, not by this repository. The
// Native is asked for the session, and only its 404 purges. An unreachable
// Native, another answer, or a provider restarted meanwhile leaves the rows.
// When Native answers with the session, its workspace is listed again at
// once, which puts the session back on the list (an idle workspace is
// otherwise listed once a minute).
func (s *State) purgeDeletedSession(ctx context.Context, p *Provider, row Session) {
	if s.registry == nil || s.registry.db == nil || p == nil || row.Native == "" {
		return
	}
	ws, ok := s.projects[row.Project].workspace(row.Workspace)
	if !ok || row.Workspace == "" {
		return
	}
	scoped := p.inWorkspace(row.Project, ws)
	go func() {
		check, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if _, err := scoped.call(check, http.MethodGet, scoped.sessionPath(row.Native), nil); nativeStatus(err) != http.StatusNotFound {
			if err == nil {
				select {
				case p.refreshRequests <- scoped:
				default:
				}
			}
			return
		}
		s.mu.Lock()
		_, back := s.sessions[row.Key]
		back = back || s.providers[p.ID] != p
		s.mu.Unlock()
		if back {
			return
		}
		binding, _ := promptBinding(scoped, row.Native)
		if err := s.purgeSession(check, row, binding); err != nil {
			log.Printf("could not remove the stored data of a deleted session: %v", err)
		}
	}()
}
