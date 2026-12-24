package ade

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A session's context window usage, read from Native's experimental
// `GET /api/experimental/session/{id}/context/usage`. Whether the Provider
// serves it is learnt from the first call (Provider.contextUsage), the way
// the Job API is (execution_rest.go executionJobs), never from a version.

const (
	// Only bucket totals are returned, so one item per bucket is enough.
	contextUsageQuery     = "?includeText=false&topItems=1"
	contextUsageMaxBody   = 1 << 20
	contextUsageMaxBucket = 24
)

var (
	errContextUsageUnsupported = errors.New("context usage is not served by this provider")
	errContextUsageInvalid     = errors.New("invalid native context usage")
	contextBucketID            = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
)

func contextUsageReason(p *Provider) string {
	switch p.Protocol {
	case protocolClaude:
		return "Claude Code가 이 세션에서 실행 중일 때 확인할 수 있습니다."
	case protocolCodex:
		return "Codex는 컨텍스트 구성을 제공하지 않습니다."
	}
	if p.contextUsage != nil && p.contextUsage.Load() < 0 {
		return "이 OpenCode 버전에서는 컨텍스트 사용량 API가 확인되지 않았습니다."
	}
	return "세션의 컨텍스트 사용량을 처음 읽으면 확인됩니다."
}

type contextCacheTokens struct {
	Input      int64 `json:"input"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
}

type contextUsageModel struct {
	ID         string `json:"id"`
	ProviderID string `json:"providerID"`
	Variant    string `json:"variant,omitempty"`
}

// contextUsageView is what the route answers: sizes and counts only. Native's
// prompt parts, bucket items (labels name messages, files and tools), steps
// (labelled by prompt) and media are left out.
type contextUsageView struct {
	Session         string `json:"session"`
	Provider        string `json:"provider"`
	Compacted       bool   `json:"compacted"`
	CompactionCount int64  `json:"compactionCount"`
	EstimatedTotal  int64  `json:"estimatedTotal"`
	Window          struct {
		Measured          int64              `json:"measured"`
		Limit             int64              `json:"limit"`
		CompactionTrigger *int64             `json:"compactionTrigger,omitempty"`
		Reserve           *int64             `json:"reserve,omitempty"`
		Model             *contextUsageModel `json:"model,omitempty"`
	} `json:"window"`
	Cache struct {
		Last    contextCacheTokens `json:"last"`
		Session contextCacheTokens `json:"session"`
		Misses  int64              `json:"misses"`
	} `json:"cache"`
	Buckets []contextUsageBucket `json:"buckets"`
}

type contextUsageBucket struct {
	ID     string `json:"id"`
	Tokens int64  `json:"tokens"`
	Count  int64  `json:"count"`
}

// nativeContextUsage decodes only the fields the view keeps.
type nativeContextUsage struct {
	Data *struct {
		SessionID       string `json:"sessionID"`
		Compacted       bool   `json:"compacted"`
		CompactionCount int64  `json:"compactionCount"`
		EstimatedTotal  int64  `json:"estimatedTotal"`
		Window          *struct {
			Measured          int64              `json:"measured"`
			Limit             int64              `json:"limit"`
			CompactionTrigger *int64             `json:"compactionTrigger"`
			Reserve           *int64             `json:"reserve"`
			Model             *contextUsageModel `json:"model"`
		} `json:"window"`
		Cache *struct {
			Last    contextCacheTokens `json:"last"`
			Session contextCacheTokens `json:"session"`
			Misses  int64              `json:"misses"`
		} `json:"cache"`
		Buckets []contextUsageBucket `json:"buckets"`
	} `json:"data"`
}

// readContextUsage asks Native for one session's usage. A 404 or 405 while
// the session itself still answers means this Provider process does not
// serve the endpoint: that is remembered and it is not asked again.
func (p *Provider) readContextUsage(ctx context.Context, sessionID string) (*contextUsageView, error) {
	if p.contextUsage != nil && p.contextUsage.Load() < 0 {
		return nil, errContextUsageUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	path := "/api/experimental/session/" + url.PathEscape(sessionID) + "/context/usage" + contextUsageQuery
	r, err := p.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		if status := nativeStatus(err); p.contextUsage != nil && (status == http.StatusNotFound || status == http.StatusMethodNotAllowed) {
			unavailable := status == http.StatusMethodNotAllowed
			if !unavailable {
				// The route answers 404 for a deleted session too.
				value, getErr := p.call(ctx, http.MethodGet, p.sessionPath(sessionID), nil)
				unavailable = getErr == nil && object(p.unwrap(value))["id"] == sessionID
			}
			if unavailable {
				p.contextUsage.CompareAndSwap(0, -1)
				if p.contextUsage.Load() < 0 {
					return nil, errContextUsageUnsupported
				}
			}
		}
		return nil, err
	}
	defer r.Body.Close()
	var raw nativeContextUsage
	if err := json.NewDecoder(io.LimitReader(r.Body, contextUsageMaxBody)).Decode(&raw); err != nil {
		return nil, errContextUsageInvalid
	}
	view, err := contextUsageFromNative(raw, sessionID)
	if err != nil {
		return nil, err
	}
	view.Provider = p.ID
	if p.contextUsage != nil {
		p.contextUsage.Store(1)
	}
	return view, nil
}

func contextUsageFromNative(raw nativeContextUsage, sessionID string) (*contextUsageView, error) {
	d := raw.Data
	if d == nil || d.SessionID != sessionID || d.Window == nil || d.Cache == nil {
		return nil, errContextUsageInvalid
	}
	numbers := []int64{d.CompactionCount, d.EstimatedTotal, d.Window.Measured, d.Window.Limit, d.Cache.Misses,
		d.Cache.Last.Input, d.Cache.Last.CacheRead, d.Cache.Last.CacheWrite,
		d.Cache.Session.Input, d.Cache.Session.CacheRead, d.Cache.Session.CacheWrite}
	for _, optional := range []*int64{d.Window.CompactionTrigger, d.Window.Reserve} {
		if optional != nil {
			numbers = append(numbers, *optional)
		}
	}
	if slices.ContainsFunc(numbers, func(n int64) bool { return n < 0 }) {
		return nil, errContextUsageInvalid
	}
	view := &contextUsageView{Compacted: d.Compacted, CompactionCount: d.CompactionCount, EstimatedTotal: d.EstimatedTotal}
	view.Window.Measured, view.Window.Limit = d.Window.Measured, d.Window.Limit
	view.Window.CompactionTrigger, view.Window.Reserve = d.Window.CompactionTrigger, d.Window.Reserve
	if m := d.Window.Model; m != nil && m.ID != "" && m.ProviderID != "" {
		view.Window.Model = &contextUsageModel{ID: clippedText(m.ID, 200), ProviderID: clippedText(m.ProviderID, 200), Variant: clippedText(m.Variant, 100)}
	}
	view.Cache.Last, view.Cache.Session, view.Cache.Misses = d.Cache.Last, d.Cache.Session, d.Cache.Misses
	view.Buckets = []contextUsageBucket{}
	seen := map[string]bool{}
	for _, b := range d.Buckets {
		// An id outside the documented shape is dropped, not passed on.
		if !contextBucketID.MatchString(b.ID) || seen[b.ID] || b.Tokens < 0 || b.Count < 0 {
			continue
		}
		seen[b.ID] = true
		view.Buckets = append(view.Buckets, contextUsageBucket{ID: b.ID, Tokens: b.Tokens, Count: b.Count})
	}
	slices.SortStableFunc(view.Buckets, func(a, b contextUsageBucket) int {
		if a.Tokens != b.Tokens {
			if a.Tokens > b.Tokens {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	if len(view.Buckets) > contextUsageMaxBucket {
		view.Buckets = view.Buckets[:contextUsageMaxBucket]
	}
	return view, nil
}

// sessionContextUsage is GET /api/sessions/{key}/context-usage. The request's
// query is not read: prompt text is never asked of Native.
func (s *State) sessionContextUsage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scope, p, _, _, online := s.requestHistory(w, r)
	if p == nil {
		return
	}
	if withheld(w, p, scope.Directory) {
		return
	}
	if p.contextUsage != nil && p.contextUsage.Load() < 0 {
		http.Error(w, contextUsageReason(p), http.StatusConflict)
		return
	}
	if !online {
		http.Error(w, "Provider가 오프라인입니다.", http.StatusServiceUnavailable)
		return
	}
	var before int32
	if p.contextUsage != nil {
		before = p.contextUsage.Load()
	}
	view, err := p.readContextUsage(r.Context(), scope.Session)
	if p.contextUsage != nil && p.contextUsage.Load() != before {
		s.mu.Lock()
		if current := s.providers[p.ID]; current != nil && current.epoch == p.epoch {
			s.emit("", "providers", s.providerViews())
		}
		s.mu.Unlock()
	}
	switch {
	case errors.Is(err, errContextUsageUnsupported):
		http.Error(w, contextUsageReason(p), http.StatusConflict)
		return
	case errors.Is(err, errContextUsageInvalid):
		http.Error(w, "Provider가 보낸 컨텍스트 사용량을 읽을 수 없습니다.", http.StatusBadGateway)
		return
	case err != nil:
		nativeError(w, err)
		return
	}
	if !s.historyCurrent(scope, p) {
		http.Error(w, "세션 연결이 변경됐습니다.", http.StatusConflict)
		return
	}
	view.Session = scope.Key
	writeJSON(w, view)
}
