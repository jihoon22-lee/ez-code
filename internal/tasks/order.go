package tasks

import (
	"database/sql"
	"errors"
	"math"
)

// A task's position orders it among those with its status, where no two have
// the same. A new one leaves this much room, so that others can be put between
// without touching the rest.
const gap = 1 << 32

// placeOf is the position of t in a status: in front of the task before, or
// behind all others when before is "". moved is false when t stands there now.
func (w *txn) placeOf(t stored, status, before string) (position int64, moved bool, err error) {
	var own any // position of t in the status, nil when it is in another
	if t.Status == status {
		own = t.position
	}
	if before == "" {
		last, err := w.number("SELECT coalesce(max(position),?) FROM tasks WHERE place=? AND status=? AND position IS NOT ?",
			math.MinInt64, w.place, status, own)
		if err != nil || own != nil && last < t.position {
			return t.position, false, err
		}
		return max(last, 0) + gap, true, nil
	}
	previous, next, err := w.room(status, before, own)
	if err != nil || next == own || own != nil && previous < t.position && t.position < next {
		return t.position, false, err
	}
	if next-previous < 2 {
		if err := w.exec(`UPDATE tasks SET position=o.n*?1 FROM (SELECT id, row_number() OVER (ORDER BY position) AS n
			FROM tasks WHERE place=?2 AND status=?3) AS o WHERE tasks.place=?2 AND tasks.id=o.id`, int64(gap), w.place, status); err != nil {
			return 0, false, err
		}
		// This gave t a new position too, but t does not stand in front of
		// before and is not in the way.
		if previous, next, err = w.room(status, before, nil); err != nil {
			return 0, false, err
		}
	}
	return previous + (next-previous)/2, true, nil
}

// room is what lies between the task before and the one in front of it, not
// counting the one whose position is own.
func (w *txn) room(status, before string, own any) (previous, next int64, err error) {
	column, key := taskKey(before)
	err = w.q.QueryRowContext(w.ctx, "SELECT position FROM tasks WHERE place=? AND status=? AND "+column+"=?", w.place, status, key).Scan(&next)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, refuse(Invalid, "그 자리에 있던 작업이 없어졌거나 다른 상태로 바뀌었습니다.",
			"Read the tasks again: the one to put this in front of is not there any more.")
	}
	if err != nil {
		return 0, 0, err
	}
	previous, err = w.number("SELECT coalesce(max(position),?) FROM tasks WHERE place=? AND status=? AND position<? AND position IS NOT ?",
		next-2*gap, w.place, status, next, own)
	return previous, next, err
}
