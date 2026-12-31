package ade

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A storeSchema is what a registry database declares: its tables, indexes
// and virtual tables as SQLite records them, and each table's columns. The
// recorded ones under testdata were read from databases that real Daemons
// created (see TestRecordStoreSchema).
type storeSchema struct {
	Release     string                   `json:"release"`
	UserVersion int                      `json:"userVersion"`
	Objects     []storeObject            `json:"objects"`
	Columns     map[string][]storeColumn `json:"columns"`
}

type storeObject struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Table string `json:"table"`
	SQL   string `json:"sql"`
}

type storeColumn struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	NotNull bool   `json:"notNull,omitempty"`
	Default string `json:"default,omitempty"`
	PK      int    `json:"pk,omitempty"`
}

func readStoreSchema(t *testing.T, db *sql.DB, release string) storeSchema {
	t.Helper()
	schema := storeSchema{Release: release, Columns: map[string][]storeColumn{}}
	if err := db.QueryRow("PRAGMA user_version").Scan(&schema.UserVersion); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query("SELECT type,name,tbl_name,coalesce(sql,'') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type,name")
	if err != nil {
		t.Fatal(err)
	}
	var virtual []string
	for rows.Next() {
		var o storeObject
		if err := rows.Scan(&o.Type, &o.Name, &o.Table, &o.SQL); err != nil {
			t.Fatal(err)
		}
		o.SQL = strings.Join(strings.Fields(o.SQL), " ")
		if strings.HasPrefix(o.SQL, "CREATE VIRTUAL TABLE") {
			virtual = append(virtual, o.Name)
		}
		schema.Objects = append(schema.Objects, o)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	// The tables a virtual table keeps its data in are the module's, not
	// ez-code's declaration.
	schema.Objects = slices.DeleteFunc(schema.Objects, func(o storeObject) bool {
		return slices.ContainsFunc(virtual, func(v string) bool { return strings.HasPrefix(o.Name, v+"_") })
	})
	for _, o := range schema.Objects {
		if o.Type != "table" || slices.Contains(virtual, o.Name) {
			continue
		}
		columns, err := db.Query("SELECT name,type,\"notnull\",coalesce(dflt_value,''),pk FROM pragma_table_info(?) ORDER BY cid", o.Name)
		if err != nil {
			t.Fatal(err)
		}
		for columns.Next() {
			var c storeColumn
			if err := columns.Scan(&c.Name, &c.Type, &c.NotNull, &c.Default, &c.PK); err != nil {
				t.Fatal(err)
			}
			schema.Columns[o.Name] = append(schema.Columns[o.Name], c)
		}
		if err := columns.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return schema
}

func recordedStoreSchema(t *testing.T, name string) storeSchema {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var schema storeSchema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	return schema
}

// TestRecordStoreSchema is how the files under testdata are written. Given
// EZ_CODE_RECORD_STORE_SCHEMA="<database>|<release>|<file under testdata>"
// it reads the database a Daemon of that release created (opened read-only)
// and writes what it declares. Without the variable it does nothing.
func TestRecordStoreSchema(t *testing.T) {
	spec := os.Getenv("EZ_CODE_RECORD_STORE_SCHEMA")
	if spec == "" {
		return
	}
	parts := strings.Split(spec, "|")
	if len(parts) != 3 {
		t.Fatalf("EZ_CODE_RECORD_STORE_SCHEMA = %q", spec)
	}
	db, err := sql.Open("sqlite3", "file:"+parts[0]+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	raw, err := json.MarshalIndent(readStoreSchema(t, db, parts[1]), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("testdata", parts[2]), append(raw, '\n'), 0644); err != nil {
		t.Fatal(err)
	}
}

// storeSchemaLosses lists what a database of an earlier release declares
// that the later schema does not: a table, index or column that is gone, or
// a column whose type, default, NOT NULL or key position changed. A later
// release may add; a Daemon of the earlier release must still find what it
// reads and writes after a rollback.
func storeSchemaLosses(earlier, later storeSchema) []string {
	var losses []string
	has := map[string]storeObject{}
	for _, o := range later.Objects {
		has[o.Type+" "+o.Name] = o
	}
	for _, o := range earlier.Objects {
		now, ok := has[o.Type+" "+o.Name]
		switch {
		case !ok:
			losses = append(losses, o.Type+" "+o.Name+" is gone")
		case o.Type != "table" && now.SQL != o.SQL:
			losses = append(losses, o.Type+" "+o.Name+" changed: "+now.SQL)
		case o.Type == "table" && earlier.Columns[o.Name] == nil && now.SQL != o.SQL:
			losses = append(losses, "virtual table "+o.Name+" changed: "+now.SQL)
		}
	}
	for table, columns := range earlier.Columns {
		current := map[string]storeColumn{}
		for _, c := range later.Columns[table] {
			current[c.Name] = c
		}
		for _, c := range columns {
			if now, ok := current[c.Name]; !ok {
				if _, kept := has["table "+table]; kept {
					losses = append(losses, "column "+table+"."+c.Name+" is gone")
				}
			} else if !reflect.DeepEqual(now, c) {
				losses = append(losses, "column "+table+"."+c.Name+" changed")
			}
		}
	}
	slices.Sort(losses)
	return losses
}

// The published releases a Daemon may be rolled back to on a registry this
// tree opened. Each record was read from a database the published Daemon of
// that release created in a throwaway root (see TestRecordStoreSchema).
var previousStoreReleases = []string{"0.8.1", "0.9.0", "0.9.1", "0.11.0", "0.12.0", "0.13.0", "0.14.1", "0.14.2"}

func previousStoreSchema(t *testing.T, release string) storeSchema {
	t.Helper()
	schema := recordedStoreSchema(t, "store-schema-v"+release+".json")
	if schema.Release != release {
		t.Fatalf("store-schema-v%s.json records release %q", release, schema.Release)
	}
	return schema
}

// The schema this tree's Daemon creates keeps everything each earlier
// release declares, and the comparison notices a column, an index or a
// table that went away.
func TestTheStoreKeepsWhatThePreviousReleasesDeclare(t *testing.T) {
	current := recordedStoreSchema(t, "store-schema.json")
	for _, release := range previousStoreReleases {
		t.Run(release, func(t *testing.T) {
			previous := previousStoreSchema(t, release)
			if previous.UserVersion != 6 || current.UserVersion != 6 {
				t.Fatalf("user_version %d -> %d: a v0.7.1 Daemon refuses anything above 6", previous.UserVersion, current.UserVersion)
			}
			if losses := storeSchemaLosses(previous, current); len(losses) != 0 {
				t.Fatalf("the store lost what v%s declares:\n%s", release, strings.Join(losses, "\n"))
			}
			broken := recordedStoreSchema(t, "store-schema.json")
			broken.Columns["prompt_queue"] = broken.Columns["prompt_queue"][1:]
			broken.Columns["usage_ledger"][0].Type = "BLOB"
			broken.Objects = slices.DeleteFunc(broken.Objects, func(o storeObject) bool {
				return o.Name == "idx_usage_ledger_created" || o.Name == "session_archives"
			})
			delete(broken.Columns, "session_archives")
			want := []string{
				"column prompt_queue." + previous.Columns["prompt_queue"][0].Name + " is gone",
				"column usage_ledger." + previous.Columns["usage_ledger"][0].Name + " changed",
				"index idx_usage_ledger_created is gone",
				"table session_archives is gone",
			}
			if got := storeSchemaLosses(previous, broken); !reflect.DeepEqual(got, want) {
				t.Fatalf("losses = %q, want %q", got, want)
			}
		})
	}
}

// What v0.9.0 added (shared values, the answer about a Project's config, the
// time of a prompt receipt) only the v0.9.0 record guards: a store without it
// loses nothing v0.8.1 declares, and a v0.9.0 Daemon rolled back to it would
// not find what it reads.
func TestOnlyTheV090RecordGuardsWhatV090Added(t *testing.T) {
	broken := recordedStoreSchema(t, "store-schema.json")
	broken.Objects = slices.DeleteFunc(broken.Objects, func(o storeObject) bool { return o.Name == "shared_values" })
	delete(broken.Columns, "shared_values")
	for _, table := range []string{"projects", "prompt_receipts"} {
		broken.Columns[table] = slices.DeleteFunc(slices.Clone(broken.Columns[table]), func(c storeColumn) bool {
			return c.Name == "config_trusted" || c.Name == "created"
		})
	}
	if got := storeSchemaLosses(previousStoreSchema(t, "0.8.1"), broken); len(got) != 0 {
		t.Fatalf("v0.8.1 declared what v0.9.0 added: %q", got)
	}
	want := []string{"column projects.config_trusted is gone", "column prompt_receipts.created is gone", "table shared_values is gone"}
	if got := storeSchemaLosses(previousStoreSchema(t, "0.9.0"), broken); !reflect.DeepEqual(got, want) {
		t.Fatalf("losses = %q, want %q", got, want)
	}
}

// applyTestStoreSchema brings a bare database to the registry schema that
// openProjects gives: the versioned part migrate() runs, then the additive
// steps. Tests that hand a database of their own to a feature opener use it.
func applyTestStoreSchema(t testing.TB, db *sql.DB) {
	t.Helper()
	if err := (&projectRegistry{db: db, host: "host-store-schema-test"}).migrate(""); err != nil {
		t.Fatal(err)
	}
	if err := applyStoreSchema(db, ""); err != nil {
		t.Fatal(err)
	}
}

// storeSchemaDiff lists every object and column in which got differs from
// want, and a different user_version.
func storeSchemaDiff(want, got storeSchema) []string {
	var diff []string
	if want.UserVersion != got.UserVersion {
		diff = append(diff, fmt.Sprintf("user_version %d, want %d", got.UserVersion, want.UserVersion))
	}
	objects := func(s storeSchema) map[string]storeObject {
		m := map[string]storeObject{}
		for _, o := range s.Objects {
			m[o.Type+" "+o.Name] = o
		}
		return m
	}
	wantObjects, gotObjects := objects(want), objects(got)
	for key, o := range wantObjects {
		if g, ok := gotObjects[key]; !ok {
			diff = append(diff, key+" is missing")
		} else if g != o {
			diff = append(diff, fmt.Sprintf("%s declares %+v, want %+v", key, g, o))
		}
	}
	for key := range gotObjects {
		if _, ok := wantObjects[key]; !ok {
			diff = append(diff, key+" is not in the record")
		}
	}
	for table, columns := range want.Columns {
		if !reflect.DeepEqual(got.Columns[table], columns) {
			diff = append(diff, fmt.Sprintf("columns of %s: %+v, want %+v", table, got.Columns[table], columns))
		}
	}
	for table := range got.Columns {
		if _, ok := want.Columns[table]; !ok {
			diff = append(diff, "columns of "+table+" are not in the record")
		}
	}
	slices.Sort(diff)
	return diff
}

// Only the two FTS5 search indexes are optional. Older releases had
// message_search_terms alone. Neither the source text nor any other
// table is optional in the plain SQLite build.
func omittedSearchTable(o storeObject) bool {
	return !storeHasFTS5 && o.Type == "table" &&
		(o.Name == "message_search_terms" || o.Name == "message_chunks_fts") &&
		strings.HasPrefix(o.SQL, "CREATE VIRTUAL TABLE ") && strings.Contains(o.SQL, " USING fts5(")
}

// expectedStoreSchema is the record of this tree as this build declares it.
func expectedStoreSchema(t *testing.T, name string) storeSchema {
	t.Helper()
	schema := recordedStoreSchema(t, name)
	schema.Objects = slices.DeleteFunc(schema.Objects, omittedSearchTable)
	return schema
}

func checkSearchBackend(t *testing.T, db *sql.DB) {
	t.Helper()
	var fts, current bool
	if err := db.QueryRow("SELECT EXISTS (SELECT 1 FROM pragma_module_list WHERE name='fts5')").Scan(&fts); err != nil {
		t.Fatal(err)
	}
	if fts != storeHasFTS5 {
		t.Fatalf("this build has FTS5 = %v, the build tag says %v", fts, storeHasFTS5)
	}
	if err := db.QueryRow("SELECT terms_current FROM message_search_backend WHERE id=1").Scan(&current); err != nil {
		t.Fatal(err)
	}
	if current != storeHasFTS5 {
		t.Fatalf("message_search_backend.terms_current = %v, want %v", current, storeHasFTS5)
	}
	var chunksCurrent bool
	if err := db.QueryRow("SELECT chunks_current FROM message_chunks_backend WHERE id=1").Scan(&chunksCurrent); err != nil {
		t.Fatal(err)
	}
	if chunksCurrent != storeHasFTS5 {
		t.Fatalf("message_chunks_backend.chunks_current = %v, want %v", chunksCurrent, storeHasFTS5)
	}
}

// Right after openProjects a new registry declares exactly what this tree
// records, with nothing left for a later start-up step to add.
func TestANewStoreDeclaresTheRecordedSchema(t *testing.T) {
	registry, _, err := openProjects(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	want := expectedStoreSchema(t, "store-schema.json")
	got := readStoreSchema(t, registry.db, want.Release)
	if got.UserVersion != 6 {
		t.Fatalf("user_version %d: a v0.7.1 Daemon refuses anything above 6", got.UserVersion)
	}
	if diff := storeSchemaDiff(want, got); len(diff) != 0 {
		t.Fatalf("a new store differs from testdata/store-schema.json:\n%s", strings.Join(diff, "\n"))
	}
	checkSearchBackend(t, registry.db)
}

// A store an earlier release created, opened by this tree, loses nothing
// that release reads or writes after a rollback, and has the columns this
// tree declares.
func TestAStoreOfAPreviousReleaseOpensWithoutLosses(t *testing.T) {
	for _, release := range previousStoreReleases {
		t.Run(release, func(t *testing.T) { openPreviousStore(t, previousStoreSchema(t, release)) })
	}
}

func openPreviousStore(t *testing.T, previous storeSchema) {
	t.Helper()
	root := t.TempDir()
	db, err := sql.Open("sqlite3", sqliteDSN(filepath.Join(root, "projects.sqlite")))
	if err != nil {
		t.Fatal(err)
	}
	// Tables before the indexes on them; a build without FTS5 cannot create
	// virtual search tables. Expect only those absent from this fixture.
	var tables, indexes, want []string
	for _, o := range previous.Objects {
		switch {
		case o.Type == "index":
			indexes = append(indexes, o.SQL)
		case omittedSearchTable(o):
			want = append(want, "table "+o.Name+" is gone")
		default:
			tables = append(tables, o.SQL)
		}
	}
	for _, stmt := range append(tables, indexes...) {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	host, err := localHostID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO registry_host(id) VALUES(?); PRAGMA user_version=6", host); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	registry, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer registry.db.Close()
	got := readStoreSchema(t, registry.db, "")
	if got.UserVersion != 6 {
		t.Fatalf("user_version %d: a v0.7.1 Daemon refuses anything above 6", got.UserVersion)
	}
	slices.Sort(want)
	if losses := storeSchemaLosses(previous, got); !reflect.DeepEqual(losses, want) {
		t.Fatalf("the store lost what v%s declares: %q, want %q", previous.Release, losses, want)
	}
	if current := recordedStoreSchema(t, "store-schema.json"); !reflect.DeepEqual(got.Columns, current.Columns) {
		t.Fatalf("columns differ from testdata/store-schema.json:\n%s", strings.Join(storeSchemaDiff(storeSchema{UserVersion: 6, Columns: current.Columns}, storeSchema{UserVersion: 6, Columns: got.Columns}), "\n"))
	}
	checkSearchBackend(t, registry.db)
}

// The Gateway's own database declares its browser sessions and nothing else.
func TestANewGatewayStoreDeclaresBrowserSessions(t *testing.T) {
	b, err := openBrowserSessions(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer b.db.Close()
	want := storeSchema{
		Objects: []storeObject{{Type: "table", Name: "browser_sessions", Table: "browser_sessions",
			SQL: "CREATE TABLE browser_sessions( id TEXT PRIMARY KEY, digest TEXT UNIQUE NOT NULL, name TEXT NOT NULL, created INTEGER NOT NULL, expires INTEGER NOT NULL, legacy INTEGER NOT NULL)"}},
		Columns: map[string][]storeColumn{"browser_sessions": {
			{Name: "id", Type: "TEXT", PK: 1},
			{Name: "digest", Type: "TEXT", NotNull: true},
			{Name: "name", Type: "TEXT", NotNull: true},
			{Name: "created", Type: "INTEGER", NotNull: true},
			{Name: "expires", Type: "INTEGER", NotNull: true},
			{Name: "legacy", Type: "INTEGER", NotNull: true},
		}},
	}
	if diff := storeSchemaDiff(want, readStoreSchema(t, b.db, "")); len(diff) != 0 {
		t.Fatalf("the Gateway store differs:\n%s", strings.Join(diff, "\n"))
	}
	var unique int
	if err := b.db.QueryRow(`SELECT count(*) FROM pragma_index_list('browser_sessions') WHERE "unique"=1`).Scan(&unique); err != nil || unique != 2 {
		t.Fatalf("browser_sessions has %d unique indexes: %v", unique, err)
	}
}

// storeDDL is a statement that declares schema. A TEMP table is a
// connection's scratch space, not the store, and does not match.
var storeDDL = regexp.MustCompile(`(?is)\b(?:CREATE\s+(?:UNIQUE\s+)?INDEX|CREATE\s+(?:VIRTUAL\s+)?TABLE|ALTER\s+TABLE|DROP\s+(?:TABLE|INDEX))\b`)

// Only store_schema.go declares schema, so that one file says what the store
// is and no feature adds a table on its own schedule.
func TestOnlyTheStoreSchemaDeclaresSchema(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	declares := false
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, at := range storeDDL.FindAllIndex(raw, -1) {
			if file == "store_schema.go" {
				declares = true
				continue
			}
			line := 1 + strings.Count(string(raw[:at[0]]), "\n")
			found = append(found, fmt.Sprintf("%s:%d: %s", file, line, raw[at[0]:at[1]]))
		}
	}
	if !declares {
		t.Fatal("store_schema.go declares nothing the scan recognises")
	}
	if len(found) != 0 {
		t.Fatalf("schema declared outside store_schema.go:\n%s", strings.Join(found, "\n"))
	}
}
