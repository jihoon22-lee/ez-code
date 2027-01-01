package ade

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// modelPrice holds custom local USD pricing per 1,000,000 tokens for a model
// (exact match or longest case-insensitive prefix). It is used ONLY when a
// Provider did not report an exact cost for a turn (cost == 0).
type modelPrice struct {
	Model          string   `json:"model"`
	InputPerM      float64  `json:"inputPerM"`
	OutputPerM     float64  `json:"outputPerM"`
	CacheReadPerM  float64  `json:"cacheReadPerM"`
	CacheWritePerM float64  `json:"cacheWritePerM"`
	Updated        int64    `json:"updated"`
	Builtin        bool     `json:"builtin,omitempty"`
	Unspecified    []string `json:"unspecified,omitempty"`
}

// usageBudget defines personal daily/monthly spend alert caps.
// Scope is "global" or a registered project ID.
type usageBudget struct {
	Scope          string  `json:"scope"`
	DailyUSD       float64 `json:"dailyUsd"`
	MonthlyUSD     float64 `json:"monthlyUsd"`
	WarnPct        int     `json:"warnPct"`
	PauseAutoOnCap bool    `json:"pauseAutoOnCap"`
	Updated        int64   `json:"updated"`
}

// Each component is in USD. A missing rate excludes only that part from
// the estimate. Explicitly pricing a component at zero does not mark a gap.
type costItems struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`
	Partial    bool    `json:"partial,omitempty"`
}

// Accumulate unrounded charges with Kahan summation. Repeated small
// charges (e.g. ten $0.10 turns) must still reach a $1 budget.
type costSum struct{ value, correction float64 }

func (s *costSum) add(amount float64) {
	if amount == 0 {
		return
	}
	y := amount - s.correction
	next := s.value + y
	s.correction = (next - s.value) - y
	s.value = next
}

type budgetTotals struct {
	reported, estimated, input, output, cacheRead, cacheWrite costSum
	partial                                                   bool
}

func (b *budgetTotals) add(reported, estimated float64, items costItems) {
	b.reported.add(reported)
	b.estimated.add(estimated)
	b.input.add(items.Input)
	b.output.add(items.Output)
	b.cacheRead.add(items.CacheRead)
	b.cacheWrite.add(items.CacheWrite)
	b.partial = b.partial || items.Partial
}

func (b *budgetTotals) period(limit float64, warnPct int) budgetPeriodStatus {
	period := evaluatePeriod(limit, b.reported.value, b.estimated.value, warnPct)
	period.Estimate = costItems{
		Input: b.input.value, Output: b.output.value, CacheRead: b.cacheRead.value,
		CacheWrite: b.cacheWrite.value, Partial: b.partial,
	}
	return period
}

type budgetPeriodStatus struct {
	Estimate     costItems `json:"estimate"`
	LimitUSD     float64   `json:"limitUsd"`
	ReportedUSD  float64   `json:"reportedUsd"`
	EstimatedUSD float64   `json:"estimatedUsd"`
	TotalUSD     float64   `json:"totalUsd"`
	Ratio        float64   `json:"ratio"`
	State        string    `json:"state"` // "none" | "ok" | "warning" | "exceeded"
}

type budgetStatusView struct {
	Scope      string             `json:"scope"`
	Budget     usageBudget        `json:"budget"`
	Daily      budgetPeriodStatus `json:"daily"`
	Monthly    budgetPeriodStatus `json:"monthly"`
	State      string             `json:"state"` // "none" | "ok" | "warning" | "exceeded"
	AutoPaused bool               `json:"autoPaused"`
}

// builtinModelPrices provides reference local estimates (USD / 1M tokens) when
// neither the Provider nor the user's custom model_pricing table supplies one.
// Users can override any entry in model_pricing.
var builtinModelPrices = []modelPrice{
	{Model: "claude-opus-4", InputPerM: 15.0, OutputPerM: 75.0, CacheReadPerM: 1.5, CacheWritePerM: 18.75, Builtin: true},
	{Model: "claude-sonnet-4", InputPerM: 3.0, OutputPerM: 15.0, CacheReadPerM: 0.3, CacheWritePerM: 3.75, Builtin: true},
	{Model: "claude-3-7-sonnet", InputPerM: 3.0, OutputPerM: 15.0, CacheReadPerM: 0.3, CacheWritePerM: 3.75, Builtin: true},
	{Model: "claude-3-5-haiku", InputPerM: 0.8, OutputPerM: 4.0, CacheReadPerM: 0.08, CacheWritePerM: 1.0, Builtin: true},
	{Model: "gpt-5", InputPerM: 1.25, OutputPerM: 10.0, CacheReadPerM: 0.125, CacheWritePerM: 0, Builtin: true},
	{Model: "gpt-4.1", InputPerM: 2.0, OutputPerM: 8.0, CacheReadPerM: 0.5, CacheWritePerM: 0, Builtin: true},
	{Model: "o3", InputPerM: 2.0, OutputPerM: 8.0, CacheReadPerM: 0.5, CacheWritePerM: 0, Builtin: true},
	{Model: "gemini-2.5-pro", InputPerM: 1.25, OutputPerM: 10.0, CacheReadPerM: 0.31, CacheWritePerM: 0, Builtin: true},
	{Model: "gemini-2.5-flash", InputPerM: 0.15, OutputPerM: 0.6, CacheReadPerM: 0.0375, CacheWritePerM: 0, Builtin: true},
}

// Bit order is part of the additive model_pricing migration.
var rateFields = [...]string{"inputPerM", "outputPerM", "cacheReadPerM", "cacheWritePerM"}

func (s *State) loadModelPricing(ctx context.Context) ([]modelPrice, error) {
	if s.registry == nil || s.registry.db == nil {
		return slices.Clone(builtinModelPrices), nil
	}
	rows, err := s.registry.db.QueryContext(ctx,
		`SELECT model, input_per_m, output_per_m, cache_read_per_m, cache_write_per_m, updated, missing_rates FROM model_pricing ORDER BY model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	custom := map[string]modelPrice{}
	var out []modelPrice
	for rows.Next() {
		var p modelPrice
		var missing int
		if err := rows.Scan(&p.Model, &p.InputPerM, &p.OutputPerM, &p.CacheReadPerM, &p.CacheWritePerM, &p.Updated, &missing); err != nil {
			return nil, err
		}
		for i, name := range rateFields {
			if missing&(1<<i) != 0 {
				p.Unspecified = append(p.Unspecified, name)
			}
		}
		custom[strings.ToLower(p.Model)] = p
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, b := range builtinModelPrices {
		if _, overridden := custom[strings.ToLower(b.Model)]; !overridden {
			out = append(out, b)
		}
	}
	slices.SortFunc(out, func(a, b modelPrice) int {
		if a.Builtin != b.Builtin {
			if !a.Builtin {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Model), strings.ToLower(b.Model))
	})
	return out, nil
}

// matchModelPrice finds the best matching price entry for modelID (exact match
// or longest prefix, after stripping optional "provider/" prefix).
func matchModelPrice(modelID string, prices []modelPrice) (modelPrice, bool) {
	norm := strings.ToLower(strings.TrimSpace(modelID))
	if norm == "" {
		return modelPrice{}, false
	}
	short := norm
	if _, after, ok := strings.Cut(norm, "/"); ok && after != "" {
		short = after
	}
	var best modelPrice
	bestScore := -1
	for _, p := range prices {
		key := strings.ToLower(strings.TrimSpace(p.Model))
		if key == "" {
			continue
		}
		customBonus := 0
		if !p.Builtin {
			customBonus = 1000
		}
		switch {
		case key == norm || key == short:
			score := customBonus + 500 + len(key)
			if score > bestScore {
				best, bestScore = p, score
			}
		case strings.HasPrefix(short, key) || strings.HasPrefix(norm, key):
			score := customBonus + len(key)
			if score > bestScore {
				best, bestScore = p, score
			}
		}
	}
	return best, bestScore >= 0
}

func estimateRowCost(row ledgerRow, prices []modelPrice) (float64, costItems) {
	if row.Cost > 0 {
		return 0, costItems{}
	}
	p, matched := matchModelPrice(row.Model, prices)
	var items costItems
	charge := func(tokens int64, rate float64, field string) float64 {
		if tokens != 0 && (!matched || slices.Contains(p.Unspecified, field)) {
			items.Partial = true
			return 0
		}
		return float64(tokens) * rate
	}
	input := charge(row.Input, p.InputPerM, "inputPerM")
	output := charge(row.Output+row.Reasoning, p.OutputPerM, "outputPerM")
	read := charge(row.CacheRead, p.CacheReadPerM, "cacheReadPerM")
	write := charge(row.CacheWrite, p.CacheWritePerM, "cacheWritePerM")
	total := (input + output + read + write) / 1_000_000
	if total < 0 || math.IsNaN(total) || math.IsInf(total, 0) {
		return 0, costItems{Partial: true}
	}
	items.Input, items.Output = input/1_000_000, output/1_000_000
	items.CacheRead, items.CacheWrite = read/1_000_000, write/1_000_000
	return total, items
}

func defaultBudget(scope string) usageBudget {
	return usageBudget{
		Scope:          scope,
		DailyUSD:       0,
		MonthlyUSD:     0,
		WarnPct:        80,
		PauseAutoOnCap: true,
	}
}

func (s *State) loadBudget(ctx context.Context, scope string) (usageBudget, error) {
	if scope == "" {
		scope = "global"
	}
	b := defaultBudget(scope)
	if s.registry == nil || s.registry.db == nil {
		return b, nil
	}
	var pause int
	err := s.registry.db.QueryRowContext(ctx,
		`SELECT daily_usd, monthly_usd, warn_pct, pause_auto_on_cap, updated FROM usage_budgets WHERE scope=?`,
		scope,
	).Scan(&b.DailyUSD, &b.MonthlyUSD, &b.WarnPct, &pause, &b.Updated)
	if err == sql.ErrNoRows {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	b.PauseAutoOnCap = pause != 0
	if b.WarnPct <= 0 || b.WarnPct >= 100 {
		b.WarnPct = 80
	}
	return b, nil
}

func evaluatePeriod(limit, reported, estimated float64, warnPct int) budgetPeriodStatus {
	total := reported + estimated
	st := budgetPeriodStatus{
		LimitUSD:     limit,
		ReportedUSD:  reported,
		EstimatedUSD: estimated,
		TotalUSD:     total,
		State:        "none",
	}
	if limit <= 0 {
		return st
	}
	ratio := total / limit
	st.Ratio = ratio
	switch {
	case ratio >= 1.0:
		st.State = "exceeded"
	case ratio >= float64(warnPct)/100:
		st.State = "warning"
	default:
		st.State = "ok"
	}
	return st
}

func worstBudgetState(a, b string) string {
	rank := map[string]int{"none": 0, "ok": 1, "warning": 2, "exceeded": 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

func (s *State) computeBudgetStatus(ctx context.Context, scope string, now time.Time) (budgetStatusView, error) {
	if scope == "" {
		scope = "global"
	}
	budget, err := s.loadBudget(ctx, scope)
	if err != nil {
		return budgetStatusView{}, err
	}
	prices, err := s.loadModelPricing(ctx)
	if err != nil {
		return budgetStatusView{}, err
	}

	loc := now.Location()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
	dayStartMs := dayStart.UnixMilli()
	monthStartMs := monthStart.UnixMilli()
	nowMs := now.Add(time.Minute).UnixMilli()

	var projectFilter []string
	if scope != "global" {
		projectFilter = []string{scope}
	}

	var day, month budgetTotals
	if s.usage != nil && s.usage.db != nil {
		err = s.usage.rows(ctx, monthStartMs, nowMs, projectFilter, func(row ledgerRow) {
			est, items := estimateRowCost(row, prices)
			month.add(row.Cost, est, items)
			if row.Created >= dayStartMs {
				day.add(row.Cost, est, items)
			}
		})
		if err != nil {
			return budgetStatusView{}, err
		}
	}

	daily := day.period(budget.DailyUSD, budget.WarnPct)
	monthly := month.period(budget.MonthlyUSD, budget.WarnPct)
	overall := worstBudgetState(daily.State, monthly.State)
	return budgetStatusView{
		Scope:      scope,
		Budget:     budget,
		Daily:      daily,
		Monthly:    monthly,
		State:      overall,
		AutoPaused: overall == "exceeded" && budget.PauseAutoOnCap,
	}, nil
}

// isAutoBudgetPaused reports whether automatic execution (scheduled runs or
// automatic check retries) should pause for the given project because either
// the global or project personal budget cap reached 100% with pauseAutoOnCap on.
// Manual user prompts are NEVER hard-blocked by this helper.
func (s *State) isAutoBudgetPaused(ctx context.Context, projectID string) bool {
	if s == nil || s.registry == nil || s.registry.db == nil {
		return false
	}
	now := time.Now()
	for _, scope := range []string{"global", projectID} {
		// Few have a limit: nobody adds up the month for the others.
		if budget, err := s.loadBudget(ctx, scope); scope == "" || err != nil || !budget.PauseAutoOnCap || budget.DailyUSD <= 0 && budget.MonthlyUSD <= 0 {
			continue
		}
		if st, err := s.computeBudgetStatus(ctx, scope, now); err == nil && st.AutoPaused {
			return true
		}
	}
	return false
}

// Browsers that read a revision write against that revision. The condition
// belongs to the same SQLite statement as the change, including creation.
// Earlier Gateways do not send expectedUpdated.
func (s *State) budgetSaved(w http.ResponseWriter, result sql.Result, err error, scope string, conditional bool) bool {
	if err != nil {
		http.Error(w, "예산이나 단가 변경을 저장할 수 없습니다.", http.StatusInternalServerError)
		return false
	}
	changes, err := result.RowsAffected()
	if err != nil {
		http.Error(w, "변경 결과를 확인할 수 없습니다. 다시 불러오세요.", http.StatusInternalServerError)
		return false
	}
	if changes == 0 && conditional {
		http.Error(w, "다른 창에서 변경하거나 삭제했습니다. 저장된 값을 먼저 확인하세요.", http.StatusConflict)
		return false
	}
	if changes > 0 {
		s.mu.Lock()
		s.emit("", "budget-changed", obj{"scope": scope})
		s.mu.Unlock()
	}
	return true
}

func (s *State) pricingBudgetRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/usage/pricing", func(w http.ResponseWriter, r *http.Request) {
		items, err := s.loadModelPricing(r.Context())
		if err != nil {
			http.Error(w, "단가표를 읽을 수 없습니다.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, obj{"items": items})
	})
	mux.HandleFunc("PUT /api/usage/pricing", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ExpectedUpdated *int64   `json:"expectedUpdated"`
			Model           string   `json:"model"`
			InputPerM       *float64 `json:"inputPerM"`
			OutputPerM      *float64 `json:"outputPerM"`
			CacheReadPerM   *float64 `json:"cacheReadPerM"`
			CacheWritePerM  *float64 `json:"cacheWritePerM"`
		}
		if !input(w, r, &in) {
			return
		}
		model := strings.TrimSpace(in.Model)
		if model == "" || len(model) > 120 {
			http.Error(w, "올바른 모델 이름을 입력하세요.", http.StatusBadRequest)
			return
		}
		var rates [4]float64
		missing := 0
		for i, v := range []*float64{in.InputPerM, in.OutputPerM, in.CacheReadPerM, in.CacheWritePerM} {
			if v == nil {
				missing |= 1 << i
				continue
			}
			if math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 || *v > 10000 {
				http.Error(w, "단가는 0 이상 10,000 이하의 숫자여야 합니다.", http.StatusBadRequest)
				return
			}
			rates[i] = *v
		}
		if missing == (1<<len(rates))-1 {
			http.Error(w, "단가를 하나 이상 입력하세요.", http.StatusBadRequest)
			return
		}
		if s.registry == nil || s.registry.db == nil {
			http.Error(w, "저장소를 사용할 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		now := time.Now().UnixMilli()
		result, err := s.registry.db.ExecContext(r.Context(),
			`INSERT INTO model_pricing(model, input_per_m, output_per_m, cache_read_per_m, cache_write_per_m, updated, missing_rates)
			 SELECT ?1,?2,?3,?4,?5,?6,?7
			 WHERE ?8 IS NULL OR ?8=0 OR EXISTS(SELECT 1 FROM model_pricing WHERE model=?1 AND updated=?8)
			 ON CONFLICT(model) DO UPDATE SET
			   input_per_m=excluded.input_per_m, output_per_m=excluded.output_per_m,
			   cache_read_per_m=excluded.cache_read_per_m, cache_write_per_m=excluded.cache_write_per_m,
			   updated=max(model_pricing.updated+1,excluded.updated), missing_rates=excluded.missing_rates
			 WHERE ?8 IS NULL OR model_pricing.updated=?8`,
			model, rates[0], rates[1], rates[2], rates[3], now, missing, in.ExpectedUpdated,
		)
		if !s.budgetSaved(w, result, err, "", in.ExpectedUpdated != nil) {
			return
		}
		items, err := s.loadModelPricing(r.Context())
		if err != nil {
			http.Error(w, "단가를 저장했지만 목록을 다시 읽지 못했습니다.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, obj{"ok": true, "items": items})
	})
	mux.HandleFunc("DELETE /api/usage/pricing", func(w http.ResponseWriter, r *http.Request) {
		model := strings.TrimSpace(r.URL.Query().Get("model"))
		if model == "" || len(model) > 120 {
			http.Error(w, "삭제할 모델 이름을 입력하세요.", http.StatusBadRequest)
			return
		}
		if s.registry == nil || s.registry.db == nil {
			http.Error(w, "저장소를 사용할 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		var expected *int64
		if r.URL.Query().Has("expectedUpdated") {
			v, err := strconv.ParseInt(r.URL.Query().Get("expectedUpdated"), 10, 64)
			if err != nil || v <= 0 {
				http.Error(w, "삭제할 단가의 저장 시각을 확인하세요.", http.StatusBadRequest)
				return
			}
			expected = &v
		}
		result, err := s.registry.db.ExecContext(r.Context(), `DELETE FROM model_pricing WHERE model=?1 AND (?2 IS NULL OR updated=?2)`, model, expected)
		if !s.budgetSaved(w, result, err, "", expected != nil) {
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/usage/budget", func(w http.ResponseWriter, r *http.Request) {
		scope := strings.TrimSpace(r.URL.Query().Get("scope"))
		if scope == "" {
			scope = "global"
		}
		b, err := s.loadBudget(r.Context(), scope)
		if err != nil {
			http.Error(w, "예산 설정을 읽을 수 없습니다.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, b)
	})
	mux.HandleFunc("PUT /api/usage/budget", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ExpectedUpdated *int64  `json:"expectedUpdated"`
			Scope           string  `json:"scope"`
			DailyUSD        float64 `json:"dailyUsd"`
			MonthlyUSD      float64 `json:"monthlyUsd"`
			WarnPct         int     `json:"warnPct"`
			PauseAutoOnCap  *bool   `json:"pauseAutoOnCap"`
		}
		if !input(w, r, &in) {
			return
		}
		scope := strings.TrimSpace(in.Scope)
		if scope == "" {
			scope = "global"
		}
		if scope != "global" {
			s.mu.Lock()
			_, ok := s.projects[scope]
			s.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
		}
		for _, v := range []float64{in.DailyUSD, in.MonthlyUSD} {
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1_000_000 {
				http.Error(w, "예산 한도는 0 이상이어야 합니다.", http.StatusBadRequest)
				return
			}
		}
		warnPct := in.WarnPct
		if warnPct == 0 {
			warnPct = 80
		}
		if warnPct < 10 || warnPct > 99 {
			http.Error(w, "경고 임계치는 10~99% 사이여야 합니다.", http.StatusBadRequest)
			return
		}
		pauseAuto := true
		if in.PauseAutoOnCap != nil {
			pauseAuto = *in.PauseAutoOnCap
		}
		if s.registry == nil || s.registry.db == nil {
			http.Error(w, "저장소를 사용할 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		pauseInt := 0
		if pauseAuto {
			pauseInt = 1
		}
		now := time.Now().UnixMilli()
		result, err := s.registry.db.ExecContext(r.Context(),
			`INSERT INTO usage_budgets(scope, daily_usd, monthly_usd, warn_pct, pause_auto_on_cap, updated)
			 SELECT ?1,?2,?3,?4,?5,?6
			 WHERE ?7 IS NULL OR ?7=0 OR EXISTS(SELECT 1 FROM usage_budgets WHERE scope=?1 AND updated=?7)
			 ON CONFLICT(scope) DO UPDATE SET
			   daily_usd=excluded.daily_usd, monthly_usd=excluded.monthly_usd,
			   warn_pct=excluded.warn_pct, pause_auto_on_cap=excluded.pause_auto_on_cap,
			   updated=max(usage_budgets.updated+1,excluded.updated)
			 WHERE ?7 IS NULL OR usage_budgets.updated=?7`,
			scope, in.DailyUSD, in.MonthlyUSD, warnPct, pauseInt, now, in.ExpectedUpdated,
		)
		if !s.budgetSaved(w, result, err, scope, in.ExpectedUpdated != nil) {
			return
		}
		status, err := s.computeBudgetStatus(r.Context(), scope, time.Now())
		if err != nil {
			http.Error(w, "예산을 저장했지만 적용 상태를 확인하지 못했습니다. 다시 불러오세요.", http.StatusInternalServerError)
			return
		}
		writeJSON(w, status)
	})
	mux.HandleFunc("GET /api/usage/budget/status", func(w http.ResponseWriter, r *http.Request) {
		scope := strings.TrimSpace(r.URL.Query().Get("scope"))
		if scope == "" {
			scope = "global"
		}
		status, err := s.computeBudgetStatus(r.Context(), scope, time.Now())
		if err != nil {
			http.Error(w, "예산 상태를 계산하지 못했습니다.", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, status)
	})
}
