package ade

import (
	"cmp"
	"context"
	"math"
	"slices"
	"sync"
)

const (
	// minPerformanceDurationMs guards tok/s against sub-50 ms clock rounding
	// spikes (for example a 1 ms step reporting 20,000 tok/s).
	minPerformanceDurationMs = 50
	// timingClockJitterMs tolerates tiny clock/ordering differences between
	// live stream arrival and Native's persisted message timestamps.
	timingClockJitterMs = 1000
	// maxLiveStepTimings bounds in-memory per-message live stream timings.
	maxLiveStepTimings = 2048
)

const (
	timingSourceLive      = semconvEzCodePerformanceTimingSourceLive
	timingSourceEstimated = semconvEzCodePerformanceTimingSourceEstimated
)

type timeInterval struct {
	Start int64
	End   int64
}

// mergedIntervalMs returns the total wall-clock milliseconds covered by the
// union of intervals (so parallel tool calls are not double-counted). When
// clampStart > 0 and clampEnd > clampStart, intervals are clipped to
// [clampStart, clampEnd].
func mergedIntervalMs(intervals []timeInterval, clampStart, clampEnd int64) int64 {
	if len(intervals) == 0 {
		return 0
	}
	clipped := make([]timeInterval, 0, len(intervals))
	for _, iv := range intervals {
		s, e := iv.Start, iv.End
		if s <= 0 || e <= s {
			continue
		}
		if clampStart > 0 && clampEnd > clampStart {
			if e <= clampStart || s >= clampEnd {
				continue
			}
			if s < clampStart {
				s = clampStart
			}
			if e > clampEnd {
				e = clampEnd
			}
		}
		if e > s {
			clipped = append(clipped, timeInterval{Start: s, End: e})
		}
	}
	if len(clipped) == 0 {
		return 0
	}
	slices.SortFunc(clipped, func(a, b timeInterval) int {
		if n := cmp.Compare(a.Start, b.Start); n != 0 {
			return n
		}
		return cmp.Compare(a.End, b.End)
	})
	var total int64
	cur := clipped[0]
	for _, next := range clipped[1:] {
		if next.Start <= cur.End {
			if next.End > cur.End {
				cur.End = next.End
			}
			continue
		}
		total += cur.End - cur.Start
		cur = next
	}
	total += cur.End - cur.Start
	return total
}

// extractNativeToolMs reads tool execution intervals from a Native assistant
// message's content parts and returns their non-overlapping duration in ms.
// Supports both OpenCode V2 (part.time.{created, ran, completed}) and V1/Pi/OMP
// (part.state.time.{start, end}) schemas.
func extractNativeToolMs(item obj, created, completed int64) int64 {
	parts := rows(item["content"])
	if len(parts) == 0 {
		return 0
	}
	var intervals []timeInterval
	for _, raw := range parts {
		part := object(raw)
		if str(part["type"]) != "tool" {
			continue
		}
		var s0, s1 float64
		var ok1, ok2 bool
		if timing := object(part["time"]); timing != nil {
			if ran, ok := timing["ran"].(float64); ok && ran > 0 {
				s0, ok1 = ran, true
			} else if cr, ok := timing["created"].(float64); ok && cr > 0 {
				s0, ok1 = cr, true
			}
			s1, ok2 = timing["completed"].(float64)
		}
		if !ok1 || !ok2 || s1 <= s0 {
			state := object(part["state"])
			if timing := object(state["time"]); timing != nil {
				s0, ok1 = timing["start"].(float64)
				s1, ok2 = timing["end"].(float64)
			}
		}
		if ok1 && ok2 && s1 > s0 && s0 > 0 {
			intervals = append(intervals, timeInterval{Start: int64(s0), End: int64(s1)})
		}
	}
	return mergedIntervalMs(intervals, created, completed)
}

type liveTimingKey struct {
	Session string
	Message string
}

type liveStepTiming struct {
	StartedAt    int64
	FirstTokenAt int64
	FirstTextAt  int64
	LastTokenAt  int64
	Unverified   bool
	Tools        map[string]timeInterval
	TouchedAt    int64
}

type liveTimingSnapshot struct {
	StartedAt    int64
	FirstTokenAt int64
	FirstTextAt  int64
	ToolMs       int64
	Unverified   bool
}

// liveTimingTracker keeps per-message streaming timestamps observed on the
// live Native event stream until they are persisted into usage_ledger.
// Its lock is a leaf lock (never takes State.mu or SQLite locks).
type liveTimingTracker struct {
	mu       sync.Mutex
	steps    map[liveTimingKey]*liveStepTiming
	runStart map[string]int64
}

func (t *liveTimingTracker) ensureLocked() {
	if t.steps == nil {
		t.steps = map[liveTimingKey]*liveStepTiming{}
	}
	if t.runStart == nil {
		t.runStart = map[string]int64{}
	}
}

func (t *liveTimingTracker) entryLocked(session, message string, at int64) *liveStepTiming {
	t.ensureLocked()
	key := liveTimingKey{Session: session, Message: message}
	entry := t.steps[key]
	if entry != nil {
		entry.TouchedAt = at
		return entry
	}
	if len(t.steps) >= maxLiveStepTimings {
		t.evictOldestLocked()
	}
	started := t.runStart[session]
	if started <= 0 || started > at {
		started = at
	}
	entry = &liveStepTiming{StartedAt: started, TouchedAt: at}
	t.steps[key] = entry
	return entry
}

func (t *liveTimingTracker) evictOldestLocked() {
	var oldestKey liveTimingKey
	var oldestAt int64
	first := true
	for k, v := range t.steps {
		if first || v.TouchedAt < oldestAt {
			oldestKey, oldestAt, first = k, v.TouchedAt, false
		}
	}
	if !first {
		delete(t.steps, oldestKey)
	}
}

func (t *liveTimingTracker) noteRunStarted(session string, at int64) {
	if session == "" || at <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ensureLocked()
	t.runStart[session] = at
	if len(t.runStart) > maxLiveStepTimings {
		var oldestKey string
		var oldestAt int64
		first := true
		for k, v := range t.runStart {
			if first || v < oldestAt {
				oldestKey, oldestAt, first = k, v, false
			}
		}
		if !first {
			delete(t.runStart, oldestKey)
		}
	}
}

func (t *liveTimingTracker) noteStepStarted(session, message string, at int64) {
	if session == "" || message == "" || at <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ensureLocked()
	key := liveTimingKey{Session: session, Message: message}
	entry := t.steps[key]
	if entry == nil {
		if len(t.steps) >= maxLiveStepTimings {
			t.evictOldestLocked()
		}
		t.steps[key] = &liveStepTiming{StartedAt: at, TouchedAt: at}
		return
	}
	entry.TouchedAt = at
	if entry.StartedAt == 0 || at < entry.StartedAt {
		entry.StartedAt = at
	}
}

func (t *liveTimingTracker) noteDelta(session, message string, at int64, isText, unverified bool) (startedAt, firstTokenAt, firstTextAt int64) {
	if session == "" || message == "" || at <= 0 {
		return 0, 0, 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	entry := t.entryLocked(session, message, at)
	if unverified {
		entry.Unverified = true
	}
	if !entry.Unverified {
		if entry.FirstTokenAt == 0 || at < entry.FirstTokenAt {
			entry.FirstTokenAt = at
		}
		if isText && (entry.FirstTextAt == 0 || at < entry.FirstTextAt) {
			entry.FirstTextAt = at
		}
	}
	if at > entry.LastTokenAt {
		entry.LastTokenAt = at
	}
	if entry.Unverified {
		return entry.StartedAt, 0, 0
	}
	return entry.StartedAt, entry.FirstTokenAt, entry.FirstTextAt
}

func (t *liveTimingTracker) noteToolStart(session, message, callID string, at int64) {
	if session == "" || message == "" || callID == "" || at <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	entry := t.entryLocked(session, message, at)
	if entry.Tools == nil {
		entry.Tools = map[string]timeInterval{}
	}
	iv := entry.Tools[callID]
	if iv.Start == 0 || at < iv.Start {
		iv.Start = at
	}
	entry.Tools[callID] = iv
}

func (t *liveTimingTracker) noteToolEnd(session, message, callID string, at int64) {
	if session == "" || message == "" || callID == "" || at <= 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	entry := t.entryLocked(session, message, at)
	if entry.Tools == nil {
		return
	}
	iv, ok := entry.Tools[callID]
	if !ok {
		return
	}
	if at > iv.End {
		iv.End = at
	}
	entry.Tools[callID] = iv
}

func (t *liveTimingTracker) snapshot(session, message string, created, completed int64) (liveTimingSnapshot, bool) {
	if session == "" || message == "" {
		return liveTimingSnapshot{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	entry := t.steps[liveTimingKey{Session: session, Message: message}]
	if entry == nil {
		return liveTimingSnapshot{}, false
	}
	var intervals []timeInterval
	for _, iv := range entry.Tools {
		if iv.Start > 0 && iv.End > iv.Start {
			intervals = append(intervals, iv)
		}
	}
	return liveTimingSnapshot{
		StartedAt:    entry.StartedAt,
		FirstTokenAt: entry.FirstTokenAt,
		FirstTextAt:  entry.FirstTextAt,
		ToolMs:       mergedIntervalMs(intervals, created, completed),
		Unverified:   entry.Unverified,
	}, true
}

func (t *liveTimingTracker) forgetSession(session string) {
	if session == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.runStart, session)
	for k := range t.steps {
		if k.Session == session {
			delete(t.steps, k)
		}
	}
}

// eventTimestampMs reads an epoch-ms timestamp from a Native event, falling
// back to fallback when absent or not a realistic Unix millisecond value.
func eventTimestampMs(e obj, fallback int64) int64 {
	if ts, ok := e["created"].(float64); ok && ts >= 1_000_000_000_000 {
		return int64(ts)
	}
	if ts, ok := e["timestamp"].(float64); ok && ts >= 1_000_000_000_000 {
		return int64(ts)
	}
	return fallback
}

// normalizeStepTimestamps reconciles observed live timestamps with Native's
// persisted created/completed timestamps, tolerating minor clock jitter and
// rejecting out-of-range measurements.
func normalizeStepTimestamps(created, completed, firstTokenAt, firstTextAt int64, source string) (int64, int64, string) {
	if source != timingSourceLive || firstTokenAt <= 0 || created <= 0 {
		return 0, 0, ""
	}
	ft := firstTokenAt
	if ft < created {
		if created-ft <= timingClockJitterMs {
			ft = created
		} else {
			return 0, 0, ""
		}
	}
	if completed > 0 && ft > completed {
		if ft-completed <= timingClockJitterMs {
			ft = completed
		} else {
			return 0, 0, ""
		}
	}
	ftx := firstTextAt
	if ftx > 0 {
		if ftx < ft {
			if ft-ftx <= timingClockJitterMs {
				ftx = ft
			} else {
				ftx = 0
			}
		}
		if ftx > 0 && completed > 0 && ftx > completed {
			if ftx-completed <= timingClockJitterMs {
				ftx = completed
			} else {
				ftx = 0
			}
		}
	}
	return ft, ftx, timingSourceLive
}

// messageTiming carries per-assistant-message latency and throughput metrics
// returned on GET /api/sessions/{key}/messages.
type messageTiming struct {
	Completed    int64    `json:"completed,omitempty"`
	FirstTokenAt int64    `json:"firstTokenAt,omitempty"`
	FirstTextAt  int64    `json:"firstTextAt,omitempty"`
	DurationMs   int64    `json:"durationMs,omitempty"`
	TtftMs       *int64   `json:"ttftMs,omitempty"`
	TtfaMs       *int64   `json:"ttfaMs,omitempty"`
	ToolMs       int64    `json:"toolMs,omitempty"`
	ModelMs      int64    `json:"modelMs,omitempty"`
	GenMs        int64    `json:"genMs,omitempty"`
	TokPerSec    *float64 `json:"tokPerSec,omitempty"`
	Source       string   `json:"source,omitempty" ts:"'live' | 'estimated'"`
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

// stepTimingValue is the stack-allocated equivalent of messageTiming so
// performanceAggregate.addRow processes thousands of ledger rows with zero
// heap allocations per row.
type stepTimingValue struct {
	durationMs int64
	toolMs     int64
	modelMs    int64
	genMs      int64
	ttftMs     int64
	ttfaMs     int64
	hasTtft    bool
	hasTtfa    bool
	firstToken int64
	firstText  int64
	source     string
	tokPerSec  float64
	hasTps     bool
}

func computeStepTimingValue(created, completed, firstTokenAt, firstTextAt, toolMs int64, source string, output, reasoning int64) (stepTimingValue, bool) {
	ft, ftx, normSource := normalizeStepTimestamps(created, completed, firstTokenAt, firstTextAt, source)
	hasSpan := created > 0 && completed > created
	if !hasSpan && normSource != timingSourceLive {
		return stepTimingValue{}, false
	}
	var v stepTimingValue
	if hasSpan {
		v.durationMs = completed - created
		if toolMs < 0 {
			toolMs = 0
		}
		if toolMs > v.durationMs {
			toolMs = v.durationMs
		}
		v.toolMs = toolMs
		v.modelMs = v.durationMs - toolMs
	} else if toolMs > 0 {
		v.toolMs = toolMs
	}
	genTokens := output + reasoning
	if normSource == timingSourceLive {
		v.source = timingSourceLive
		v.firstToken = ft
		v.ttftMs = ft - created
		v.hasTtft = true
		if ftx > 0 {
			v.firstText = ftx
			v.ttfaMs = ftx - created
			v.hasTtfa = true
		}
		if hasSpan {
			genSpan := completed - ft
			if genSpan < 0 {
				genSpan = 0
			}
			pureGen := genSpan - v.toolMs
			if pureGen < 0 {
				pureGen = 0
			}
			v.genMs = pureGen
			if genTokens > 0 && pureGen >= minPerformanceDurationMs {
				v.tokPerSec = round1(float64(genTokens) / (float64(pureGen) / 1000.0))
				v.hasTps = true
			}
		}
		return v, true
	}
	if hasSpan {
		v.source = timingSourceEstimated
		v.genMs = v.modelMs
		if genTokens > 0 && v.modelMs >= minPerformanceDurationMs {
			v.tokPerSec = round1(float64(genTokens) / (float64(v.modelMs) / 1000.0))
			v.hasTps = true
		}
	}
	return v, true
}

// computeStepTiming derives latency and tok/s metrics for a single assistant
// message. Live rows exclude TTFT and tool execution from generation tok/s;
// historical rows without live TTFT fall back to estimated tok/s over model
// time (completed - created - toolMs) and leave TTFT nil.
func computeStepTiming(created, completed, firstTokenAt, firstTextAt, toolMs int64, source string, output, reasoning int64) *messageTiming {
	v, ok := computeStepTimingValue(created, completed, firstTokenAt, firstTextAt, toolMs, source, output, reasoning)
	if !ok {
		return nil
	}
	t := &messageTiming{
		Completed:    completed,
		FirstTokenAt: v.firstToken,
		FirstTextAt:  v.firstText,
		DurationMs:   v.durationMs,
		ToolMs:       v.toolMs,
		ModelMs:      v.modelMs,
		GenMs:        v.genMs,
		Source:       v.source,
	}
	if v.hasTtft {
		ttft := v.ttftMs
		t.TtftMs = &ttft
	}
	if v.hasTtfa {
		ttfa := v.ttfaMs
		t.TtfaMs = &ttfa
	}
	if v.hasTps {
		tps := v.tokPerSec
		t.TokPerSec = &tps
	}
	return t
}

// performanceMetrics summarizes speed and latency across a set of ledger rows
// (totals, period buckets, model/provider breakdowns, or sessions).
type performanceMetrics struct {
	LiveTurns       int      `json:"liveTurns,omitempty"`
	TimedTurns      int      `json:"timedTurns,omitempty"`
	AvgTtftMs       *float64 `json:"avgTtftMs,omitempty"`
	P50TtftMs       *float64 `json:"p50TtftMs,omitempty"`
	AvgTtfaMs       *float64 `json:"avgTtfaMs,omitempty"`
	GenTokPerSec    *float64 `json:"genTokPerSec,omitempty"`
	EstTokPerSec    *float64 `json:"estTokPerSec,omitempty"`
	TotalDurationMs int64    `json:"totalDurationMs,omitempty"`
	ToolDurationMs  int64    `json:"toolDurationMs,omitempty"`
	ModelDurationMs int64    `json:"modelDurationMs,omitempty"`
}

type performanceAggregate struct {
	liveTurns       int
	timedTurns      int
	ttftSamples     []int64
	ttftSum         int64
	ttfaSum         int64
	ttfaCount       int
	liveGenTokens   int64
	liveGenMs       int64
	estGenTokens    int64
	estModelMs      int64
	totalDurationMs int64
	toolDurationMs  int64
	modelDurationMs int64
}

func (a *performanceAggregate) addRow(r ledgerRow) {
	step, ok := computeStepTimingValue(r.Created, r.Completed, r.FirstTokenAt, r.FirstTextAt, r.ToolMs, r.TimingSource, r.Output, r.Reasoning)
	if !ok {
		return
	}
	genTokens := r.Output + r.Reasoning
	if step.durationMs > 0 {
		a.timedTurns++
		a.totalDurationMs += step.durationMs
		a.toolDurationMs += step.toolMs
		a.modelDurationMs += step.modelMs
		if genTokens > 0 && step.modelMs >= minPerformanceDurationMs {
			a.estGenTokens += genTokens
			a.estModelMs += step.modelMs
		}
	}
	if step.source == timingSourceLive && step.hasTtft {
		a.liveTurns++
		a.ttftSamples = append(a.ttftSamples, step.ttftMs)
		a.ttftSum += step.ttftMs
		if step.hasTtfa {
			a.ttfaSum += step.ttfaMs
			a.ttfaCount++
		}
		if genTokens > 0 && step.genMs >= minPerformanceDurationMs {
			a.liveGenTokens += genTokens
			a.liveGenMs += step.genMs
		}
	}
}

func (a *performanceAggregate) merge(o performanceAggregate) {
	a.liveTurns += o.liveTurns
	a.timedTurns += o.timedTurns
	if len(o.ttftSamples) > 0 {
		a.ttftSamples = append(a.ttftSamples, o.ttftSamples...)
	}
	a.ttftSum += o.ttftSum
	a.ttfaSum += o.ttfaSum
	a.ttfaCount += o.ttfaCount
	a.liveGenTokens += o.liveGenTokens
	a.liveGenMs += o.liveGenMs
	a.estGenTokens += o.estGenTokens
	a.estModelMs += o.estModelMs
	a.totalDurationMs += o.totalDurationMs
	a.toolDurationMs += o.toolDurationMs
	a.modelDurationMs += o.modelDurationMs
}

func (a performanceAggregate) metrics() *performanceMetrics {
	if a.timedTurns == 0 && a.liveTurns == 0 {
		return nil
	}
	m := &performanceMetrics{
		LiveTurns:       a.liveTurns,
		TimedTurns:      a.timedTurns,
		TotalDurationMs: a.totalDurationMs,
		ToolDurationMs:  a.toolDurationMs,
		ModelDurationMs: a.modelDurationMs,
	}
	if n := len(a.ttftSamples); n > 0 {
		avg := math.Round(float64(a.ttftSum) / float64(n))
		m.AvgTtftMs = &avg
		sorted := slices.Clone(a.ttftSamples)
		slices.Sort(sorted)
		var p50 float64
		if n%2 == 1 {
			p50 = float64(sorted[n/2])
		} else {
			p50 = math.Round(float64(sorted[n/2-1]+sorted[n/2]) / 2.0)
		}
		m.P50TtftMs = &p50
	}
	if a.ttfaCount > 0 {
		avg := math.Round(float64(a.ttfaSum) / float64(a.ttfaCount))
		m.AvgTtfaMs = &avg
	}
	if a.liveGenTokens > 0 && a.liveGenMs >= minPerformanceDurationMs {
		tps := round1(float64(a.liveGenTokens) / (float64(a.liveGenMs) / 1000.0))
		m.GenTokPerSec = &tps
	}
	if a.estGenTokens > 0 && a.estModelMs >= minPerformanceDurationMs {
		tps := round1(float64(a.estGenTokens) / (float64(a.estModelMs) / 1000.0))
		m.EstTokPerSec = &tps
	}
	return m
}

func (a performanceAggregate) clone() performanceAggregate {
	cp := a
	if len(a.ttftSamples) > 0 {
		cp.ttftSamples = slices.Clone(a.ttftSamples)
	}
	return cp
}

// attachLiveTimings overlays live-observed stream timestamps and fallback tool
// durations onto usage records read from Native history before persisting.
func (s *State) attachLiveTimings(key string, records []usageRecord) []usageRecord {
	if len(records) == 0 {
		return records
	}
	for i := range records {
		r := &records[i]
		snap, ok := s.timings.snapshot(key, r.Message, r.Created, r.Completed)
		if !ok {
			continue
		}
		if r.ToolMs == 0 && snap.ToolMs > 0 {
			r.ToolMs = snap.ToolMs
		}
		if !snap.Unverified && snap.FirstTokenAt > 0 {
			ft, ftx, source := normalizeStepTimestamps(r.Created, r.Completed, snap.FirstTokenAt, snap.FirstTextAt, timingSourceLive)
			if source == timingSourceLive {
				r.FirstTokenAt = ft
				r.FirstTextAt = ftx
				r.TimingSource = timingSourceLive
			}
		}
	}
	return records
}

// enrichHistoryTimings attaches live and persisted timing metrics (TTFT, TTFA,
// pure generation tok/s, model vs tool breakdown) to assistant messages.
// The caller supplies the key of the store that produced this page.
func (s *State) enrichHistoryTimings(ctx context.Context, key string, messages []historyMessage) {
	if len(messages) == 0 {
		return
	}
	var ids []string
	for _, m := range messages {
		if m.Role == "assistant" && m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	var stored map[string]storedMessageTiming
	if s.usage != nil {
		if loaded, err := s.usage.loadMessageTimings(ctx, key, ids); err == nil {
			stored = loaded
		}
	}
	for i := range messages {
		m := &messages[i]
		if m.Role != "assistant" || m.ID == "" {
			continue
		}
		var ft, ftx, toolMs int64
		var source string
		if m.Timing != nil {
			toolMs = m.Timing.ToolMs
		}
		if row, ok := stored[m.ID]; ok {
			ft = row.FirstTokenAt
			ftx = row.FirstTextAt
			if toolMs == 0 && row.ToolMs > 0 {
				toolMs = row.ToolMs
			}
			source = row.TimingSource
		}
		if snap, ok := s.timings.snapshot(key, m.ID, m.Created, m.Completed); ok {
			if toolMs == 0 && snap.ToolMs > 0 {
				toolMs = snap.ToolMs
			}
			if source != timingSourceLive && !snap.Unverified && snap.FirstTokenAt > 0 {
				ft = snap.FirstTokenAt
				ftx = snap.FirstTextAt
				source = timingSourceLive
			}
		}
		var output, reasoning int64
		if m.Usage != nil {
			output = m.Usage.Output
			reasoning = m.Usage.Reasoning
		}
		m.Timing = computeStepTiming(m.Created, m.Completed, ft, ftx, toolMs, source, output, reasoning)
	}
}
