package commands

import (
	"context"
	"database/sql"
	"errors"
)

// Schema creates the tables. It runs on every start and does nothing when they
// are there. The output is the last column: a list reads what stands before it.
const Schema = `CREATE TABLE IF NOT EXISTS project_commands(
	id TEXT PRIMARY KEY, project TEXT NOT NULL, kind TEXT NOT NULL, name TEXT NOT NULL,
	minutes INTEGER NOT NULL, position INTEGER NOT NULL, script TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS project_commands_project ON project_commands(project, position);
CREATE TABLE IF NOT EXISTS command_runs(
	id TEXT PRIMARY KEY, project TEXT NOT NULL, workspace TEXT NOT NULL,
	command TEXT NOT NULL, kind TEXT NOT NULL, name TEXT NOT NULL,
	state TEXT NOT NULL, exit INTEGER NOT NULL, reason TEXT NOT NULL,
	head TEXT NOT NULL, tree TEXT NOT NULL,
	created INTEGER NOT NULL, started INTEGER NOT NULL, ended INTEGER NOT NULL,
	cut INTEGER NOT NULL, output TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS command_runs_workspace ON command_runs(workspace, command);
CREATE INDEX IF NOT EXISTS command_runs_project ON command_runs(project);
CREATE INDEX IF NOT EXISTS command_runs_active ON command_runs(state) WHERE state IN ('waiting','running');`

const (
	keptRuns = 100 // of a Project
	// How much of the output is kept. Of a run that passed, only a look back
	// is ever wanted.
	keptOutput       = 32 << 10
	keptPassedOutput = 8 << 10
)

const runColumns = "id,project,workspace,command,kind,name,state,exit,reason,head,tree,created,started,ended"

func scanRun(scan func(...any) error, more ...any) (Run, error) {
	var r Run
	err := scan(append([]any{&r.ID, &r.Project, &r.Workspace, &r.Command, &r.Kind, &r.Name, &r.State, &r.Exit, &r.Reason,
		&r.Head, &r.Tree, &r.Created, &r.Started, &r.Ended}, more...)...)
	return r, err
}

// queries is a database or a transaction in it.
type queries interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func listRuns(ctx context.Context, q queries, where string, args ...any) ([]Run, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+runColumns+" FROM command_runs "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Run{}
	for rows.Next() {
		run, err := scanRun(rows.Scan)
		if err != nil {
			return nil, err
		}
		list = append(list, run)
	}
	return list, rows.Err()
}

func listCommands(ctx context.Context, q queries, project string) ([]Command, error) {
	rows, err := q.QueryContext(ctx, "SELECT id,kind,name,script,minutes FROM project_commands WHERE project=? ORDER BY position", project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Command{}
	for rows.Next() {
		var c Command
		if err := rows.Scan(&c.ID, &c.Kind, &c.Name, &c.Script, &c.Minutes); err != nil {
			return nil, err
		}
		list = append(list, c)
	}
	return list, rows.Err()
}

// Commands lists what is registered for a Project, in the user's order.
func (r *Runner) Commands(ctx context.Context, project string) ([]Command, error) {
	return listCommands(ctx, r.db, project)
}

func (r *Runner) command(ctx context.Context, project, id string) (Command, error) {
	list, err := r.Commands(ctx, project)
	if err != nil {
		return Command{}, err
	}
	for _, c := range list {
		if c.ID == id {
			return c, nil
		}
	}
	return Command{}, ErrNotFound
}

// Save registers list for a Project in place of the commands that version
// names. Runs keep what they ran under.
func (r *Runner) Save(ctx context.Context, project, version string, list []Command) ([]Command, error) {
	var saved []Command
	err := r.transact(ctx, func(tx *sql.Tx) error {
		now, err := listCommands(ctx, tx, project)
		if err != nil {
			return err
		}
		if Version(now) != version {
			return ErrConflict
		}
		known := map[string]bool{}
		for _, c := range now {
			known[c.ID] = true
		}
		if saved, err = clean(list, known); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM project_commands WHERE project=?", project); err != nil {
			return err
		}
		for i, c := range saved {
			if _, err = tx.ExecContext(ctx, "INSERT INTO project_commands(id,project,kind,name,minutes,position,script) VALUES(?,?,?,?,?,?,?)",
				c.ID, project, c.Kind, c.Name, c.Minutes, i, c.Script); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Without a preparation there is none to wait for.
	return saved, r.gateAgain(ctx)
}

func (r *Runner) transact(ctx context.Context, f func(*sql.Tx) error) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := f(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func insertRun(ctx context.Context, q queries, run Run) error {
	_, err := q.ExecContext(ctx, `INSERT INTO command_runs(`+runColumns+`,cut,output) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,0,'')`,
		run.ID, run.Project, run.Workspace, run.Command, run.Kind, run.Name, run.State, run.Exit, run.Reason, run.Head, run.Tree,
		run.Created, run.Started, run.Ended)
	return err
}

// Latest lists the last run of every command in a Workspace. A run of a command
// that is no longer registered is among them.
func (r *Runner) Latest(ctx context.Context, workspace string) ([]Run, error) {
	return listRuns(ctx, r.db, "WHERE rowid IN (SELECT max(rowid) FROM command_runs WHERE workspace=? GROUP BY command) ORDER BY rowid DESC", workspace)
}

// Recent lists the last runs in a Workspace, the latest first. The last run of
// every command is among them, however long ago it was.
func (r *Runner) Recent(ctx context.Context, workspace string, limit int) ([]Run, error) {
	return listRuns(ctx, r.db, `WHERE rowid IN (SELECT rowid FROM (SELECT rowid FROM command_runs WHERE workspace=?1 ORDER BY rowid DESC LIMIT ?2)
		UNION SELECT max(rowid) FROM command_runs WHERE workspace=?1 GROUP BY command) ORDER BY rowid DESC`, workspace, limit)
}

// Output returns a run with the end of what it printed, and whether something
// came before that.
func (r *Runner) Output(ctx context.Context, id string) (run Run, output string, cut bool, err error) {
	run, err = scanRun(r.db.QueryRowContext(ctx, "SELECT "+runColumns+",cut,output FROM command_runs WHERE id=?", id).Scan, &cut, &output)
	if errors.Is(err, sql.ErrNoRows) {
		return run, "", false, ErrNotFound
	}
	if err == nil && run.State == Running {
		if now := r.live(id); now != nil {
			output, cut = now.text()
		}
	}
	return run, output, cut, err
}

// Active lists the runs that have not ended, of a Project or a Workspace or,
// with neither, of all.
func (r *Runner) Active(ctx context.Context, project, workspace string) ([]Run, error) {
	return listRuns(ctx, r.db, "WHERE state IN ('waiting','running') AND (?='' OR project=?) AND (?='' OR workspace=?) ORDER BY rowid",
		project, project, workspace, workspace)
}

// Prune drops what belongs to Projects that are no longer registered. A
// release before v0.12.0 leaves it when it unregisters one. The runs in a
// Worktree that was put away stay until newer ones push them out (trim): a
// task tells of them.
func (r *Runner) Prune(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM project_commands WHERE project NOT IN (SELECT id FROM projects);
		DELETE FROM command_runs WHERE project NOT IN (SELECT id FROM projects)`)
	return err
}

// trim keeps the last runs of a Project, and the last one of every command in
// every Workspace there is: it is the state the command left there.
func (r *Runner) trim(ctx context.Context, project string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM command_runs WHERE project=? AND state NOT IN ('waiting','running')
		AND rowid NOT IN (SELECT rowid FROM command_runs WHERE project=? ORDER BY rowid DESC LIMIT ?)
		AND rowid NOT IN (SELECT max(rowid) FROM command_runs WHERE project=? AND workspace IN (SELECT id FROM workspaces) GROUP BY workspace, command)`,
		project, project, keptRuns, project)
	return err
}
