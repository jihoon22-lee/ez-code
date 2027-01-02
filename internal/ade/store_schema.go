package ade

import (
	"database/sql"
	"encoding/json"
	"os"

	"ez-code/internal/commands"
	"ez-code/internal/tasks"
)

// This file declares the store: every table, index and virtual table ez-code
// keeps in projects.sqlite (the registry) and in gateway-sessions.sqlite (the
// Gateway's browser sessions), and the order in which they are brought up.
// No other file of this package declares schema
// (TestOnlyTheStoreSchemaDeclaresSchema); internal/tasks and
// internal/commands declare their own tables, which steps here create.
//
// The registry has two parts:
//
//   - the versioned part, which migrate() runs once, in one transaction, for
//     a database whose PRAGMA user_version is below 6, and which then sets
//     user_version to 6;
//   - the additive part (registrySteps), which applyStoreSchema runs on every
//     open after migrate(). Each step creates only what is missing, so it
//     leaves user_version at 6: a v0.7.1 Daemon refuses anything higher, and
//     a rollback to v0.8.1 or v0.7.1 must still open the file.
//
// The SQL text is kept as it was first written: SQLite stores it in
// sqlite_master, and an ALTER TABLE ADD COLUMN appends its column text to the
// stored CREATE statement. A column that was added by ALTER stays an ALTER
// step after its CREATE, also for a new database, so that a new database
// declares what an upgraded one does (testdata/store-schema.json).

// ---------------------------------------------------------------------------
// Registry, versioned part: run only by migrate() below user_version 6.

// registry_host names the host the registry belongs to. migrate() runs this
// before it reads user_version, on every open.
const registryHostTable = "CREATE TABLE IF NOT EXISTS registry_host(id TEXT PRIMARY KEY)"

// projects, workspaces and workspace_common, for a version 0 database whose
// project rows migrateLegacyProjectRows moves into workspaces.
const registryWorkspaceTables = `CREATE TABLE IF NOT EXISTS projects(id TEXT PRIMARY KEY,name TEXT NOT NULL,directory TEXT NOT NULL UNIQUE,repository TEXT NOT NULL);
 CREATE TABLE workspaces(id TEXT PRIMARY KEY,project TEXT NOT NULL,directory TEXT UNIQUE NOT NULL,git_common TEXT NOT NULL,previous_project TEXT NOT NULL DEFAULT '');
 CREATE INDEX workspace_common ON workspaces(git_common);`

// workspaces.previous_project, for a version 1 database: version 1 used
// identical workspace rows for migrated and new registrations.
const registryWorkspacePreviousProject = "ALTER TABLE workspaces ADD COLUMN previous_project TEXT NOT NULL DEFAULT ''"

// The project settings columns, below version 3. migrateProjectSettings then
// numbers the existing projects.
const registryProjectSettingsColumns = `
ALTER TABLE projects ADD COLUMN favorite INTEGER NOT NULL DEFAULT 0 CHECK(favorite IN (0,1));
ALTER TABLE projects ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0 CHECK(sort_order >= 0);
ALTER TABLE projects ADD COLUMN default_provider TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN default_model TEXT NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN default_agent TEXT NOT NULL DEFAULT '';
`

// import_workspaces and import_sessions, below version 3.
const registryImportTables = `
CREATE TABLE IF NOT EXISTS import_workspaces(workspace TEXT PRIMARY KEY);
CREATE TABLE IF NOT EXISTS import_sessions(workspace TEXT NOT NULL,provider TEXT NOT NULL,native TEXT NOT NULL,PRIMARY KEY(workspace,provider,native));`

// generated_surfaces and its indexes, below version 6.
const registrySurfaceTables = `
CREATE TABLE IF NOT EXISTS generated_surfaces (
  id TEXT PRIMARY KEY,
  project TEXT NOT NULL, workspace TEXT NOT NULL, provider TEXT NOT NULL, native TEXT NOT NULL,
  epoch TEXT NOT NULL, message TEXT NOT NULL, call_id TEXT NOT NULL,
  created INTEGER NOT NULL, document TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS generated_surfaces_owner
  ON generated_surfaces(project,workspace,provider,native,created,id);
CREATE UNIQUE INDEX IF NOT EXISTS generated_surfaces_call
  ON generated_surfaces(provider,epoch,native,message,call_id) WHERE call_id<>'';
`

// session_plans, below version 6.
const registryPlanTable = `CREATE TABLE IF NOT EXISTS session_plans (
project TEXT NOT NULL, workspace TEXT NOT NULL, session TEXT NOT NULL,
revision INTEGER NOT NULL, items TEXT NOT NULL, PRIMARY KEY(project,workspace,session))`

// managed_worktrees and managed_source, below version 6. verified_source and
// created_branch are additive steps (registrySteps).
const registryManagedWorktrees = `CREATE TABLE IF NOT EXISTS managed_worktrees (
    id TEXT PRIMARY KEY, project TEXT NOT NULL, source TEXT NOT NULL, child TEXT NOT NULL DEFAULT '',
    base TEXT NOT NULL, ref TEXT NOT NULL, common TEXT NOT NULL,
    status TEXT NOT NULL, commit_oid TEXT NOT NULL DEFAULT ''
    ); CREATE INDEX IF NOT EXISTS managed_source ON managed_worktrees(source)`

// ---------------------------------------------------------------------------
// Registry, additive part: run by applyStoreSchema on every open.

// A storeStep is one Exec. With column set it runs only when table has no
// column of that name. With run set it is a step that is more than one
// statement: it brings up a table together with the rows that say what state
// the table is in.
type storeStep struct {
	stmt          string
	table, column string
	run           func(*sql.DB) error
	// bestEffort steps had their error ignored when they were written, and
	// still have.
	bestEffort bool
}

// registrySteps is the additive part of the registry, in the order it has
// always been brought up: first what openProjects added, then what the Daemon
// start added, then the Provider cache.
var registrySteps = []storeStep{
	// v0.6.1: a named worktree may store its child branch in ref. Existing
	// databases and rows created by an older Daemon keep the default zero.
	{table: "managed_worktrees", column: "verified_source", stmt: "ALTER TABLE managed_worktrees ADD COLUMN verified_source INTEGER NOT NULL DEFAULT 0"},
	// v0.9.1: the branch (refs/heads/...) a reservation's create makes,
	// written before Git runs, so that a create cut short can take back the
	// branch `git worktree add -b` made first. '' for a detached worktree;
	// an earlier release writes rows without the column and so leaves it ''.
	{table: "managed_worktrees", column: "created_branch", stmt: "ALTER TABLE managed_worktrees ADD COLUMN created_branch TEXT NOT NULL DEFAULT ''"},

	// The prompt queue; v0.7.1 neither knows nor reads it.
	{stmt: `CREATE TABLE IF NOT EXISTS prompt_queue(id TEXT PRIMARY KEY, session TEXT NOT NULL, project TEXT NOT NULL, workspace TEXT NOT NULL, epoch TEXT NOT NULL, generation TEXT NOT NULL, text TEXT NOT NULL, state TEXT NOT NULL, revision INTEGER NOT NULL, position INTEGER NOT NULL);
	CREATE INDEX IF NOT EXISTS ix_prompt_queue_session ON prompt_queue(session,position);`},

	// Prompt schedules; v0.7.1 neither knows nor reads them.
	{stmt: `CREATE TABLE IF NOT EXISTS prompt_schedules(id TEXT PRIMARY KEY, project TEXT NOT NULL, workspace TEXT NOT NULL,
		session TEXT NOT NULL DEFAULT '', provider TEXT NOT NULL DEFAULT '', agent TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '', text TEXT NOT NULL, repeat TEXT NOT NULL, days INTEGER NOT NULL DEFAULT 0,
		minute INTEGER NOT NULL DEFAULT 0, at INTEGER NOT NULL DEFAULT 0, enabled INTEGER NOT NULL DEFAULT 1, next INTEGER NOT NULL DEFAULT 0,
		created INTEGER NOT NULL, updated INTEGER NOT NULL, last_at INTEGER NOT NULL DEFAULT 0, last_status TEXT NOT NULL DEFAULT '',
		last_detail TEXT NOT NULL DEFAULT '', last_session TEXT NOT NULL DEFAULT '')`},

	{table: "prompt_schedules", column: "storage_scope", stmt: "ALTER TABLE prompt_schedules ADD COLUMN storage_scope TEXT NOT NULL DEFAULT ''"},
	// v0.12.0: the task a schedule works on (note is what the user adds to it), a
	// Worktree for each run, a variant, runs every so many minutes, and an end.
	// Older versions run every row whose next is set. A schedule that uses one of
	// these would not do there what the user set, so its next stays 0 and its
	// due time is in due.
	{table: "prompt_schedules", column: "task", stmt: "ALTER TABLE prompt_schedules ADD COLUMN task TEXT NOT NULL DEFAULT ''"},
	{table: "prompt_schedules", column: "note", stmt: "ALTER TABLE prompt_schedules ADD COLUMN note TEXT NOT NULL DEFAULT ''"},
	{table: "prompt_schedules", column: "worktree", stmt: "ALTER TABLE prompt_schedules ADD COLUMN worktree INTEGER NOT NULL DEFAULT 0"},
	{table: "prompt_schedules", column: "variant", stmt: "ALTER TABLE prompt_schedules ADD COLUMN variant TEXT NOT NULL DEFAULT ''"},
	{table: "prompt_schedules", column: "every", stmt: "ALTER TABLE prompt_schedules ADD COLUMN every INTEGER NOT NULL DEFAULT 0"},
	{table: "prompt_schedules", column: "max_runs", stmt: "ALTER TABLE prompt_schedules ADD COLUMN max_runs INTEGER NOT NULL DEFAULT 0"},
	{table: "prompt_schedules", column: "runs", stmt: "ALTER TABLE prompt_schedules ADD COLUMN runs INTEGER NOT NULL DEFAULT 0"},
	{table: "prompt_schedules", column: "until", stmt: "ALTER TABLE prompt_schedules ADD COLUMN until TEXT NOT NULL DEFAULT ''"},
	{table: "prompt_schedules", column: "due", stmt: "ALTER TABLE prompt_schedules ADD COLUMN due INTEGER NOT NULL DEFAULT 0"},
	{table: "prompt_schedules", column: "ran", stmt: "ALTER TABLE prompt_schedules ADD COLUMN ran TEXT NOT NULL DEFAULT ''"},
	{table: "prompt_schedules", column: "preset", stmt: "ALTER TABLE prompt_schedules ADD COLUMN preset TEXT NOT NULL DEFAULT ''"},

	// A2A tokens, one per Project. A Project unregistered by a release that
	// does not know the table leaves its row behind; initA2ATokens prunes it.
	{stmt: `CREATE TABLE IF NOT EXISTS a2a_tokens(project TEXT PRIMARY KEY, token_hash TEXT NOT NULL, created INTEGER NOT NULL)`},

	// Lookup indexes for workspaces and managed worktrees.
	{bestEffort: true, stmt: `
		CREATE INDEX IF NOT EXISTS idx_workspaces_project ON workspaces(project);
		CREATE INDEX IF NOT EXISTS idx_managed_worktrees_child ON managed_worktrees(child);
	`},

	// Sessions opened as read-only reviews.
	{stmt: `CREATE TABLE IF NOT EXISTS read_only_reviews(project TEXT NOT NULL, workspace TEXT NOT NULL, session TEXT NOT NULL PRIMARY KEY)`},

	// Archived sessions.
	{stmt: "CREATE TABLE IF NOT EXISTS session_archives(project TEXT NOT NULL,workspace TEXT NOT NULL,session TEXT NOT NULL, PRIMARY KEY(project,workspace,session))"},

	// What a prompt request became at the Native API.
	{stmt: `CREATE TABLE IF NOT EXISTS prompt_receipts(
		request_id TEXT PRIMARY KEY, binding TEXT NOT NULL, body_hash TEXT NOT NULL,
		message_id TEXT NOT NULL UNIQUE, status TEXT NOT NULL CHECK(status IN ('uncertain','accepted','rejected')));
		CREATE INDEX IF NOT EXISTS idx_prompt_receipts_binding_status ON prompt_receipts(binding, status)`},
	// v0.9.0: when the receipt was written, which is what lets a settled one
	// be dropped once no client can still ask about it (pruneReceipts). An
	// earlier version writes rows without the column and so leaves it 0.
	{table: "prompt_receipts", column: "created", stmt: "ALTER TABLE prompt_receipts ADD COLUMN created INTEGER NOT NULL DEFAULT 0"},

	// Checkpoints, the turns that could not take one, and the restores that
	// failed.
	{stmt: `
		CREATE TABLE IF NOT EXISTS session_checkpoints (
			id TEXT PRIMARY KEY,
			session TEXT NOT NULL,
			project TEXT NOT NULL,
			workspace TEXT NOT NULL,
			message_id TEXT NOT NULL DEFAULT '',
			label TEXT NOT NULL DEFAULT '',
			tree_oid TEXT NOT NULL,
			created INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_session_checkpoints_session ON session_checkpoints(session, created);
		CREATE TABLE IF NOT EXISTS checkpoint_failures (
			id TEXT PRIMARY KEY,
			session TEXT NOT NULL,
			project TEXT NOT NULL,
			workspace TEXT NOT NULL,
			message_id TEXT NOT NULL DEFAULT '',
			label TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL,
			created INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_checkpoint_failures_session ON checkpoint_failures(session, created);
		CREATE TABLE IF NOT EXISTS checkpoint_restore_failures (
			session TEXT PRIMARY KEY,
			project TEXT NOT NULL,
			workspace TEXT NOT NULL,
			checkpoint TEXT NOT NULL,
			undo TEXT NOT NULL,
			reason TEXT NOT NULL,
			created INTEGER NOT NULL
		);
	`},
	// v0.8.0: a checkpoint tree that holds the files as they are, not as a
	// Git filter made them. An earlier version writes rows without the
	// column and so leaves it 0.
	{table: "session_checkpoints", column: "unfiltered", stmt: "ALTER TABLE session_checkpoints ADD COLUMN unfiltered INTEGER NOT NULL DEFAULT 0"},

	// The message search index, which every SQLite build has (and which a
	// rollback to v0.5.0 still reads), the state of the FTS5 terms, and how
	// far each session has been read. The seed row of message_search_backend
	// belongs here: the next step reads it.
	{stmt: `
		CREATE TABLE IF NOT EXISTS session_messages_index (
			session TEXT NOT NULL,
			message_id TEXT NOT NULL,
			project TEXT NOT NULL,
			title TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			body TEXT NOT NULL DEFAULT '',
			updated INTEGER NOT NULL,
			PRIMARY KEY (session, message_id)
		);
		CREATE INDEX IF NOT EXISTS idx_session_messages_updated ON session_messages_index(updated DESC);
		CREATE INDEX IF NOT EXISTS idx_session_messages_order ON session_messages_index(session, updated DESC, message_id);
		CREATE TABLE IF NOT EXISTS message_search_backend(
			id INTEGER PRIMARY KEY CHECK(id=1), terms_current INTEGER NOT NULL DEFAULT 0
		);
		INSERT OR IGNORE INTO message_search_backend(id) VALUES(1);
		CREATE TABLE IF NOT EXISTS message_index_progress(
			session TEXT PRIMARY KEY, owner TEXT NOT NULL, updated INTEGER NOT NULL,
			cursor TEXT NOT NULL, anchor TEXT NOT NULL, newest TEXT NOT NULL,
			stop_at TEXT NOT NULL, complete INTEGER NOT NULL
		);
	`},
	// The FTS5 terms, when this build has the module.
	{run: applyMessageSearchTerms},

	// v0.14.0: overflow body chunks (> 4,000 runes up to 128 KiB) for full-body
	// message search, keeping session_messages_index untouched for rollback.
	{stmt: `
		CREATE TABLE IF NOT EXISTS session_message_chunks (
			session TEXT NOT NULL,
			message_id TEXT NOT NULL,
			chunk_index INTEGER NOT NULL,
			project TEXT NOT NULL,
			provider TEXT NOT NULL DEFAULT '',
			title TEXT NOT NULL DEFAULT '',
			role TEXT NOT NULL DEFAULT '',
			body TEXT NOT NULL DEFAULT '',
			updated INTEGER NOT NULL,
			PRIMARY KEY (session, message_id, chunk_index)
		);
		CREATE INDEX IF NOT EXISTS idx_session_message_chunks_order ON session_message_chunks(session, updated DESC, message_id, chunk_index);
		CREATE INDEX IF NOT EXISTS idx_session_message_chunks_filter ON session_message_chunks(project, provider, updated DESC);
		CREATE TABLE IF NOT EXISTS message_chunks_backend(
			id INTEGER PRIMARY KEY CHECK(id=1), chunks_current INTEGER NOT NULL DEFAULT 0
		);
		INSERT OR IGNORE INTO message_chunks_backend(id) VALUES(1);
	`},
	{run: applyMessageChunkSearchTerms},

	// v0.14.0: byte-offset index for JSONL-backed session histories (Pi/OMP)
	// keyed by file path and validated against inode/size/mtime/ctime.
	{stmt: `
		CREATE TABLE IF NOT EXISTS agent_history_offsets (
			file_path TEXT PRIMARY KEY,
			dev INTEGER NOT NULL,
			ino INTEGER NOT NULL,
			size INTEGER NOT NULL,
			mtime_ns INTEGER NOT NULL,
			ctime_ns INTEGER NOT NULL,
			native TEXT NOT NULL,
			cwd TEXT NOT NULL DEFAULT '',
			leaf_id TEXT NOT NULL DEFAULT '',
			entries BLOB NOT NULL,
			updated INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_agent_history_offsets_native ON agent_history_offsets(native);
	`},

	// v0.14.0: lightweight reusable prompt snippets triggered via "/" in Composer.
	{stmt: `
		CREATE TABLE IF NOT EXISTS prompt_snippets (
			id TEXT PRIMARY KEY,
			shortcut TEXT NOT NULL,
			title TEXT NOT NULL,
			body TEXT NOT NULL,
			revision INTEGER NOT NULL,
			updated INTEGER NOT NULL
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_prompt_snippets_shortcut ON prompt_snippets(shortcut COLLATE NOCASE);
	`},

	// The usage ledger and how far each session has been read.
	{stmt: `
		CREATE TABLE IF NOT EXISTS usage_ledger(
			session TEXT NOT NULL, message_id TEXT NOT NULL,
			project TEXT NOT NULL, workspace TEXT NOT NULL, provider TEXT NOT NULL,
			native TEXT NOT NULL, parent_native TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '', variant TEXT NOT NULL DEFAULT '', agent TEXT NOT NULL DEFAULT '',
			created INTEGER NOT NULL, completed INTEGER NOT NULL DEFAULT 0,
			input INTEGER NOT NULL DEFAULT 0, output INTEGER NOT NULL DEFAULT 0,
			reasoning INTEGER NOT NULL DEFAULT 0, cache_read INTEGER NOT NULL DEFAULT 0,
			cache_write INTEGER NOT NULL DEFAULT 0, cost REAL NOT NULL DEFAULT 0,
			PRIMARY KEY(session, message_id)
		);
		CREATE INDEX IF NOT EXISTS idx_usage_ledger_created ON usage_ledger(created);
		CREATE INDEX IF NOT EXISTS idx_usage_ledger_project_created ON usage_ledger(project, created);
		CREATE INDEX IF NOT EXISTS idx_usage_ledger_session_created ON usage_ledger(session, created);
		CREATE TABLE IF NOT EXISTS usage_sessions(
			session TEXT PRIMARY KEY,
			project TEXT NOT NULL, workspace TEXT NOT NULL, provider TEXT NOT NULL,
			native TEXT NOT NULL, parent_native TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
			owner TEXT NOT NULL DEFAULT '', updated INTEGER NOT NULL DEFAULT 0,
			cursor TEXT NOT NULL DEFAULT '', anchor TEXT NOT NULL DEFAULT '',
			newest TEXT NOT NULL DEFAULT '', stop_at TEXT NOT NULL DEFAULT '',
			complete INTEGER NOT NULL DEFAULT 0, ingested INTEGER NOT NULL DEFAULT 0,
			fork_known INTEGER NOT NULL DEFAULT 0, fork_of TEXT NOT NULL DEFAULT '', fork_at INTEGER NOT NULL DEFAULT 0
		);
	`},
	// Development databases created before the fork columns existed.
	{table: "usage_sessions", column: "fork_known", stmt: "ALTER TABLE usage_sessions ADD COLUMN fork_known INTEGER NOT NULL DEFAULT 0"},
	{table: "usage_sessions", column: "fork_of", stmt: "ALTER TABLE usage_sessions ADD COLUMN fork_of TEXT NOT NULL DEFAULT ''"},
	{table: "usage_sessions", column: "fork_at", stmt: "ALTER TABLE usage_sessions ADD COLUMN fork_at INTEGER NOT NULL DEFAULT 0"},
	// v0.8.0: the user message a response answers, which names its turn in
	// exported traces; and an index for the exporter's "completed since".
	{table: "usage_ledger", column: "parent_message", stmt: "ALTER TABLE usage_ledger ADD COLUMN parent_message TEXT NOT NULL DEFAULT ''"},
	{stmt: "CREATE INDEX IF NOT EXISTS idx_usage_ledger_completed ON usage_ledger(completed)"},
	// v0.10.0: live-observed streaming timestamps and tool execution time for
	// TTFT, TTFA and pure generation tok/s. Earlier releases ignore them.
	{table: "usage_ledger", column: "first_token_at", stmt: "ALTER TABLE usage_ledger ADD COLUMN first_token_at INTEGER NOT NULL DEFAULT 0"},
	{table: "usage_ledger", column: "first_text_at", stmt: "ALTER TABLE usage_ledger ADD COLUMN first_text_at INTEGER NOT NULL DEFAULT 0"},
	{table: "usage_ledger", column: "tool_ms", stmt: "ALTER TABLE usage_ledger ADD COLUMN tool_ms INTEGER NOT NULL DEFAULT 0"},
	{table: "usage_ledger", column: "timing_source", stmt: "ALTER TABLE usage_ledger ADD COLUMN timing_source TEXT NOT NULL DEFAULT ''"},

	// usage_export: chat spans sent. usage_turn_export: turn spans sent.
	// usage_tool_export: tool calls that ended while the export was on; a row
	// with exported=0 is still to be sent. All are additive tables v0.7.1
	// does not read.
	{stmt: `CREATE TABLE IF NOT EXISTS usage_export(
		session TEXT NOT NULL, message_id TEXT NOT NULL, exported INTEGER NOT NULL,
		accepted INTEGER NOT NULL DEFAULT 1, PRIMARY KEY(session, message_id));
	CREATE TABLE IF NOT EXISTS usage_turn_export(
		session TEXT NOT NULL, turn TEXT NOT NULL, exported INTEGER NOT NULL,
		accepted INTEGER NOT NULL DEFAULT 1, PRIMARY KEY(session, turn));
	CREATE TABLE IF NOT EXISTS usage_tool_export(
		session TEXT NOT NULL, call_id TEXT NOT NULL, message_id TEXT NOT NULL,
		name TEXT NOT NULL, status TEXT NOT NULL, started INTEGER NOT NULL, ended INTEGER NOT NULL,
		exported INTEGER NOT NULL DEFAULT 0, accepted INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY(session, call_id));
	CREATE INDEX IF NOT EXISTS idx_usage_tool_export_queue ON usage_tool_export(exported, ended);`},

	// Push devices and the markers of notifications already sent.
	{stmt: `CREATE TABLE IF NOT EXISTS push_devices(
			id TEXT PRIMARY KEY, endpoint TEXT NOT NULL UNIQUE, p256dh TEXT NOT NULL, auth TEXT NOT NULL,
			label TEXT NOT NULL DEFAULT '', events TEXT NOT NULL DEFAULT '', created INTEGER NOT NULL,
			last_success INTEGER NOT NULL DEFAULT 0, last_failure INTEGER NOT NULL DEFAULT 0,
			failure_status INTEGER NOT NULL DEFAULT 0, failure TEXT NOT NULL DEFAULT '')`},
	{stmt: `CREATE TABLE IF NOT EXISTS push_sent(marker TEXT PRIMARY KEY, at INTEGER NOT NULL);
		CREATE INDEX IF NOT EXISTS idx_push_sent_at ON push_sent(at)`},

	// The release watermark an update and a rollback compare; its one row is
	// seeded by openReleaseAdmission.
	{stmt: `CREATE TABLE IF NOT EXISTS release_activity(id INTEGER PRIMARY KEY CHECK(id=1), watermark INTEGER NOT NULL)`},

	// v0.9.0: the pins and composer drafts the user's browsers share
	// (shared_state.go). kind is "draft" or "pin"; a cleared value stays as a
	// row with value ''. Releases before v0.9.0 neither know nor read it.
	{stmt: `CREATE TABLE IF NOT EXISTS shared_values(
		kind TEXT NOT NULL, session TEXT NOT NULL, value TEXT NOT NULL,
		revision INTEGER NOT NULL, updated INTEGER NOT NULL, PRIMARY KEY(kind, session));
		CREATE INDEX IF NOT EXISTS idx_shared_values_revision ON shared_values(revision);
		CREATE INDEX IF NOT EXISTS idx_shared_values_session ON shared_values(session)`},

	// The presence bit is part of the draft revision. No paths, attachment
	// bytes, transfer permissions or session results are kept in this column.
	{table: "shared_values", column: "has_references", stmt: "ALTER TABLE shared_values ADD COLUMN has_references INTEGER NOT NULL DEFAULT 0"},

	// v0.9.1: what the user let a session reach in another Project ("이 세션에서
	// 허용", boundary_grants.go). session is the root session the grant holds
	// in, origin the session that asked, target the other Project, action the
	// permission the request asked (external_directory or shell) and pattern
	// what the grant lets through. Releases before v0.9.1 neither know nor
	// read it.
	{stmt: `CREATE TABLE IF NOT EXISTS boundary_grants(
		id TEXT PRIMARY KEY, session TEXT NOT NULL, origin TEXT NOT NULL,
		project TEXT NOT NULL, workspace TEXT NOT NULL, target TEXT NOT NULL,
		action TEXT NOT NULL, pattern TEXT NOT NULL, created INTEGER NOT NULL);
		CREATE INDEX IF NOT EXISTS boundary_grants_session ON boundary_grants(session, created)`},

	// Directed user consent. Workspace and storage identities must still
	// match. No session-scoped or Native permission is migrated into this.
	{stmt: `CREATE TABLE IF NOT EXISTS project_boundary_grants(
		id TEXT PRIMARY KEY, project TEXT NOT NULL, provider TEXT NOT NULL, storage TEXT NOT NULL,
		target TEXT NOT NULL, workspace TEXT NOT NULL, directory TEXT NOT NULL,
		files INTEGER NOT NULL, shell INTEGER NOT NULL, created INTEGER NOT NULL,
		UNIQUE(project,provider,storage,target,workspace))`},
	// v0.15.0: what the user allowed a Project to do with another one
	// (project_access.go). target is '' for kind 'unknown'. Releases before
	// v0.15.0 neither know nor read it, ask again, and leave the rows of the
	// Projects they unregister.
	{stmt: `CREATE TABLE IF NOT EXISTS project_access(
		project TEXT NOT NULL, target TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('use','send','unknown')),
		created INTEGER NOT NULL, PRIMARY KEY(project,target,kind));
		DELETE FROM project_access WHERE project NOT IN (SELECT id FROM projects) OR target<>'' AND target NOT IN (SELECT id FROM projects)`},
	// v0.15.0: the uses of tools the Daemon allowed without asking the user, for
	// the mark in the conversation (attention_auto.go).
	{stmt: `CREATE TABLE IF NOT EXISTS auto_answers(
		session TEXT NOT NULL, message TEXT NOT NULL, call TEXT NOT NULL, request TEXT NOT NULL,
		reason TEXT NOT NULL, created INTEGER NOT NULL, PRIMARY KEY(session,message,call,request)) WITHOUT ROWID`},

	// The Provider cache. The Native conversation remains in OpenCode; only
	// the user's intent and the last observed session summaries are needed
	// to present a stopped profile.
	{stmt: `CREATE TABLE IF NOT EXISTS provider_intent(
 id TEXT NOT NULL, profile TEXT NOT NULL, stopped INTEGER NOT NULL, PRIMARY KEY(id,profile));
 CREATE TABLE IF NOT EXISTS provider_summary(
 id TEXT NOT NULL, profile TEXT NOT NULL, observed INTEGER NOT NULL, sessions BLOB NOT NULL, PRIMARY KEY(id,profile));
 CREATE TABLE IF NOT EXISTS execution_summary(
 id TEXT NOT NULL, profile TEXT NOT NULL, session TEXT NOT NULL, items BLOB NOT NULL,
 PRIMARY KEY(id,profile,session));
 CREATE TABLE IF NOT EXISTS attention_delivery (
 provider TEXT NOT NULL, profile TEXT NOT NULL, session TEXT NOT NULL, kind TEXT NOT NULL,
 request TEXT NOT NULL, PRIMARY KEY(provider,profile,session,kind,request));`},

	// v0.9.0: whether the user accepted the repository's own OpenCode config
	// for a Project (see configTrust).
	{run: applyProjectConfigTrust},

	// v0.12.0: the Projects whose user accepted what Claude Code takes from the
	// repository. It starts empty: config_trusted is about the files of
	// OpenCode. Releases before v0.12.0 neither know nor read the table, and
	// leave the rows of the Projects they unregister.
	{stmt: `CREATE TABLE IF NOT EXISTS config_trust_claude(project TEXT PRIMARY KEY);
	DELETE FROM config_trust_claude WHERE project NOT IN (SELECT id FROM projects)`},
	// v0.12.0: the Claude Code sessions nothing was sent in yet. Claude Code
	// has no file of them. Releases before v0.12.0 neither know nor read it.
	{stmt: `CREATE TABLE IF NOT EXISTS claude_drafts(
		session TEXT PRIMARY KEY, source TEXT NOT NULL, until TEXT NOT NULL, created INTEGER NOT NULL)`},

	// v0.9.1: what agents show in a Workspace's or a Project's panel, one row
	// per slot (scoped_surface.go); workspace is '' for a Project's. Releases
	// before v0.9.1 neither know nor read the table, and leave the rows of a
	// Project or Workspace they unregister: pruneScopedSurfaces removes those
	// on open.
	{stmt: `CREATE TABLE IF NOT EXISTS scoped_surfaces(
		id TEXT PRIMARY KEY,
		scope TEXT NOT NULL CHECK(scope IN ('workspace','project')),
		project TEXT NOT NULL, workspace TEXT NOT NULL, slot TEXT NOT NULL,
		provider TEXT NOT NULL, native TEXT NOT NULL, message TEXT NOT NULL, call_id TEXT NOT NULL, epoch TEXT NOT NULL,
		revision INTEGER NOT NULL, version TEXT NOT NULL, created INTEGER NOT NULL, updated INTEGER NOT NULL,
		document TEXT NOT NULL, actions TEXT NOT NULL,
		CHECK((scope='project') = (workspace='')));
	CREATE UNIQUE INDEX IF NOT EXISTS scoped_surfaces_slot ON scoped_surfaces(project, workspace, slot)`},
	// v0.9.1: each session's A2A task state and when it entered it (see
	// a2aMark), stored with the Provider cache. Releases before v0.9.1
	// neither know nor read it.
	{stmt: `CREATE TABLE IF NOT EXISTS a2a_task_state(session TEXT PRIMARY KEY, state TEXT NOT NULL, since INTEGER NOT NULL)`},
	{stmt: `CREATE TABLE IF NOT EXISTS provider_origins(provider TEXT PRIMARY KEY, identity TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS agent_session_names(session TEXT PRIMARY KEY, title TEXT NOT NULL);
	CREATE TABLE IF NOT EXISTS agent_session_settings(
		session TEXT PRIMARY KEY,native TEXT UNIQUE NOT NULL,directory TEXT NOT NULL,
		model TEXT NOT NULL,mode TEXT NOT NULL,thinking TEXT NOT NULL,review INTEGER NOT NULL);
    CREATE TABLE IF NOT EXISTS agent_message_links(
        session TEXT NOT NULL, public_id TEXT NOT NULL, native_id TEXT, turn TEXT NOT NULL,
        after_id TEXT NOT NULL, digest TEXT NOT NULL, sent INTEGER NOT NULL,
        PRIMARY KEY(session,public_id), UNIQUE(session,native_id)
    )`},
	// v0.12.0: the settings a Codex thread had before a mode changed them.
	{stmt: `CREATE TABLE IF NOT EXISTS agent_session_baselines(session TEXT PRIMARY KEY, baseline TEXT NOT NULL)`},
	{table: "agent_message_links", column: "attachments", stmt: "ALTER TABLE agent_message_links ADD COLUMN attachments TEXT NOT NULL DEFAULT ''"},
	// v0.12.0: what each session's last run did (progress.Saved as JSON) and
	// the end of the latest one the user has seen, stored with the Provider
	// cache. Releases before v0.12.0 neither know nor read it.
	{stmt: `CREATE TABLE IF NOT EXISTS session_progress(session TEXT PRIMARY KEY, seen INTEGER NOT NULL, run TEXT NOT NULL)`},
	// v0.12.0: the tasks and notes the user keeps for a Project. The package
	// that owns their rules declares the tables (tasks.Schema).
	{stmt: tasks.Schema},
	// v0.12.0: the commands the user registered for a Project, and their runs
	// (commands.Schema).
	{stmt: commands.Schema},
	// v0.12.0: which text of the Project's pinned notes a session was last told,
	// and when.
	{stmt: `CREATE TABLE IF NOT EXISTS note_deliveries(session TEXT PRIMARY KEY, digest TEXT NOT NULL, sent INTEGER NOT NULL)`},
	// v0.12.0: where the checks of the tasks stand whose failures go back to
	// the session (check_rounds.go), and when the session was last asked for a
	// handoff note (handed).
	{stmt: `CREATE TABLE IF NOT EXISTS check_rounds(session TEXT PRIMARY KEY, task TEXT NOT NULL, since INTEGER NOT NULL,
		heard INTEGER NOT NULL, ended INTEGER NOT NULL, tries INTEGER NOT NULL, state TEXT NOT NULL,
		began INTEGER NOT NULL, runs TEXT NOT NULL, handed INTEGER NOT NULL DEFAULT 0)`},
	// v0.12.1: the result of a work request and the empty sessions awaiting
	// one. Committing a prompt removes its marker in the same transaction.
	{stmt: `CREATE TABLE IF NOT EXISTS work_requests(id TEXT PRIMARY KEY, binding TEXT NOT NULL,
		task TEXT NOT NULL, note TEXT NOT NULL, session TEXT NOT NULL, workspace TEXT NOT NULL, asked INTEGER NOT NULL);
		CREATE TABLE IF NOT EXISTS work_openings(session TEXT PRIMARY KEY, generation TEXT NOT NULL,
		owner TEXT NOT NULL, request TEXT NOT NULL)`},
	// v0.12.0: the sessions that look whether a task meets its criteria
	// (task_review.go), the commit they compare with, and what became of them.
	{stmt: `CREATE TABLE IF NOT EXISTS task_reviews(session TEXT PRIMARY KEY, place TEXT NOT NULL, task TEXT NOT NULL,
		base TEXT NOT NULL, began INTEGER NOT NULL, state TEXT NOT NULL)`},
	// v0.12.0: the sessions that go on after the account's usage limit
	// (session_resume.go): by themselves (auto), the limit last planned for,
	// and its schedule.
	{stmt: `CREATE TABLE IF NOT EXISTS session_resume(session TEXT PRIMARY KEY, auto INTEGER NOT NULL, until INTEGER NOT NULL, schedule TEXT NOT NULL)`},
	// v0.12.0: the user's presets (presets.go), and the role that a session was
	// opened with.
	{stmt: `CREATE TABLE IF NOT EXISTS agent_presets(id TEXT PRIMARY KEY, name TEXT NOT NULL,
		provider TEXT NOT NULL, model TEXT NOT NULL, variant TEXT NOT NULL, agent TEXT NOT NULL,
		instructions TEXT NOT NULL, revision INTEGER NOT NULL, updated INTEGER NOT NULL);
	CREATE TABLE IF NOT EXISTS session_roles(session TEXT PRIMARY KEY, name TEXT NOT NULL, text TEXT NOT NULL, sent INTEGER NOT NULL)`},
	{table: "projects", column: "github_login", stmt: `ALTER TABLE projects ADD COLUMN github_login INTEGER NOT NULL DEFAULT 0`},
	// Public logins keep their old encoding. An Enterprise login is tied
	// to one explicitly registered domain and is cleared on its removal.
	{stmt: `CREATE TABLE IF NOT EXISTS github_hosts(host TEXT PRIMARY KEY)`},
	{table: "projects", column: "github_login_host", stmt: `ALTER TABLE projects ADD COLUMN github_login_host TEXT NOT NULL DEFAULT ''`},
	// v0.12.0: what an agent CLI that keeps its sessions to itself does not
	// tell again after a restart (agentRecord). Releases before it name the
	// columns they read and write.
	{table: "agent_session_settings", column: "title", stmt: "ALTER TABLE agent_session_settings ADD COLUMN title TEXT NOT NULL DEFAULT ''"},
	{table: "agent_session_settings", column: "created", stmt: "ALTER TABLE agent_session_settings ADD COLUMN created INTEGER NOT NULL DEFAULT 0"},
	{table: "agent_session_settings", column: "updated", stmt: "ALTER TABLE agent_session_settings ADD COLUMN updated INTEGER NOT NULL DEFAULT 0"},
	{table: "agent_session_settings", column: "forked_from", stmt: "ALTER TABLE agent_session_settings ADD COLUMN forked_from TEXT NOT NULL DEFAULT ''"},
	// v0.14.0: local editable per-1M-token pricing table and personal spend
	// budgets (daily/monthly warning + pause automatic runs on 100% cap).
	{stmt: `CREATE TABLE IF NOT EXISTS model_pricing(
		model TEXT PRIMARY KEY,
		input_per_m REAL NOT NULL DEFAULT 0,
		output_per_m REAL NOT NULL DEFAULT 0,
		cache_read_per_m REAL NOT NULL DEFAULT 0,
		cache_write_per_m REAL NOT NULL DEFAULT 0,
		updated INTEGER NOT NULL
	);
	CREATE TABLE IF NOT EXISTS usage_budgets(
		scope TEXT PRIMARY KEY,
		daily_usd REAL NOT NULL DEFAULT 0,
		monthly_usd REAL NOT NULL DEFAULT 0,
		warn_pct INTEGER NOT NULL DEFAULT 80,
		pause_auto_on_cap INTEGER NOT NULL DEFAULT 1,
		updated INTEGER NOT NULL
	)`},
	// Previous versions stored every rate as a number, including zero.
	{table: "model_pricing", column: "missing_rates", stmt: "ALTER TABLE model_pricing ADD COLUMN missing_rates INTEGER NOT NULL DEFAULT 0"},
	// v0.15.0: whether the Daemon allows what the agents of a Project ask
	// (project_auto.go). Releases before v0.15.0 ask the user as they did.
	{table: "projects", column: "auto", stmt: "ALTER TABLE projects ADD COLUMN auto INTEGER NOT NULL DEFAULT 0"},
	// v0.15.0: when the Daemon last wrote into a session by itself, and when the
	// session was last used before that (own_writes.go). Releases before v0.15.0
	// show the time of the write.
	{stmt: `CREATE TABLE IF NOT EXISTS session_own_writes(session TEXT PRIMARY KEY, since INTEGER NOT NULL, until INTEGER NOT NULL, shown INTEGER NOT NULL)`},
	// v0.15.0: whether a commit and a push from ez-code run the Git hooks of the
	// repository (hook_runs.go). Releases before v0.15.0 run none.
	{table: "projects", column: "git_hooks", stmt: "ALTER TABLE projects ADD COLUMN git_hooks INTEGER NOT NULL DEFAULT 0"},
	// v0.9.1: applyProjectConfigCarry follows these steps (applyStoreSchema).
	// It reads the Provider configs, which no step here does.
}

// applyProjectConfigTrust adds projects.config_trusted. A Provider that
// reads project config loads a registered directory's plugins, MCP commands
// and permissions with the first request scoped to it, so a Project counts
// as trusted only when the user said so while registering it or later.
//
// The column defaults to 0: a row written by anything that does not know the
// column, a v0.8.1 Daemon after a rollback included, is untrusted. The
// Projects that are registered when the column first appears were used
// without the question and are marked trusted in the same transaction, once.
func applyProjectConfigTrust(db *sql.DB) error {
	var exists bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('projects') WHERE name='config_trusted')").Scan(&exists); err != nil || exists {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`ALTER TABLE projects ADD COLUMN config_trusted INTEGER NOT NULL DEFAULT 0 CHECK(config_trusted IN (0,1));
		UPDATE projects SET config_trusted=1`); err != nil {
		return err
	}
	// The trust given here came over without the question: a registry that
	// already records that (a rollback put the column's copy back) records
	// it of these rows too.
	var carried bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='config_trust_carried')").Scan(&carried); err != nil {
		return err
	}
	if carried {
		if _, err = tx.Exec("INSERT OR IGNORE INTO config_trust_carried(project) SELECT id FROM projects"); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// applyProjectConfigCarry records which Projects were trusted without the
// question about each Provider, and the Providers that trust covers. A
// Project trusted when this release first opens a registry is one of them:
// v0.9.0 marked every Project from before the question trusted and kept the
// user's answers in the same column, so the two cannot be told apart. The
// Providers are the ones of providers (the instance's providers.json) that
// read project config at that moment: those had read the config of those
// Projects with the user's rights already. They are taken in the transaction
// that creates the tables, so they are taken once and from that list only. A
// list that cannot be read leaves none, and nothing adds one later
// (keepProjectConfigCarriers). An answer given since (registerWorkspaceTx,
// updateProject) takes a Project off the list.
//
// Releases before this one neither read nor write the tables. A Project they
// register is not carried, which is right whatever they answered; one they
// trust after it was carried stays carried, which asks once more.
func applyProjectConfigCarry(db *sql.DB, providers string) error {
	var exists bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='config_trust_carriers')").Scan(&exists); err != nil {
		return err
	}
	if exists {
		_, err := db.Exec("DELETE FROM config_trust_carried WHERE project NOT IN (SELECT id FROM projects)")
		return err
	}
	var configs []Config
	if raw, err := os.ReadFile(providers); err != nil || json.Unmarshal(raw, &configs) != nil {
		configs = nil
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS config_trust_carried(project TEXT PRIMARY KEY);
		CREATE TABLE config_trust_carriers(provider TEXT PRIMARY KEY);
		INSERT OR IGNORE INTO config_trust_carried(project) SELECT id FROM projects WHERE config_trusted=1`); err != nil {
		return err
	}
	for _, cfg := range configs {
		if cfg.ID != "" && useProjectConfig(cfg) {
			if _, err = tx.Exec("INSERT OR IGNORE INTO config_trust_carriers(provider) VALUES(?)", cfg.ID); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// keepProjectConfigCarriers drops from config_trust_carriers the Providers
// keep does not name (keepCarriers) and returns the rest. It adds none: one
// switched back on, or registered under the ID of one that was, reads the
// config for the first time.
func (r *projectRegistry) keepProjectConfigCarriers(keep func(provider string) bool) (map[string]bool, error) {
	tx, err := r.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query("SELECT provider FROM config_trust_carriers")
	if err != nil {
		return nil, err
	}
	carriers := map[string]bool{}
	var gone []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		if keep(id) {
			carriers[id] = true
		} else {
			gone = append(gone, id)
		}
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range gone {
		if _, err = tx.Exec("DELETE FROM config_trust_carriers WHERE provider=?", id); err != nil {
			return nil, err
		}
	}
	return carriers, tx.Commit()
}

// applyMessageSearchTerms brings up the FTS5 terms of the message search.
// A build without the module marks the terms stale, so that a later build
// with it rebuilds them once; a build with it creates the virtual table and,
// when the terms are stale (a new database, or one an untagged or previous
// release wrote), fills it from session_messages_index in the same
// transaction.
func applyMessageSearchTerms(db *sql.DB) error {
	var fts bool
	if err := db.QueryRow("SELECT EXISTS (SELECT 1 FROM pragma_module_list WHERE name='fts5')").Scan(&fts); err != nil {
		return err
	}
	if !fts {
		_, err := db.Exec("UPDATE message_search_backend SET terms_current=0 WHERE id=1 AND terms_current<>0")
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("CREATE VIRTUAL TABLE IF NOT EXISTS message_search_terms USING fts5(title,body,tokenize='unicode61')"); err != nil {
		return err
	}
	var current bool
	if err = tx.QueryRow("SELECT terms_current FROM message_search_backend WHERE id=1").Scan(&current); err != nil {
		return err
	}
	if !current {
		// Both tables use the same rowid for indexed lookups and replacements.
		if _, err = tx.Exec(`DELETE FROM message_search_terms;
			INSERT INTO message_search_terms(rowid,title,body) SELECT rowid,title,body FROM session_messages_index;
			UPDATE message_search_backend SET terms_current=1 WHERE id=1`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// applyMessageChunkSearchTerms brings up the FTS5 virtual table for overflow
// message chunks (> 4,000 runes up to 128 KiB), mirroring applyMessageSearchTerms.
func applyMessageChunkSearchTerms(db *sql.DB) error {
	var fts bool
	if err := db.QueryRow("SELECT EXISTS (SELECT 1 FROM pragma_module_list WHERE name='fts5')").Scan(&fts); err != nil {
		return err
	}
	if !fts {
		_, err := db.Exec("UPDATE message_chunks_backend SET chunks_current=0 WHERE id=1 AND chunks_current<>0")
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("CREATE VIRTUAL TABLE IF NOT EXISTS message_chunks_fts USING fts5(title,body,tokenize='unicode61')"); err != nil {
		return err
	}
	var current bool
	if err = tx.QueryRow("SELECT chunks_current FROM message_chunks_backend WHERE id=1").Scan(&current); err != nil {
		return err
	}
	if !current {
		if _, err = tx.Exec(`DELETE FROM message_chunks_fts;
			INSERT INTO message_chunks_fts(rowid,title,body) SELECT rowid,title,body FROM session_message_chunks;
			UPDATE message_chunks_backend SET chunks_current=1 WHERE id=1`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// applyStoreSchema brings a registry database that migrate() has brought to
// user_version 6 up to the current schema. It does not change user_version.
// providers is the instance's providers.json ("" for none): the first time,
// the trust from before the question takes its Providers from it
// (applyProjectConfigCarry).
func applyStoreSchema(db *sql.DB, providers string) error {
	if err := applyStoreSteps(db, registrySteps); err != nil {
		return err
	}
	return applyProjectConfigCarry(db, providers)
}

// ---------------------------------------------------------------------------
// Gateway: gateway-sessions.sqlite, which only the Gateway opens.

var gatewaySteps = []storeStep{
	// The browser sessions the Gateway issued.
	{stmt: `CREATE TABLE IF NOT EXISTS browser_sessions(
		id TEXT PRIMARY KEY, digest TEXT UNIQUE NOT NULL, name TEXT NOT NULL,
		created INTEGER NOT NULL, expires INTEGER NOT NULL, legacy INTEGER NOT NULL)`},
}

// applyGatewaySchema brings the Gateway's database up to the current schema.
func applyGatewaySchema(db *sql.DB) error {
	return applyStoreSteps(db, gatewaySteps)
}

func applyStoreSteps(db *sql.DB, steps []storeStep) error {
	for _, step := range steps {
		if step.run != nil {
			if err := step.run(db); err != nil {
				return err
			}
			continue
		}
		if step.column != "" {
			var exists bool
			if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name=?)", step.table, step.column).Scan(&exists); err != nil {
				return err
			}
			if exists {
				continue
			}
		}
		if _, err := db.Exec(step.stmt); err != nil && !step.bestEffort {
			return err
		}
	}
	return nil
}
