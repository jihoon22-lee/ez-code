package tasks

import "strings"

// Schema creates the tables. It runs on every start and does nothing when they
// are there. Rows stay when a Project is unregistered: its place finds them
// again.
//
// The long texts are the last columns. A list reads what stands before them,
// and SQLite has to go through all pages of a text to reach what stands behind
// it. In tasks_order closed is 0 for every open task, so that the one index
// has the open tasks by position and the done ones by when they were done.
//
// Two times say what is news of a session a task was given to: decided, when
// the user or an agent last gave the task its status, and heard, up to when
// the task knows of the runs of a linked session.
//
// retry is the user's word that checks which fail go back to the session at
// work on the task.
var Schema = `CREATE TABLE IF NOT EXISTS task_places(
	place TEXT PRIMARY KEY, name TEXT NOT NULL, next INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS tasks(
	id TEXT PRIMARY KEY, place TEXT NOT NULL, number INTEGER NOT NULL,
	title TEXT NOT NULL, status TEXT NOT NULL, priority INTEGER NOT NULL,
	starts TEXT NOT NULL, due TEXT NOT NULL,
	position INTEGER NOT NULL, revision INTEGER NOT NULL, author TEXT NOT NULL,
	created INTEGER NOT NULL, updated INTEGER NOT NULL, closed INTEGER NOT NULL,
	decided INTEGER NOT NULL, retry INTEGER NOT NULL, criteria TEXT NOT NULL, body TEXT NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS tasks_number ON tasks(place, number);
CREATE INDEX IF NOT EXISTS tasks_order ON tasks(place, status, closed, position);
CREATE INDEX IF NOT EXISTS tasks_overview ON tasks(place, status, position, due, priority, updated, id);
CREATE TABLE IF NOT EXISTS notes(
	id TEXT PRIMARY KEY, place TEXT NOT NULL, title TEXT NOT NULL, pinned INTEGER NOT NULL,
	revision INTEGER NOT NULL, author TEXT NOT NULL, editor TEXT NOT NULL,
	created INTEGER NOT NULL, updated INTEGER NOT NULL, body TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS notes_place ON notes(place, updated);
CREATE TABLE IF NOT EXISTS task_links(
	item TEXT NOT NULL, kind TEXT NOT NULL, target TEXT NOT NULL, label TEXT NOT NULL,
	role TEXT NOT NULL, created INTEGER NOT NULL, heard INTEGER NOT NULL,
	PRIMARY KEY(item, kind, target));
CREATE INDEX IF NOT EXISTS task_links_target ON task_links(kind, target);
CREATE TABLE IF NOT EXISTS task_history(
	id INTEGER PRIMARY KEY, item TEXT NOT NULL, at INTEGER NOT NULL, actor TEXT NOT NULL,
	session TEXT NOT NULL, kind TEXT NOT NULL, detail TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS task_history_item ON task_history(item, id);
CREATE TABLE IF NOT EXISTS task_revisions(place TEXT NOT NULL, revision INTEGER NOT NULL, item TEXT NOT NULL,
	PRIMARY KEY(place,revision)) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS revision_limit AFTER INSERT ON task_revisions BEGIN
	DELETE FROM task_revisions WHERE place=NEW.place AND revision<=NEW.revision-64;
END;` + revisionTriggers()

// The last 64 row changes let a reader refresh a snapshot after a small
// edit. Leave only the IDs. Every writer participates, including a purge
// and an earlier Daemon after a rollback.
func revisionTriggers() string {
	var ddl strings.Builder
	for _, table := range []string{"tasks", "notes", "task_links", "task_history"} {
		moved := "OLD.item <> NEW.item"
		if table == "tasks" || table == "notes" {
			moved = "OLD.place <> NEW.place OR OLD.id <> NEW.id"
		}
		log := func(row, when string) string {
			rows := "SELECT " + row + ".place AS location, " + row + ".id AS changed"
			if table == "task_links" || table == "task_history" {
				rows = "SELECT place AS location,id AS changed FROM tasks WHERE id=" + row + ".item UNION ALL SELECT place,id FROM notes WHERE id=" + row + ".item"
			}
			return "INSERT INTO task_revisions(place,revision,item) SELECT location," +
				"coalesce((SELECT max(revision) FROM task_revisions WHERE place=location),0)+1,changed FROM (" + rows + ")" + when + "; "
		}
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			ddl.WriteString("CREATE TRIGGER IF NOT EXISTS revision_" + table + "_" + op + " AFTER " + op + " ON " + table + " BEGIN ")
			if op == "DELETE" {
				ddl.WriteString(log("OLD", ""))
			} else {
				ddl.WriteString(log("NEW", ""))
				if op == "UPDATE" {
					// A move changes two items, even within one place.
					ddl.WriteString(log("OLD", " WHERE "+moved))
				}
			}
			ddl.WriteString("END;")
		}
	}
	return ddl.String()
}
