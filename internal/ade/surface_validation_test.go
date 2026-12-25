package ade

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

// Unsupported attributes must reject the enclosing card as a whole, even
// when a valid sibling of the bad block precedes it in a details section.
func TestSurfaceDoesNotPublishPartialCards(t *testing.T) {
	good := surfaceBlock{Kind: "metric", Label: "대기", Text: "5 ms"}
	renderable := func(b surfaceBlock) bool {
		d := surfaceDocument{Kind: "panel", Title: "진행 상태", Fallback: "요약", Layout: "column", Blocks: []surfaceBlock{
			{Kind: "details", Label: "측정", Blocks: []surfaceBlock{good, b}},
		}}
		return d.valid()
	}
	if !renderable(good) {
		t.Fatal("fixture must pass before changing a block")
	}
	bad := []surfaceBlock{
		{Line: -1}, {Code: "fragment"}, {Language: "go"}, {Steps: []surfaceWorkflowStep{}}, {Tabs: []surfaceTab{}}, {Open: true},
		{Bind: "n"}, {Min: new(1.0)}, {Options: []string{"one"}}, {Multiselect: true}, {Keys: []string{"name"}},
		{PlanSteps: []surfacePlanStep{}}, {Criteria: []string{"one"}}, {CardActions: []surfaceCardAction{}},
		{SubmitLabel: "선택"}, {Unit: "개"}, {Series: []surfaceSeries{}}, {Expr: strings.Repeat("x", 513)},
	}
	for i, b := range bad {
		b.Kind, b.Label = good.Kind, good.Label
		if !b.valid() && !renderable(b) {
			continue
		}
		t.Errorf("unsupported attribute %d was shown", i)
	}
}

func TestSurfaceValidatesWholeChartAndWorkflow(t *testing.T) {
	pts := []*float64{new(0.0), new(1.0)}
	series := surfaceSeries{Label: "표본", Values: pts}
	chart := func(rows ...surfaceSeries) surfaceBlock {
		return surfaceBlock{Kind: "series", Label: "소요", Unit: "ms", Labels: []string{"월", "화"}, Series: rows}
	}
	if !chart(series).valid() {
		t.Fatal("valid series rejected")
	}
	noLabels := chart(series)
	noLabels.Labels = nil
	bad := []surfaceBlock{chart(), noLabels, chart(series, series),
		chart(surfaceSeries{Label: "누락", Values: pts[:1]}),
		chart(surfaceSeries{Label: "미측정", Values: []*float64{new(1.0), nil}}),
		{Kind: "bar", Points: []surfacePoint{{Label: "a", Value: new(math.NaN())}}},
		{Kind: "checklist", Items: []surfaceCheck{{Label: "item"}}},
		{Kind: "workflow", Path: "draft.txt"}, {Kind: "workflow", Steps: make([]surfaceWorkflowStep, 25)},
		{Kind: "code", Text: "other", Code: "line"}, {Kind: "code", Language: " ", Code: "line"}, {Kind: "diff", Path: "/absolute"},
		{Kind: "slider", Bind: "n", Min: new(5.0), Max: new(5.0)}, {Kind: "slider", Bind: "n", Min: new(0.0), Max: new(5.0), Step: new(0.0)},
		{Kind: "choice", Bind: "mode"}, {Kind: "choice", Bind: "mode", Options: []string{"one", "one"}},
		{Kind: "editable_table", Bind: "rows"}, {Kind: "editable_table", Bind: "rows", Keys: []string{"file", "file"}},
		{Kind: "plan"}, {Kind: "plan", PlanSteps: []surfacePlanStep{{Title: " "}}}, {Kind: "plan", PlanSteps: []surfacePlanStep{{Title: "검증", Risk: "unknown"}}},
		{Kind: "plan", PlanSteps: []surfacePlanStep{{Title: "검증", Files: []string{"/absolute"}}}},
		{Kind: "tabs", Tabs: []surfaceTab{{Label: "empty"}}},
		{Kind: "grid", Columns: 2, Blocks: []surfaceBlock{{Kind: "details", Label: "empty"}}},
	}
	for i, b := range bad {
		b.Label = "검사"
		if b.valid() {
			t.Errorf("%s case %d accepted", b.Kind, i)
		}
	}
}

func TestSurfaceDecisionsAndActionsAreUnambiguous(t *testing.T) {
	first := surfaceDecisionOption{Name: "A", Scores: []float64{1, 5}}
	second := surfaceDecisionOption{Name: "B", Scores: []float64{3, 2}}
	decision := func(criteria []string, opts ...surfaceDecisionOption) bool {
		return surfaceBlock{Kind: "decision", Label: "판단", Criteria: criteria, DecisionOptions: opts}.valid()
	}
	criteria := []string{"속도", "품질"}
	if !decision(criteria, first, second) || decision(criteria, first) || decision([]string{"", "품질"}, first, second) {
		t.Fatal("criteria and option count")
	}
	for i, other := range []surfaceDecisionOption{
		{Name: "B", Scores: []float64{3}}, {Name: "B", Scores: []float64{0, 1}}, {Name: "B", Scores: []float64{1, 6}},
		{Name: "B", Scores: []float64{math.NaN(), 1}}, {Name: "B", Scores: second.Scores, Pros: []string{""}},
		{Name: "B", Scores: second.Scores, Cons: []string{""}},
	} {
		if decision(criteria, first, other) {
			t.Errorf("accepted invalid decision %d", i)
		}
	}
	act := surfaceCardAction{ID: "go", Label: "시작", Mode: "queue", Variant: "primary"}
	actions := func(entries ...surfaceCardAction) bool {
		return surfaceBlock{Kind: "actions", Label: "요청", CardActions: entries}.valid()
	}
	if !actions(act) || actions() || actions(act, act) {
		t.Fatal("action IDs must identify a single action")
	}
	for _, b := range []surfaceCardAction{{Label: "이름만"}, {ID: "run", Label: "시작", Mode: "other"}, {ID: "run", Label: "시작", Variant: "other"}} {
		if actions(b) {
			t.Errorf("unsupported action accepted %v", b)
		}
	}
}

func TestSurfaceStateAndControlBounds(t *testing.T) {
	columns := func(count int) obj {
		m := obj{}
		for i := range count {
			m["k"+strconv.Itoa(i)] = i
		}
		return m
	}
	if !validSurfaceState(columns(32)) || !validSurfaceState(obj{"rows": []any{columns(16)}}) {
		t.Fatal("state at limit")
	}
	for _, v := range []obj{columns(33), {"bad name": true}, {"items": []any{columns(17)}}, {"items": make([]any, 51)},
		{"value": math.Inf(1)}, {"value": math.NaN()}, {"value": struct{}{}}, {"rows": []any{obj{"items": []any{obj{"x": 1}}}}}} {
		if validSurfaceState(v) {
			t.Errorf("accepted invalid state, length %d", len(v))
		}
	}
	multi := surfaceField{Type: "multiselect", Required: new(false), Options: []string{"a", "b"}}
	if !multi.validControl() || !multi.accepts("") || !multi.accepts("a, b") || multi.accepts("a, c") {
		t.Fatal("multi choice")
	}
	multi.Options = []string{"a", "a"}
	if multi.validControl() {
		t.Fatal("duplicate choices")
	}
	slider := surfaceField{Type: "slider", Min: new(0.0), Max: new(5.0)}
	if !slider.validControl() || !slider.accepts("0") || !slider.accepts("5") {
		t.Fatal("slider at limit")
	}
	for _, answer := range []string{"-1", "6", "NaN", "Inf", strings.Repeat("1", 65)} {
		if slider.accepts(answer) {
			t.Errorf("accepted slider value %q", answer)
		}
	}
}
