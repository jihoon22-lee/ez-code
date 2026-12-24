package ade

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"strings"
	"time"
)

// A Pi/OMP JSONL entry ID is assigned after dispatch. The receipt and the
// stream need IDs earlier. Keep those public IDs stable without changing a
// Native file. For a user entry, match the first new user message after the
// recorded Native anchor and verify its text. A step belongs only to the
// assistant messages following that user and before the next user.
type agentMessageLink struct {
	public, native string
	turn           string // a step's user message ID, empty on the user message
	after, digest  string
	sent           int64
	attachments    string
}

// recordLink keeps the first record of a public ID. A Native ID given here is
// what the adapter read, so it replaces one that was matched by order.
func (a *agentSessions) recordLink(ctx context.Context, sid string, link agentMessageLink) error {
	if link.public == "" {
		return nil
	}
	if !historyMessageID(link.public) {
		return errors.New("invalid message ID")
	}
	a.linksMu.Lock()
	defer a.linksMu.Unlock()
	if a.db == nil {
		// Standalone adapters have no Daemon registry.
		if a.links == nil {
			a.links = map[string][]agentMessageLink{}
		}
		known := false
		for i := range a.links[sid] {
			switch old := &a.links[sid][i]; {
			case old.public == link.public:
				known = true
				if link.native != "" {
					old.native = link.native
				}
			case link.native != "" && old.native == link.native:
				old.native = ""
			}
		}
		if !known {
			a.links[sid] = append(a.links[sid], link)
		}
		return nil
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	key := a.cfg.storedKey(a.cfg.ID + "~" + sid)
	if link.native != "" {
		// Matching by order may have given the entry to another message.
		if _, err := tx.ExecContext(ctx, "UPDATE agent_message_links SET native_id=NULL WHERE session=? AND native_id=? AND public_id<>?", key, link.native, link.public); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO agent_message_links(session,public_id,native_id,turn,after_id,digest,sent,attachments)
        VALUES(?,?,nullif(?,''),?,?,?,?,?) ON CONFLICT(session,public_id) DO UPDATE SET native_id=excluded.native_id
        WHERE excluded.native_id IS NOT NULL`, key, link.public, link.native, link.turn, link.after, link.digest, link.sent, link.attachments); err != nil {
		return err
	}
	return tx.Commit()
}

// Record before writing to the subprocess. This lets the first read after
// a Daemon restart resolve a turn even if no browser watched the write.
func (a *agentSessions) beginTurn(ctx context.Context, sid, native, dir, file, id, text string, input obj) error {
	if id == "" {
		return nil
	}
	history, err := a.readHistory(native, dir, file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	link := promptLink(id, text, input)
	if n := len(history); n > 0 {
		link.after = str(history[n-1]["id"])
	}
	return a.recordLink(ctx, sid, link)
}

func promptLink(id, text string, input obj) agentMessageLink {
	return agentMessageLink{public: id, attachments: attachmentSummary(input), digest: handoffDigest(strings.TrimSpace(text)), sent: time.Now().UnixMilli()}
}

// step records a message of the running turn. Its Native ID is empty until
// the adapter knows it; the history read then matches the message by order.
func (a *agentSessions) step(sid, turn, id, native string) {
	if turn == "" || id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := a.recordLink(ctx, sid, agentMessageLink{public: id, native: native, turn: turn, sent: time.Now().UnixMilli()}); err != nil {
		if a.state != nil {
			a.state.note("warn", "history.stream-id", diagEvent{Provider: a.cfg.ID, Session: a.cfg.ID + "~" + sid, Message: "응답 ID를 저장하지 못했습니다. 원본 이력은 유지됩니다."})
		}
	}
}

func (a *agentSessions) messageLinks(ctx context.Context, sid string) ([]agentMessageLink, error) {
	if a.db == nil {
		return a.links[sid], nil
	}
	rows, err := a.db.QueryContext(ctx, `SELECT public_id,coalesce(native_id,''),turn,after_id,digest,sent,attachments
        FROM agent_message_links WHERE session=? ORDER BY rowid`, a.cfg.storedKey(a.cfg.ID+"~"+sid))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agentMessageLink
	for rows.Next() {
		var row agentMessageLink
		if err := rows.Scan(&row.public, &row.native, &row.turn, &row.after, &row.digest, &row.sent, &row.attachments); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func linkAgentMessages(items []obj, links []agentMessageLink) []agentMessageLink {
	if len(items) == 0 || len(links) == 0 {
		return nil
	}
	positions := make(map[string]int, len(items))
	for i, item := range items {
		positions[str(item["id"])] = i
	}
	// Never let an old, rejected send take an already-bound Native entry.
	// Before the first read, two attempts at the same anchor can also have
	// identical text. A later retry sent before the first matching entry
	// supersedes the earlier intent.
	reserved := map[string]bool{}
	type intent struct{ after, digest string }
	next := map[int]int64{}
	later := map[intent]int64{}
	for i := len(links) - 1; i >= 0; i-- {
		link := links[i]
		if link.native != "" {
			reserved[link.native] = true
		} else if link.turn == "" {
			key := intent{link.after, link.digest}
			next[i], later[key] = later[key], link.sent
		}
	}
	taken := map[int]string{}
	last := map[string]int{}
	var added []agentMessageLink
	for i := range links {
		link := &links[i]
		role := "user"
		if link.turn != "" {
			role = "assistant"
			if _, ok := last[link.turn]; !ok {
				continue
			}
		}
		at, found := positions[link.native]
		if link.native == "" {
			at = 0
			if link.turn != "" {
				at = last[link.turn] + 1
			} else if link.after != "" {
				anchor, ok := positions[link.after]
				if !ok {
					continue
				}
				at = anchor + 1
			}
			for at < len(items) {
				typ := str(items[at]["type"])
				if typ == role && taken[at] == "" {
					break
				}
				if role == "assistant" && typ == "user" {
					break
				}
				at++
			}
			found = at < len(items)
		}
		if !found || taken[at] != "" || items[at]["type"] != role {
			continue
		}
		if link.native == "" && reserved[str(items[at]["id"])] {
			continue
		}
		if role == "user" {
			if handoffDigest(strings.TrimSpace(projectMessageText(items[at]))) != link.digest {
				continue
			}
			if link.native == "" {
				created, _ := object(items[at]["time"])["created"].(float64)
				if created > 0 && (int64(created) < link.sent-1000 || next[i] > link.sent && int64(created) >= next[i]) {
					continue
				}
			}
			if link.attachments != "" {
				items[at] = projectAgentAttachments(items[at], link.attachments)
			}
			last[link.public] = at
		} else {
			last[link.turn] = at
		}
		if link.native == "" {
			link.native = str(items[at]["id"])
			added = append(added, *link)
		}
		taken[at] = link.public
	}
	for i, id := range taken {
		items[i] = maps.Clone(items[i])
		items[i]["nativeID"] = items[i]["id"]
		items[i]["id"] = id
	}
	return added
}

func (a *agentSessions) resolveLinks(ctx context.Context, sid string, items []obj) error {
	if len(items) == 0 {
		return nil
	}
	a.linksMu.Lock()
	defer a.linksMu.Unlock()
	links, err := a.messageLinks(ctx, sid)
	if err != nil {
		return err
	}
	added := linkAgentMessages(items, links)
	if len(added) == 0 || a.db == nil {
		return nil
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, link := range added {
		if _, err := tx.ExecContext(ctx, "UPDATE agent_message_links SET native_id=? WHERE session=? AND public_id=? AND native_id IS NULL",
			link.native, a.cfg.storedKey(a.cfg.ID+"~"+sid), link.public); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func writeAgentAccepted(w http.ResponseWriter, sid string, body obj) {
	answer := obj{"status": "accepted"}
	if id := str(body["id"]); id != "" {
		answer["id"], answer["sessionID"], answer["type"] = id, sid, "user"
		answer["payload"] = obj{"text": str(body["text"])}
	}
	writeWrappedJSON(w, answer)
}
