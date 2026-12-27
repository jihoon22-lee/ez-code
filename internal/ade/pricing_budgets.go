package ade

import (
	"context"
	"database/sql"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
)

// modelPrice holds custom local USD pricing per 1,000,000 tokens for a model
// (exact match or longest case-insensitive prefix). It is used ONLY when a
// Provider did not report an exact cost for a turn (cost == 0).
type modelPrice struct {
	Model          string  `json:"model"`
	InputPerM      float64 `json:"inputPerM"`
	OutputPerM     float64 `json:"outputPerM"`
	CacheReadPerM  float64 `json:"cacheReadPerM"`
	CacheWritePerM float64 `json:"cacheWritePerM"`
	Updated        int64   `json:"updated"`
	Builtin        bool    `json:"builtin,omitempty"`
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

type budgetPeriodStatus struct {
	LimitUSD     float64 `json:"limitUsd"`
	ReportedUSD  float64 `json:"reportedUsd"`
	EstimatedUSD float64 `json:"estimatedUsd"`
	TotalUSD     float64 `json:"totalUsd"`
	Ratio        float64 `json:"ratio"`
	State        string  `json:"state"` // "none" | "ok" | "warning" | "exceeded"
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

func (s *State) loadModelPricing(ctx context.Context) ([]modelPrice, error) {
	if s.registry == nil || s.registry.db == nil {
		return slices.Clone(builtinModelPrices), nil
	}
	rows, err := s.registry.db.QueryContext(ctx,
		`SELECT model, input_per_m, output_per_m, cache_read_per_m, cache_write_per_m, updated FROM model_pricing ORDER BY model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	custom := map[string]modelPrice{}
	var out []modelPrice
	for rows.Next() {
		var p modelPrice
		if err := rows.Scan(&p.Model, &p.InputPerM, &p.OutputPerM, &p.CacheReadPerM, &p.CacheWritePerM, &p.Updated); err != nil {
			return nil, err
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

func estimateRowCost(row ledgerRow, prices []modelPrice) (float64, bool) {
	if row.Cost > 0 {
		return 0, false
	}
	p, ok := matchModelPrice(row.Model, prices)
	if !ok {
		return 0, false
	}
	est := (float64(row.Input)*p.InputPerM +
		float64(row.Output+row.Reasoning)*p.OutputPerM +
		float64(row.CacheRead)*p.CacheReadPerM +
		float64(row.CacheWrite)*p.CacheWritePerM) / 1_000_000.0
	if est <= 0 || math.IsNaN(est) || math.IsInf(est, 0) {
		return 0, false
	}
	return est, true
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
	case ratio*100.0 >= float64(warnPct):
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

	var dayRep, dayEst, monthRep, monthEst float64
	if s.usage != nil && s.usage.db != nil {
		err = s.usage.rows(ctx, monthStartMs, nowMs, projectFilter, func(row ledgerRow) {
			rep := row.Cost
			est, _ := estimateRowCost(row, prices)
			monthRep += rep
			monthEst += est
			if row.Created >= dayStartMs {
				dayRep += rep
				dayEst += est
			}
		})
		if err != nil {
			return budgetStatusView{}, err
		}
	}

	daily := evaluatePeriod(budget.DailyUSD, dayRep, dayEst, budget.WarnPct)
	monthly := evaluatePeriod(budget.MonthlyUSD, monthRep, monthEst, budget.WarnPct)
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
	if st, err := s.computeBudgetStatus(ctx, "global", now); err == nil && st.AutoPaused {
		return true
	}
	if projectID != "" {
		if st, err := s.computeBudgetStatus(ctx, projectID, now); err == nil && st.AutoPaused {
			return true
		}
	}
	return false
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
			Model          string  `json:"model"`
			InputPerM      float64 `json:"inputPerM"`
			OutputPerM     float64 `json:"outputPerM"`
			CacheReadPerM  float64 `json:"cacheReadPerM"`
			CacheWritePerM float64 `json:"cacheWritePerM"`
		}
		if !input(w, r, &in) {
			return
		}
		model := strings.TrimSpace(in.Model)
		if model == "" || len(model) > 120 {
			http.Error(w, "올바른 모델 이름을 입력하세요.", http.StatusBadRequest)
			return
		}
		for _, v := range []float64{in.InputPerM, in.OutputPerM, in.CacheReadPerM, in.CacheWritePerM} {
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 10000 {
				http.Error(w, "단가는 0 이상 10,000 이하의 숫자여야 합니다.", http.StatusBadRequest)
				return
			}
		}
		if s.registry == nil || s.registry.db == nil {
			http.Error(w, "저장소를 사용할 수 없습니다.", http.StatusServiceUnavailable)
			return
		}
		now := time.Now().UnixMilli()
		_, err := s.registry.db.ExecContext(r.Context(),
			`INSERT INTO model_pricing(model, input_per_m, output_per_m, cache_read_per_m, cache_write_per_m, updated)
			 VALUES(?,?,?,?,?,?)
			 ON CONFLICT(model) DO UPDATE SET
			   input_per_m=excluded.input_per_m, output_per_m=excluded.output_per_m,
			   cache_read_per_m=excluded.cache_read_per_m, cache_write_per_m=excluded.cache_write_per_m,
			   updated=excluded.updated`,
			model, in.InputPerM, in.OutputPerM, in.CacheReadPerM, in.CacheWritePerM, now,
		)
		if err != nil {
			http.Error(w, "단가표를 저장하지 못했습니다.", http.StatusInternalServerError)
			return
		}
		items, _ := s.loadModelPricing(r.Context())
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
		if _, err := s.registry.db.ExecContext(r.Context(), `DELETE FROM model_pricing WHERE model=?`, model); err != nil {
			http.Error(w, "단가를 삭제하지 못했습니다.", http.StatusInternalServerError)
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
			Scope          string  `json:"scope"`
			DailyUSD       float64 `json:"dailyUsd"`
			MonthlyUSD     float64 `json:"monthlyUsd"`
			WarnPct        int     `json:"warnPct"`
			PauseAutoOnCap *bool   `json:"pauseAutoOnCap"`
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
		_, err := s.registry.db.ExecContext(r.Context(),
			`INSERT INTO usage_budgets(scope, daily_usd, monthly_usd, warn_pct, pause_auto_on_cap, updated)
			 VALUES(?,?,?,?,?,?)
			 ON CONFLICT(scope) DO UPDATE SET
			   daily_usd=excluded.daily_usd, monthly_usd=excluded.monthly_usd,
			   warn_pct=excluded.warn_pct, pause_auto_on_cap=excluded.pause_auto_on_cap,
			   updated=excluded.updated`,
			scope, in.DailyUSD, in.MonthlyUSD, warnPct, pauseInt, now,
		)
		if err != nil {
			http.Error(w, "예산 설정을 저장하지 못했습니다.", http.StatusInternalServerError)
			return
		}
		status, err := s.computeBudgetStatus(r.Context(), scope, time.Now())
		if err != nil {
			http.Error(w, "예산 상태를 계산하지 못했습니다.", http.StatusInternalServerError)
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
