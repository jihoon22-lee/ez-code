package ade

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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

// The schema this tree's Daemon creates keeps everything v0.8.1 declares,
// and the comparison notices a column, an index or a table that went away.
func TestTheStoreKeepsWhatThePreviousReleaseDeclares(t *testing.T) {
	previous, current := recordedStoreSchema(t, "store-schema-v0.8.1.json"), recordedStoreSchema(t, "store-schema.json")
	if previous.UserVersion != 6 || current.UserVersion != 6 {
		t.Fatalf("user_version %d -> %d: a v0.7.1 Daemon refuses anything above 6", previous.UserVersion, current.UserVersion)
	}
	if losses := storeSchemaLosses(previous, current); len(losses) != 0 {
		t.Fatalf("the store lost what v0.8.1 declares:\n%s", strings.Join(losses, "\n"))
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
}
