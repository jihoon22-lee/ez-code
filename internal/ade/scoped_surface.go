package ade

import "database/sql"

// A scoped surface is what an agent shows in the panel of its session's
// Workspace or Project rather than in its own timeline. The store keeps one
// row per slot (scoped_surfaces): a Workspace's panel goes when the Workspace
// is detached, a Project's and its Workspaces' when the Project is
// unregistered.

// scopedColumns are the columns of a stored slot, in order.
const scopedColumns = "id,scope,project,workspace,slot,provider,native,message,call_id,epoch,revision,version,created,updated,document,actions"

// pruneScopedSurfaces removes the panels of Projects and Workspaces that are
// no longer registered. A release before v0.9.1 does not know the table, so
// it leaves them when it unregisters one.
func pruneScopedSurfaces(db *sql.DB) error {
	_, err := db.Exec(`DELETE FROM scoped_surfaces WHERE project NOT IN (SELECT id FROM projects)
		OR scope='workspace' AND NOT EXISTS (SELECT 1 FROM workspaces w WHERE w.id=scoped_surfaces.workspace AND w.project=scoped_surfaces.project)`)
	return err
}
