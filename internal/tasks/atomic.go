package tasks

import (
	"context"
	"database/sql"
)

// Writer changes one place in the transaction that also records an action
// in the Daemon. It and the SQL transaction are valid only inside WriteWith.
// No notification is sent until both changes have committed.
type Writer struct{ w *txn }

// WriteWith is for the Daemon's actions that cross the task store boundary.
// Returning false rolls back (including on a repeated request).
func (s *Store) WriteWith(ctx context.Context, place string, by Actor, do func(*Writer, *sql.Tx) (bool, error)) error {
	return s.write(ctx, place, by, func(w *txn) (bool, error) { return do(&Writer{w}, w.tx) })
}

// CheckAssignment refuses a handoff or review if its task changed hands
// while the caller was gathering Git evidence or opening the review.
// A review must follow the latest assignee. A handoff may come from
// any session still assigned to the task.
func (a *Writer) CheckAssignment(previous Row, session string, latest bool) error {
	t, err := a.w.task(previous.ID)
	if err != nil {
		return err
	}
	i := t.link(LinkSession, session)
	if t.Revision != previous.Revision || i < 0 || t.Links[i].Role != Assigned {
		return ErrConflict
	}
	if latest {
		for _, link := range t.Links[i+1:] {
			if link.Role == Assigned {
				return ErrConflict
			}
		}
	}
	return nil
}

// CheckNewLinks is an early refusal for work that needs a new link. The
// writer checks capacity again inside the transaction.
func (r Row) CheckNewLinks(n int) error {
	if len(r.Links)+n > maxLinks {
		return tooManyLinks()
	}
	return nil
}
