package ade

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func scopedPanel(title string) surfaceDocument {
	return surfaceDocument{Kind: "panel", Title: title, Fallback: title + " in text.",
		Blocks: []surfaceBlock{{Kind: "text", Label: "Build", Text: "green"}}}
}

// A Workspace's panels go when it is detached, a Project's and its
// Workspaces' when it is unregistered, and what a release that does not know
// the table left behind goes when the store is next opened.
func TestPanelsGoWithTheirWorkspaceAndProject(t *testing.T) {
	root := t.TempDir()
	main, linked := lifecycleWorktrees(t, root)
	plain := filepath.Join(root, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	reg, _, err := openProjects(root, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { reg.db.Close() }()
	project, err := reg.register("main", main, "")
	if err != nil {
		t.Fatal(err)
	}
	if project, err = reg.attachWorkspace(project.ID, linked, false); err != nil || len(project.Workspaces) != 2 {
		t.Fatalf("attach = %+v, %v", project, err)
	}
	other, err := reg.register("plain", plain, "")
	if err != nil {
		t.Fatal(err)
	}
	kept, detached := project.Workspaces[0], project.Workspaces[1]
	insert := func(id, scope, project, workspace string) {
		t.Helper()
		if _, err := reg.db.Exec("INSERT INTO scoped_surfaces("+scopedColumns+`) VALUES(?,?,?,?,'slot','provider','ses_owner','msg','call','epoch',1,'version',0,?,?,'[]')`,
			id, scope, project, workspace, time.Now().UnixMilli(), string(surfaceJSON(scopedPanel("Panel")))); err != nil {
			t.Fatal(err)
		}
	}
	left := func() []string {
		t.Helper()
		rows, err := reg.db.Query("SELECT id FROM scoped_surfaces ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		ids := []string{}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return ids
	}
	insert("a-project", "project", project.ID, "")
	insert("b-kept", "workspace", project.ID, kept.ID)
	insert("c-detached", "workspace", project.ID, detached.ID)
	insert("d-other", "project", other.ID, "")
	insert("e-other-workspace", "workspace", other.ID, other.Workspaces[0].ID)

	if _, err := reg.detachWorkspace(project.ID, detached.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := left(), []string{"a-project", "b-kept", "d-other", "e-other-workspace"}; !slices.Equal(got, want) {
		t.Fatalf("after the detach = %q, want %q", got, want)
	}

	insert("f-orphan-project", "project", "gone", "")
	insert("g-orphan-workspace", "workspace", project.ID, "workspace-gone")
	reg.db.Close()
	if reg, _, err = openProjects(root, ""); err != nil {
		t.Fatal(err)
	}
	if got, want := left(), []string{"a-project", "b-kept", "d-other", "e-other-workspace"}; !slices.Equal(got, want) {
		t.Fatalf("after opening the store again = %q, want %q", got, want)
	}

	if err := reg.unlink(project.ID); err != nil {
		t.Fatal(err)
	}
	if got, want := left(), []string{"d-other", "e-other-workspace"}; !slices.Equal(got, want) {
		t.Fatalf("after the unregistration = %q, want %q", got, want)
	}
}
