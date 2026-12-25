package ade

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"

	"ez-code/internal/tasks"
)

// The child runs the Daemon's real review or handoff route, including
// Git, the work store, the queue and the receipt. Only Native is a fixture.
// Kill it on an SQLite write, before commit, or just after commit and before
// it can notify the queue or send an HTTP response.
func TestWorkRecoveryAfterKill(t *testing.T) {
	const stopAt = "EZ_CODE_TEST_WORK_STOP_AT"
	if point := os.Getenv(stopAt); point != "" {
		runUntilWorkWrite(t, point)
		return
	}
	for _, kind := range []string{"review", "handoff"} {
		stages := []string{"task_links", "tasks", "task_history", "prompt_queue", "work_requests", "commit", "publish"}
		if kind == "review" {
			stages = append(stages, "task_reviews", "work_openings")
		} else {
			stages = append(stages, "notes", "task_links_2", "task_history_2")
		}
		for _, stage := range stages {
			point := kind + "/" + stage
			t.Run(point, func(t *testing.T) {
				dir := t.TempDir()
				event := killDuringWrite(t, dir, point, stopAt)
				registry, _, err := openProjects(event.Root, "")
				if err != nil {
					t.Fatal(err)
				}
				defer registry.db.Close()
				db := registry.db
				var integrity string
				if err := db.QueryRow("PRAGMA integrity_check").Scan(&integrity); err != nil || integrity != "ok" {
					t.Fatal("integrity", integrity, err)
				}
				expected := workRecords{}
				if stage == "publish" {
					expected.links, expected.history, expected.queue, expected.receipts, expected.matched = 1, 1, 1, 1, 1
					if kind == "review" {
						expected.reviews = 1
					} else {
						expected.notes = 1
						expected.links++
						expected.history++
					}
				} else if kind == "review" {
					// Its unused Native session is recorded before the transaction.
					// The next Daemon can now recover that session.
					expected.openings = 1
				}
				if got := readWorkRecords(t, db, event.History); got != expected {
					t.Fatalf("reopened database: got %+v want %+v", got, expected)
				}
			})
		}
	}
}

func killDuringWrite(t *testing.T, dir, point, stopAt string) workStop {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWorkRecoveryAfterKill$")
	// Go's testing.TempDir prefers GOTMPDIR. Keep the child's files under
	// the parent's cleanup even when the two temp locations usually differ.
	cmd.Env = append(os.Environ(), "TMPDIR="+dir, "GOTMPDIR="+dir, stopAt+"="+point)
	cmd.ExtraFiles = []*os.File{writer}
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	err = cmd.Start()
	writer.Close()
	if err != nil {
		t.Fatal(err)
	}
	var event workStop
	readErr := json.NewDecoder(reader).Decode(&event)
	if readErr == nil && event.PID == cmd.Process.Pid && event.Point == point {
		err = cmd.Process.Kill()
	} else {
		cancel()
	}
	var exited *exec.ExitError
	waitErr := cmd.Wait()
	if err != nil || readErr != nil || event.PID != cmd.Process.Pid || event.Point != point || ctx.Err() != nil ||
		bytes.Contains(log.Bytes(), []byte("WARNING: DATA RACE")) ||
		!errors.As(waitErr, &exited) || exited.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatalf("marker=%+v read=%v kill=%v wait=%v context=%v: %.512s", event, readErr, err, waitErr, ctx.Err(), log.String())
	}
	rel, err := filepath.Rel(dir, event.Root)
	if err != nil || !filepath.IsLocal(rel) {
		t.Fatal("unexpected fixture root")
	}
	return event
}

type workStop struct {
	PID, History int
	Point, Root  string
}

func runUntilWorkWrite(t *testing.T, point string) {
	f := newReviewFixture(t)
	f.changes(t)
	var event workStop
	event.PID, event.Point = os.Getpid(), point
	var name, file string
	var seq int
	if err := f.db.QueryRow("PRAGMA database_list").Scan(&seq, &name, &file); err != nil {
		t.Fatal(err)
	}
	event.Root = filepath.Dir(file)
	if err := f.db.QueryRow("SELECT count(*) FROM task_history").Scan(&event.History); err != nil {
		t.Fatal(err)
	}
	kind, target, _ := strings.Cut(point, "/")
	stop := func(stage string) {
		if target == stage {
			marker := os.NewFile(3, "stop")
			if marker == nil || json.NewEncoder(marker).Encode(event) != nil {
				panic("could not report stop")
			}
			<-t.Context().Done()
		}
	}
	// Hooks belong to a physical connection. A pool can discard even its
	// only idle connection between the setup and the actual write. Give the
	// task store a pool on the same database with hooks on every connection.
	// This driver is registered only in the single-shot child process.
	const driverName = "sqlite3-work-stop"
	sql.Register(driverName, &sqlite3.SQLiteDriver{ConnectHook: func(c *sqlite3.SQLiteConn) error {
		writes := map[string]int{}
		c.RegisterUpdateHook(func(op int, _ string, table string, _ int64) {
			if table == "work_openings" && op != sqlite3.SQLITE_DELETE {
				return
			}
			writes[table]++
			if writes[table] == 2 {
				stop(table + "_2")
			}
			stop(table)
		})
		c.RegisterCommitHook(func() int {
			if writes["work_requests"] > 0 {
				stop("commit")
			}
			return 0
		})
		return nil
	}})
	db, err := sql.Open(driverName, sqliteDSN(file))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxIdleConns(0) // Make connection turnover part of the test.
	f.s.tasks.store = tasks.New(db, f.s.tasks.now, func(string) { stop("publish") })
	request := managedRequestID(2)
	if kind == "review" {
		code, _ := f.ask(t, request)
		t.Fatalf("review returned %d before %s", code, point)
	}
	w := f.call(t, "POST", "/api/sessions/"+f.chat.Key+"/handoff", obj{"requestId": request})
	t.Fatalf("handoff returned %d before %s", w.Code, point)
}

type workRecords struct {
	links, history, notes, reviews, queue, receipts, openings, matched int
}

func readWorkRecords(t *testing.T, db *sql.DB, history int) workRecords {
	t.Helper()
	var r workRecords
	err := db.QueryRow(`SELECT
  (SELECT count(*)-1 FROM task_links),
  (SELECT count(*)-? FROM task_history),
  (SELECT count(*) FROM notes),
  (SELECT count(*) FROM task_reviews),
  (SELECT count(*) FROM prompt_queue),
  (SELECT count(*)-1 FROM work_requests),
  (SELECT count(*) FROM work_openings),
  (SELECT count(*) FROM work_requests r JOIN prompt_queue q ON q.id=r.id
   JOIN task_links l ON l.item=r.task
   WHERE (l.kind='note' AND l.target=r.note AND r.asked=1 AND q.session='native~ses_home')
      OR (l.kind='session' AND l.target=r.session AND q.session=r.session AND q.workspace=r.workspace))`, history).Scan(&r.links, &r.history, &r.notes, &r.reviews, &r.queue, &r.receipts, &r.openings, &r.matched)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
