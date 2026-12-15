package ade

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The app's status surface says what waits for the user in every Project:
// permission requests, questions, generated forms, and sessions whose
// requests could not be confirmed. The Daemon builds it on each read from one
// snapshot of what it holds in memory, without asking a Provider; it is never
// stored. It is a panel like an agent's, so the browser and an A2UI client
// read it the same way, and its only actions are the sessions its rows point
// to (targets: component ID -> session key), which the browser opens.

// statusSurfaceRows bounds the session rows; with the four counts the panel
// stays within an agent panel's 16 blocks.
const statusSurfaceRows = 12

type statusRow struct {
	key, title, project           string
	permissions, questions, forms int
	unknown                       bool
	updated                       int64
}

func (r statusRow) waiting() int { return r.permissions + r.questions + r.forms }

// statusLabel makes a title a block may show: one line of valid UTF-8 within
// limit bytes, never empty.
func statusLabel(value, empty string, limit int) string {
	value = strings.ToValidUTF8(value, "\uFFFD")
	value = strings.Join(strings.FieldsFunc(value, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
	if len(value) > limit {
		cut := limit - len("…")
		for cut > 0 && !utf8.RuneStart(value[cut]) {
			cut--
		}
		value = value[:cut] + "…"
	}
	if value == "" {
		return empty
	}
	return value
}

func (r statusRow) text() string {
	parts := []string{statusLabel(r.project, "Project 없음", 240)}
	for _, count := range []struct {
		label string
		n     int
	}{{"권한", r.permissions}, {"질문", r.questions}, {"입력 대기", r.forms}} {
		if count.n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", count.label, count.n))
		}
	}
	if r.waiting() == 0 && r.unknown {
		parts = append(parts, "요청 확인 중")
	}
	return strings.Join(parts, " · ")
}

// statusSurface builds the status surface. slots counts each Project's
// panel slots (read from the store by the caller, before this snapshot).
func (b *surfaceBroker) statusSurface(slots map[string]int) obj {
	s := b.state
	s.mu.Lock()
	defer s.mu.Unlock()
	forms, projectForms := map[string]int{}, map[string]int{}
	b.mu.Lock()
	for _, pending := range b.pending {
		if !b.currentProvider(pending.issuer) || pending.epoch != pending.issuer.epoch || pending.ctx.Err() != nil {
			continue
		}
		forms[pending.owner.Session]++
		projectForms[pending.owner.Project]++
	}
	b.mu.Unlock()
	var rows []statusRow
	var permissions, questions, waiting, unknown int
	for key, session := range s.sessions {
		row := statusRow{key: key, title: session.Title, project: s.projects[session.Project].Name,
			permissions: session.Attention.Permissions, questions: session.Attention.Questions, forms: forms[key],
			unknown: !session.Attention.Known, updated: session.Updated}
		permissions, questions, waiting = permissions+row.permissions, questions+row.questions, waiting+row.forms
		if row.unknown {
			unknown++
		}
		if row.waiting() > 0 || row.unknown {
			rows = append(rows, row)
		}
	}
	// What waits for an answer first, the most first; then the sessions
	// whose requests could not be confirmed. The latest first within each.
	slices.SortFunc(rows, func(a, b statusRow) int {
		if n := cmp.Compare(b.waiting(), a.waiting()); n != 0 {
			return n
		}
		if n := cmp.Compare(b.updated, a.updated); n != 0 {
			return n
		}
		return strings.Compare(a.key, b.key)
	})
	count := func(label string, n int) surfaceBlock {
		return surfaceBlock{Kind: "metric", Label: label, Text: strconv.Itoa(n)}
	}
	blocks := []surfaceBlock{count("권한 요청", permissions), count("질문", questions), count("입력 대기", waiting), count("요청 확인 중", unknown)}
	shown := rows
	if len(rows) > statusSurfaceRows {
		shown = rows[:statusSurfaceRows-1]
	}
	targets := map[string]string{}
	for _, row := range shown {
		targets["block_"+strconv.Itoa(len(blocks))] = row.key
		blocks = append(blocks, surfaceBlock{Kind: "status", Label: statusLabel(row.title, "제목 없는 세션", 240), Text: row.text()})
	}
	if rest := len(rows) - len(shown); rest > 0 {
		blocks = append(blocks, surfaceBlock{Kind: "text", Label: fmt.Sprintf("그 밖의 세션 %d개", rest), Text: "응답 필요 목록에서 모두 볼 수 있습니다."})
	}
	doc := surfaceDocument{Kind: "panel", Layout: "column", Title: "전체 상태", Blocks: blocks,
		Fallback: fmt.Sprintf("권한 요청 %d, 질문 %d, 입력 대기 %d, 요청 확인 중 %d", permissions, questions, waiting, unknown)}
	projects := map[string]obj{}
	for id := range s.projects {
		projects[id] = obj{"surfaces": slots[id], "pending": projectForms[id]}
	}
	return obj{"document": doc, "messages": generatedSurfaceMessages("status", doc, false), "targets": targets,
		"revision": s.revision, "projects": projects}
}

// scopedSlotCounts counts the panel slots of each Project, its Workspaces'
// included.
func (b *surfaceBroker) scopedSlotCounts(ctx context.Context) (map[string]int, error) {
	rows, err := b.state.registry.db.QueryContext(ctx, "SELECT project,count(*) FROM scoped_surfaces WHERE updated>=? GROUP BY project",
		time.Now().Add(-surfaceLifetime).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var project string
		var n int
		if err := rows.Scan(&project, &n); err != nil {
			return nil, err
		}
		counts[project] = n
	}
	return counts, rows.Err()
}

func (b *surfaceBroker) statusRoute(w http.ResponseWriter, r *http.Request) {
	slots, err := b.scopedSlotCounts(r.Context())
	if err != nil {
		http.Error(w, "상태를 확인할 수 없습니다.", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, b.statusSurface(slots))
}
