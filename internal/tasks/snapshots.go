package tasks

import (
	"context"
	"sync"
)

// One revision names a committed snapshot of one place. Both the revision
// and the rows are read on the same SQLite connection and transaction. A
// rollback (including one of a transaction owned by another package) never
// publishes a new revision. schema_version also invalidates snapshots after
// a migration or a table replacement.
type version struct{ schema, revision int64 }

func (v view) version() (ver version, err error) {
	err = v.q.QueryRowContext(v.ctx, `SELECT schema_version,coalesce(
		(SELECT max(revision) FROM task_revisions WHERE place=?),0) FROM pragma_schema_version`, v.place).Scan(&ver.schema, &ver.revision)
	return
}

// Bounded independently of the number of registered or former Projects.
// Charge strings, slice capacity and a conservative allowance per row.
// Oversized searches stream from SQLite; no entry holds an unbounded history.
const (
	snapshotBudget = 48 << 20
	snapshotLimit  = 64
)

type snapshotKey struct{ place, part string }
type snapshot struct {
	version
	last  uint64
	size  int
	value any
}
type snapshots struct {
	mu      sync.Mutex
	used    int
	tick    uint64
	entries map[snapshotKey]snapshot
	loading map[snapshotKey]chan struct{}
}

// acquire returns the cached snapshot. If stale, a single reader rebuilds
// it, while readers of other places, parts, or a still-current snapshot
// proceed. Always release a miss, including after cancellation and failure.
func (c *snapshots) acquire(ctx context.Context, key snapshotKey, ver version) (snapshot, func(), error) {
	for {
		c.mu.Lock()
		prev, ok := c.entries[key]
		if ok && prev.version == ver {
			c.tick++
			prev.last = c.tick
			c.entries[key] = prev
			c.mu.Unlock()
			return prev, nil, nil
		}
		if wait := c.loading[key]; wait != nil {
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return snapshot{}, nil, ctx.Err()
			case <-wait:
				continue
			}
		}
		if c.loading == nil {
			c.loading = make(map[snapshotKey]chan struct{})
		}
		wait := make(chan struct{})
		c.loading[key] = wait
		c.mu.Unlock()
		return prev, func() {
			c.mu.Lock()
			delete(c.loading, key)
			close(wait)
			c.mu.Unlock()
		}, nil
	}
}

// changed returns nil when even one revision is missing. In particular an
// older read transaction never uses rows from a newer transaction.
func (v view) changed(from, to version) (map[string]bool, error) {
	if from.schema != to.schema || from.revision >= to.revision || to.revision-from.revision > 64 {
		return nil, nil
	}
	items := map[string]bool{}
	n := from.revision
	err := v.each(func(scan func(...any) error) error {
		var item string
		if err := scan(&item); err != nil {
			return err
		}
		n++
		items[item] = true
		return nil
	}, "SELECT item FROM task_revisions WHERE place=? AND revision>?", v.place, from.revision)
	if err != nil || n != to.revision {
		return nil, err
	}
	return items, nil
}

func (c *snapshots) put(key snapshotKey, ver version, value any, size int) {
	if size > snapshotBudget {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[snapshotKey]snapshot)
	}
	prev := c.entries[key]
	if prev.schema == ver.schema && prev.revision > ver.revision {
		return
	}
	c.used -= prev.size
	delete(c.entries, key)
	for c.used+size > snapshotBudget || len(c.entries) >= snapshotLimit {
		var oldest snapshotKey
		var seen uint64
		for id, e := range c.entries {
			if seen == 0 || e.last < seen {
				oldest, seen = id, e.last
			}
		}
		c.used -= c.entries[oldest].size
		delete(c.entries, oldest)
	}
	c.tick++
	c.entries[key] = snapshot{ver, c.tick, size, value}
	c.used += size
}
