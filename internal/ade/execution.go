package ade

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const executionHistoryLimit = 128
const executionEventLimit = 512

// ExecutionItem is a bounded observation of a native execution or one of its components.
type ExecutionItem struct {
	Message             string `json:"message,omitempty"`
	Part                string `json:"part,omitempty"`
	ID                  string `json:"id"`
	Parent              string `json:"parent,omitempty"`
	Kind                string `json:"kind"`
	Status              string `json:"status"`
	Title               string `json:"title,omitempty"`
	Source              string `json:"source"`
	Observed            int64  `json:"observed"`
	Started             int64  `json:"started,omitempty"`
	Epoch               string `json:"epoch"`
	ChildSession        string `json:"childSession,omitempty"`
	Phase               string `json:"phase,omitempty"`
	PhaseSource         string `json:"phaseSource,omitempty"`
	PhaseObserved       int64  `json:"phaseObserved,omitempty"`
	FirstOutputObserved int64  `json:"firstOutputObserved,omitempty"`
	NativeFirstToken    int64  `json:"nativeFirstToken,omitempty"`
}

type executionEntry struct {
	ExecutionItem
	start, end int64 // V2 durable sequence boundaries for runs, stored as seq+1
}

type executionTracker struct {
	epoch   string
	current string
	serial  uint64
	rows    []executionEntry
	seen    map[string]bool
	recent  []string
}

func (t *executionTracker) items() []ExecutionItem {
	result := make([]ExecutionItem, 0, len(t.rows))
	for _, row := range t.rows {
		result = append(result, row.ExecutionItem)
	}
	slices.SortStableFunc(result, func(a, b ExecutionItem) int {
		return cmp.Compare(b.Observed, a.Observed)
	})
	return result
}

func (t *executionTracker) restore(items []ExecutionItem) {
	for _, item := range items {
		t.put(item)
		if suffix, ok := strings.CutPrefix(item.ID, "run:"+item.Epoch+":"); ok {
			serial, _ := strconv.ParseUint(suffix, 10, 64)
			t.serial = max(t.serial, serial)
		}
	}
}

func executionActive(status string) bool {
	return status == "running" || status == "queued" || status == "retry"
}

func executionTerminal(status string) bool {
	return status == "succeeded" || status == "failed" || status == "interrupted"
}

func (t *executionTracker) advance(epoch string) bool {
	if t.epoch == epoch {
		return false
	}
	t.epoch = epoch
	t.current = ""
	t.seen = nil
	t.recent = nil
	now := time.Now().UnixMilli()
	changed := false
	for i := range t.rows {
		row := &t.rows[i]
		if row.Epoch != epoch && executionActive(row.Status) {
			row.Status, row.Source, row.Observed = "unknown", "provider.epoch", now
			changed = true
		}
	}
	return changed
}

func (t *executionTracker) row(id string) *executionEntry {
	for i := range t.rows {
		if t.rows[i].ID == id {
			return &t.rows[i]
		}
	}
	return nil
}

func (t *executionTracker) put(next ExecutionItem) bool {
	if next.ID == "" || next.Status == "" {
		return false
	}
	if old := t.row(next.ID); old != nil {
		changed := false
		if old.Title == "" && next.Title != "" {
			old.Title = next.Title
			changed = true
		}
		if next.Parent != "" && old.Parent != next.Parent &&
			(old.Parent == "" || old.Kind == "subagent" && strings.HasPrefix(next.Parent, "job:")) {
			old.Parent = next.Parent
			changed = true
		}
		if old.Status == next.Status {
			return changed
		}
		if old.Kind != "subagent" && executionTerminal(old.Status) && !executionTerminal(next.Status) {
			return changed
		}
		// An undated observation is stamped at receipt. A REST replay can be
		// older than that stamp while supplying the first explicit outcome.
		if next.Observed < old.Observed && (old.Kind == "subagent" || executionTerminal(old.Status) || !executionTerminal(next.Status)) &&
			old.Source != "provider.epoch" {
			return changed
		}
		old.Status, old.Source, old.Observed = next.Status, next.Source, next.Observed
		if old.Started == 0 {
			old.Started = next.Started
		}
		return true
	}

	if next.Epoch == "" {
		next.Epoch = t.epoch
	}
	t.rows = append(t.rows, executionEntry{ExecutionItem: next})
	if len(t.rows) <= executionHistoryLimit {
		return true
	}
	evict := -1
	for i, row := range t.rows {
		if row.ID == t.current || (executionActive(row.Status) && evict >= 0 && !executionActive(t.rows[evict].Status)) {
			continue
		}
		if evict < 0 || row.Observed < t.rows[evict].Observed || (!executionActive(row.Status) && executionActive(t.rows[evict].Status)) {
			evict = i
		}
	}
	t.rows = slices.Delete(t.rows, evict, evict+1)
	return evict < len(t.rows)
}

func (t *executionTracker) duplicate(id string) bool {
	if id == "" {
		return false
	}
	if t.seen[id] {
		return true
	}
	if t.seen == nil {
		t.seen = make(map[string]bool, executionEventLimit)
	}
	if len(t.recent) == executionEventLimit {
		delete(t.seen, t.recent[0])
		t.recent = t.recent[1:]
	}
	t.recent = append(t.recent, id)
	t.seen[id] = true
	return false
}

func executionTimestamp(fields ...any) int64 {
	for _, value := range fields {
		switch n := value.(type) {
		case float64:
			if n > 0 {
				return int64(n)
			}
		case int64:
			if n > 0 {
				return n
			}
		}
	}
	return time.Now().UnixMilli()
}

func (t *executionTracker) run(id, status, source string, observed int64) bool {
	if id == "" {
		t.serial++
		id = "run:" + t.epoch + ":" + strconv.FormatUint(t.serial, 10)
	}
	started := int64(0)
	if executionActive(status) && (strings.HasPrefix(source, "sse.") || source == "rest.session.status.v1") {
		started = observed
	}
	return t.put(ExecutionItem{ID: id, Kind: "run", Status: status, Source: source, Observed: observed, Started: started})
}

func (t *executionTracker) activeRun(status, source string, observed int64) bool {
	if current := t.row(t.current); current != nil && executionActive(current.Status) {
		return t.run(current.ID, status, source, observed)
	}
	changed := t.run("", status, source, observed)
	t.current = "run:" + t.epoch + ":" + strconv.FormatUint(t.serial, 10)
	return changed
}

func (t *executionTracker) finishRun(id, status, source string, observed int64) bool {
	changed := t.run(id, status, source, observed)
	if id == "" {
		id = "run:" + t.epoch + ":" + strconv.FormatUint(t.serial, 10)
	}
	// The run ended while these steps were active. Record the absence of a
	// step/tool outcome without assigning the run's result to any component.
	for i := range t.rows {
		row := &t.rows[i]
		parent := t.row(row.Parent)
		if executionActive(row.Status) && row.Observed <= observed && (row.Parent == id || parent != nil && parent.Parent == id) {
			row.Status, row.Source, row.Observed = "unknown", source, observed
			changed = true
		}
	}
	return changed
}

func (t *executionTracker) reconcile(p *Provider, session Session) bool {
	changed := t.advance(p.epoch)
	observed := time.Now().UnixMilli()
	switch session.Status {
	case "busy", "running", "retry":
		status := "running"
		if session.Status == "retry" {
			status = "retry"
		}
		source := p.path("rest.session.status.v1", "rest.session.status")
		return t.activeRun(status, source, observed) || changed
	case "idle":
		if run := t.row(t.current); run != nil && executionActive(run.Status) {
			return t.finishRun(run.ID, "unknown", "rest.session.status", observed) || changed
		}
	}

	return changed
}

func (t *executionTracker) child(id, parent, title, status, source string, observed int64) bool {
	switch status {
	case "busy":
		status = "running"
	case "idle":
		status = "unknown"
	}
	if id == "" {
		return false
	}
	return t.put(ExecutionItem{ID: "subagent:" + id, Parent: parent, Kind: "subagent", Status: status,
		Title: title, Source: source, Observed: observed, ChildSession: id})
}

func (t *executionTracker) reconcileJob(p *Provider, info obj) bool {
	if !p.v2() {
		return false
	}
	return t.apply(p, Session{}, "experimental.job.updated", obj{"info": info}, obj{"source": "rest"})
}

func trackExecutionEvent(typ string, data obj) bool {
	switch typ {
	case "session.status", "session.error", "message.updated", "session.execution.started", "session.execution.succeeded",
		"session.execution.failed", "session.execution.interrupted", "session.execution.snapshot",
		"session.step.started", "session.step.first-token", "session.step.streamed", "session.step.ended", "session.step.failed",
		"session.tool.input.started", "session.tool.called", "session.tool.success", "session.tool.failed",
		"session.reasoning.started", "session.text.started", "experimental.job.updated", "experimental.job.snapshot":
		return true
	case "message.part.updated":
		switch str(object(data["part"])["type"]) {
		case "step-start", "step-finish", "text", "reasoning", "tool":
			return true
		}
	}
	return false
}

func (t *executionTracker) apply(p *Provider, session Session, typ string, data obj, event obj) bool {
	changed := t.advance(p.epoch)
	// Deltas are ephemeral. Record only the first actual nonempty output per step.
	if p.v2() && (typ == "session.text.delta" || typ == "session.reasoning.delta") {
		mid := str(data["assistantMessageID"])
		if mid != "" && str(data["delta"]) != "" && event["source"] != "rest" {
			row := t.row("step:" + mid)
			if row == nil {
				t.put(ExecutionItem{ID: "step:" + mid, Message: mid, Kind: "step", Status: "running", Source: "sse." + typ, Observed: executionTimestamp(event["created"])})
				row = t.row("step:" + mid)
			}
			if row != nil && row.FirstOutputObserved == 0 {
				row.FirstOutputObserved = time.Now().UnixMilli()
				return true
			}
		}
		return changed
	}
	if !trackExecutionEvent(typ, data) {
		return changed
	}
	origin := "sse"
	if event["source"] == "rest" {
		origin = "rest"
	}
	source := origin + "." + typ
	if duplicate := t.duplicate(str(event["id"])); duplicate && (!p.v2() || origin != "rest") {
		return changed
	}
	if !p.v2() {
		return t.applyV1(typ, data, source, executionTimestamp(event["created"]), origin == "rest") || changed
	}
	sequence := int64(0)
	if seq, ok := object(event["durable"])["seq"].(float64); ok && seq >= 0 {
		sequence = int64(seq) + 1
	}
	return t.applyV2(typ, data, source, event, sequence) || changed
}

func (t *executionTracker) applyV1(typ string, data obj, source string, observed int64, rest bool) bool {
	switch typ {
	case "session.status":
		switch str(object(data["status"])["type"]) {
		case "busy":
			return t.activeRun("running", source, observed)
		case "retry":
			return t.activeRun("retry", source, observed)
		case "idle":
			if current := t.row(t.current); current != nil && executionActive(current.Status) {
				return t.finishRun(current.ID, "unknown", source, observed)
			}
		}
	case "session.error":
		if status := v1ExecutionError(object(data["error"])); status != "" {
			return t.finishRun(t.current, status, source, observed)
		}
	case "message.updated":
		info := object(data["info"])
		if info["role"] != "assistant" {
			return false
		}
		status := v1ExecutionError(object(info["error"]))
		if status == "" && info["finish"] == "error" && object(info["error"]) != nil {
			status = "failed"
		}
		if status == "" {
			return false
		}
		if step := t.row("step:" + str(info["id"])); step != nil {
			next := step.ExecutionItem
			next.Status, next.Source, next.Observed = status, source, observed
			changed := t.put(next)
			if step.Parent != "" {
				return t.finishRun(step.Parent, status, source, observed) || changed
			}
			return changed
		}
		if rest {
			if run := t.runAtTime(observed); run != nil {
				return t.finishRun(run.ID, status, source, observed)
			}
		} else {
			return t.finishRun(t.current, status, source, observed)
		}
	case "message.part.updated":
		part := object(data["part"])
		changed := t.v1Part(part, source, observed, rest)
		if !rest {
			switch str(part["type"]) {
			case "text", "reasoning", "tool":
				changed = t.observePhase("step:"+str(part["messageID"]), t.current, str(part["type"]), source, observed) || changed
			case "step-start":
				changed = t.observePhase("step:"+str(part["messageID"]), t.current, "step", source, observed) || changed
			}
		}
		return changed
	}
	return false
}

func v1ExecutionError(err obj) string {
	switch str(err["name"]) {
	case "":
		return ""
	case "MessageAbortedError", "AbortError":
		return "interrupted"
	case "ContextOverflowError":
		// V1 can recover from context overflow by compacting and retrying.
		return ""
	default:
		return "failed"
	}
}

func (t *executionTracker) v1Part(part obj, source string, observed int64, rest bool) bool {
	message := str(part["messageID"])
	partID := str(part["id"])
	if message == "" || partID == "" {
		return false
	}
	parent := ""
	if !rest {
		parent = t.current
	} else if run := t.runAtTime(observed); run != nil {
		parent = run.ID
	}
	switch str(part["type"]) {
	case "step-start":
		return t.put(ExecutionItem{ID: "step:" + message, Parent: parent, Kind: "step", Status: "running",
			Source: source, Observed: observed})
	case "step-finish":
		status := stepOutcome(str(part["reason"]))
		return t.put(ExecutionItem{ID: "step:" + message, Parent: parent, Kind: "step", Status: status,
			Source: source, Observed: observed})
	case "tool":
		state := object(part["state"])
		return t.put(ExecutionItem{ID: "tool:" + partID, Message: message, Part: partID, Parent: "step:" + message, Kind: "tool",
			Status: toolOutcome(str(state["status"])), Title: str(part["tool"]), Source: source, Observed: observed})
	}
	return false
}

func stepOutcome(finish string) string {
	switch finish {
	case "error", "content-filter":
		return "failed"
	case "unknown":
		return "unknown"
	}
	return "succeeded"
}

func toolOutcome(state string) string {
	switch state {
	case "running", "streaming":
		return "running"
	case "pending":
		return "queued"
	case "completed":
		return "succeeded"
	case "error":
		return "failed"
	case "cancelled":
		return "interrupted"
	}
	return ""
}

func (t *executionTracker) v2RunAt(seq int64) *executionEntry {
	var found *executionEntry
	for i := range t.rows {
		row := &t.rows[i]
		if row.Kind != "run" || row.start == 0 || row.start > seq || row.end > 0 && row.end < seq {
			continue
		}
		if found == nil || found.start < row.start {
			found = row
		}
	}
	return found
}

func (t *executionTracker) v2Start(eventID, source string, observed, seq int64) bool {
	if eventID == "" || seq == 0 {
		return t.activeRun("running", source, observed)
	}
	id := "run:" + eventID
	if row := t.row(id); row != nil {
		row.start = seq
		return false
	}
	if row := t.runStartedAt(observed); row != nil {
		row.start = seq
		return false
	}
	if placeholder := t.row(t.current); placeholder != nil && placeholder.start == 0 &&
		placeholder.end == 0 && executionActive(placeholder.Status) && strings.HasPrefix(source, "sse.") {
		oldID := placeholder.ID
		placeholder.ID, placeholder.start, placeholder.Started = id, seq, observed
		t.moveRunLinks(oldID, id)
		return true
	}
	changed := false
	if current := t.row(t.current); current == nil || max(current.start, current.end) < seq {
		if current != nil && executionActive(current.Status) {
			changed = t.finishRun(current.ID, "unknown", source, observed)
		}
		t.current = id
	}
	changed = t.run(id, "running", source, observed) || changed
	if row := t.row(id); row != nil {
		row.start = seq
	}
	return changed
}

func (t *executionTracker) moveRunLinks(oldID, newID string) {
	for i := range t.rows {
		if t.rows[i].Parent == oldID {
			t.rows[i].Parent = newID
		}
	}
	if t.current == oldID {
		t.current = newID
	}
}

func (t *executionTracker) v2Finish(eventID, status, source string, observed, seq int64) bool {
	if seq == 0 {
		return t.finishRun(t.current, status, source, observed)
	}
	id := "run:" + eventID
	changed := false
	if row := t.v2RunAt(seq); row != nil {
		if row.ID != id {
			for i := range t.rows {
				if t.rows[i].ID == id {
					t.moveRunLinks(id, row.ID)
					t.rows = slices.Delete(t.rows, i, i+1)
					changed = true
					break
				}
			}
			id = t.v2RunAt(seq).ID
		}
	} else if current := t.row(t.current); current != nil && current.start == 0 && current.end == 0 &&
		(executionActive(current.Status) || current.Source == "rest.session.outcome") && strings.HasPrefix(source, "sse.") {
		oldID := current.ID
		current.ID = id
		t.moveRunLinks(oldID, id)
	}
	changed = t.finishRun(id, status, source, observed) || changed
	if row := t.row(id); row != nil {
		row.end = seq
	}
	if current := t.row(t.current); current == nil || max(current.start, current.end) <= seq {
		t.current = id
	}
	return changed
}

func (t *executionTracker) applyV2(typ string, data obj, source string, event obj, seq int64) bool {
	observed := executionTimestamp(event["created"])
	switch typ {
	case "session.execution.started":
		return t.v2Start(str(event["id"]), source, observed, seq)
	case "session.execution.succeeded", "session.execution.failed", "session.execution.interrupted":
		return t.v2Finish(str(event["id"]), strings.TrimPrefix(typ, "session.execution."), source, observed, seq)
	case "session.execution.snapshot":
		return t.v2Snapshot(data, source)
	case "experimental.job.snapshot":
		return t.v2JobSnapshot(rows(data["ids"]), source, observed)
	case "experimental.job.updated":
		return t.v2Job(object(data["info"]), source, event["created"])
	}

	message := str(data["assistantMessageID"])
	if message == "" {
		return false
	}
	parent := ""
	if row := t.v2RunAt(seq); row != nil {
		parent = row.ID
	} else if seq == 0 {
		if strings.HasPrefix(source, "rest.") {
			if row := t.runAtTime(observed); row != nil {
				parent = row.ID
			}
		} else {
			parent = t.current
		}
	}
	switch typ {
	case "session.text.started", "session.reasoning.started":
		phase := strings.TrimSuffix(strings.TrimPrefix(typ, "session."), ".started")
		return t.observePhase("step:"+message, parent, phase, source, observed)
	case "session.step.started", "session.step.first-token", "session.step.streamed", "session.step.ended", "session.step.failed":
		status := "running"
		switch typ {
		case "session.step.failed":
			status = "failed"
		case "session.step.ended":
			status = stepOutcome(str(data["finish"]))
		}
		changed := t.put(ExecutionItem{ID: "step:" + message, Parent: parent, Kind: "step", Status: status,
			Source: source, Observed: observed})
		if typ == "session.step.first-token" {
			if step := t.row("step:" + message); step != nil && step.NativeFirstToken == 0 {
				step.NativeFirstToken = observed
				changed = true
			}
		}
		if typ == "session.step.started" {
			changed = t.observePhase("step:"+message, parent, "step", source, observed) || changed
		}
		return changed
	case "session.tool.input.started", "session.tool.called", "session.tool.failed", "session.tool.success":
		id := str(data["id"])
		if id == "" {
			return false
		}
		status := "running"
		switch typ {
		case "session.tool.input.started":
			status = "queued"
		case "session.tool.failed":
			status = "failed"
		case "session.tool.success":
			status = "succeeded"
		}
		changed := t.put(ExecutionItem{ID: "tool:" + message + ":" + id, Message: message, Part: id, Parent: "step:" + message, Kind: "tool",
			Status: status, Title: str(data["name"]), Source: source, Observed: observed})
		if typ == "session.tool.input.started" || typ == "session.tool.called" {
			changed = t.observePhase("step:"+message, parent, "tool", source, observed) || changed
		}
		return changed
	}
	return false
}

// An observed phase has its own provenance. It leaves the item outcome intact.
func (t *executionTracker) observePhase(step, run, phase, source string, observed int64) bool {
	if row := t.row(step); row != nil && row.Parent != "" {
		run = row.Parent
	}
	changed := false
	for _, id := range [2]string{step, run} {
		row := t.row(id)
		if row == nil || row.Phase == phase || observed < row.PhaseObserved ||
			(executionTerminal(row.Status) && observed > row.Observed) {
			continue
		}
		row.Phase, row.PhaseSource, row.PhaseObserved = phase, source, observed
		changed = true
	}
	return changed
}

func (t *executionTracker) runStartedAt(started int64) *executionEntry {
	if started == 0 {
		return nil
	}
	for i := range t.rows {
		row := &t.rows[i]
		if row.Kind == "run" && row.Started == started {
			return row
		}
	}
	return nil
}

func (t *executionTracker) runAtTime(observed int64) *executionEntry {
	var found *executionEntry
	for i := range t.rows {
		row := &t.rows[i]
		if row.Kind != "run" || row.Started == 0 || row.Started > observed ||
			!executionActive(row.Status) && row.Observed < observed {
			continue
		}
		if found == nil || found.Started < row.Started {
			found = row
		}
	}
	return found
}

func (t *executionTracker) v2Snapshot(data obj, source string) bool {
	started, _ := data["started"].(float64)
	ended, _ := data["ended"].(float64)
	status := str(data["status"])
	if started <= 0 || (!executionActive(status) && !executionTerminal(status)) {
		return false
	}
	observed := int64(started)
	if executionTerminal(status) {
		if ended < started {
			return false
		}
		observed = int64(ended)
	}
	row := t.runStartedAt(int64(started))
	current := t.row(t.current)
	if row == nil && current != nil && current.Started == 0 &&
		(executionActive(current.Status) || current.Status == status || executionTerminal(status) &&
			current.Observed <= observed && observed-current.Observed <= 1) {
		row = current
	}
	id := "run:rest:" + strconv.FormatInt(int64(started), 10)
	changed := false
	if row != nil {
		id = row.ID
		if row.Started == 0 {
			row.Started = int64(started)
			changed = true
		}
	}
	if current == nil || current.Started <= int64(started) {
		if current != nil && current.ID != id && executionActive(current.Status) && current.Started > 0 && current.Started < int64(started) {
			changed = t.finishRun(current.ID, "unknown", source, int64(started)) || changed
		}
		t.current = id
	}
	changed = t.put(ExecutionItem{ID: id, Kind: "run", Status: status, Source: source, Observed: observed, Started: int64(started)}) || changed
	for i := range t.rows {
		item := &t.rows[i]
		if item.Kind == "step" && item.Parent == "" && item.Observed >= int64(started) && (!executionTerminal(status) || item.Observed <= observed) {
			item.Parent = id
			changed = true
		}
	}
	return changed
}

func (t *executionTracker) v2Job(info obj, source string, created any) bool {
	id := str(info["id"])
	if id == "" {
		return false
	}
	status := toolOutcome(str(info["status"]))
	nativeTime := object(info["time"])
	observed := executionTimestamp(nativeTime["completed"], created, nativeTime["started"])
	jobID := "job:" + id
	changed := t.put(ExecutionItem{ID: jobID, Kind: "job", Status: status, Title: str(info["title"]),
		Source: source, Observed: observed})
	if info["kind"] == "subagent" {
		changed = t.child(str(info["childSessionID"]), jobID, str(info["agent"]), status, source, observed) || changed
	}
	return changed
}

func (t *executionTracker) v2JobSnapshot(ids []any, source string, observed int64) bool {
	present := make(map[string]bool, len(ids))
	for _, raw := range ids {
		present["job:"+str(raw)] = true
	}
	changed := false
	for i := range t.rows {
		row := &t.rows[i]
		job := row.ID
		if row.Kind == "subagent" {
			job = row.Parent
		}
		if strings.HasPrefix(job, "job:") && !present[job] && executionActive(row.Status) && row.Observed <= observed {
			row.Status, row.Source, row.Observed = "unknown", source, observed
			changed = true
		}
	}
	return changed
}
