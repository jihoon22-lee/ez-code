package ade

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

type surfacePoint struct {
	Label string   `json:"label"`
	Value *float64 `json:"value" ts:"number"`
}
type surfaceCheck struct {
	Label string `json:"label"`
	Done  *bool  `json:"done" ts:"boolean"`
}
type surfaceSeries struct {
	Label  string     `json:"label"`
	Values []*float64 `json:"values" ts:"number[]"`
}
type surfaceWorkflowStep struct {
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Status string `json:"status,omitempty" ts:"'done' | 'current' | 'running' | 'blocked' | 'pending'"`
}
type surfaceTab struct {
	Label  string         `json:"label"`
	Blocks []surfaceBlock `json:"blocks"`
}
type surfacePlanStep struct {
	Title    string   `json:"title"`
	Detail   string   `json:"detail,omitempty"`
	Files    []string `json:"files,omitempty"`
	Risk     string   `json:"risk,omitempty" ts:"'low' | 'medium' | 'high'"`
	Estimate string   `json:"estimate,omitempty"`
}
type surfaceDecisionOption struct {
	Name   string    `json:"name"`
	Scores []float64 `json:"scores"`
	Pros   []string  `json:"pros,omitempty"`
	Cons   []string  `json:"cons,omitempty"`
}
type surfaceCardAction struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Mode    string `json:"mode,omitempty" ts:"'send' | 'queue' | 'prefill'"`
	Text    string `json:"text,omitempty"`
	Variant string `json:"variant,omitempty" ts:"'primary' | 'secondary' | 'destructive'"`
}
type surfaceBlock struct {
	Labels          []string                `json:"labels,omitempty"`
	Series          []surfaceSeries         `json:"series,omitempty"`
	Unit            string                  `json:"unit,omitempty"`
	Kind            string                  `json:"kind" ts:"'heading' | 'text' | 'markdown' | 'card' | 'status' | 'metric' | 'badge' | 'finding' | 'tool' | 'workflow' | 'mermaid' | 'file' | 'diff' | 'code' | 'progress' | 'comparison' | 'bar' | 'line' | 'pie' | 'series' | 'checklist' | 'tabs' | 'details' | 'grid' | 'slider' | 'choice' | 'toggle' | 'editable_table' | 'plan' | 'decision' | 'actions'"`
	Label           string                  `json:"label"`
	Text            string                  `json:"text,omitempty"`
	Expr            string                  `json:"expr,omitempty"`
	Bind            string                  `json:"bind,omitempty"`
	Min             *float64                `json:"min,omitempty"`
	Max             *float64                `json:"max,omitempty"`
	Step            *float64                `json:"step,omitempty"`
	Options         []string                `json:"options,omitempty"`
	Multiselect     bool                    `json:"multiselect,omitempty"`
	Keys            []string                `json:"keys,omitempty"`
	Criteria        []string                `json:"criteria,omitempty"`
	DecisionOptions []surfaceDecisionOption `json:"decisionOptions,omitempty"`
	PlanSteps       []surfacePlanStep       `json:"planSteps,omitempty"`
	CardActions     []surfaceCardAction     `json:"actions,omitempty"`
	SubmitLabel     string                  `json:"submitLabel,omitempty"`
	Path            string                  `json:"path,omitempty"`
	Line            int                     `json:"line,omitempty"`
	Code            string                  `json:"code,omitempty"`
	Language        string                  `json:"language,omitempty"`
	Tone            string                  `json:"tone,omitempty" ts:"'neutral' | 'good' | 'warn' | 'bad' | 'info'"`
	Severity        string                  `json:"severity,omitempty" ts:"'critical' | 'high' | 'medium' | 'low' | 'info'"`
	Fix             string                  `json:"fix,omitempty"`
	Value           *float64                `json:"value,omitempty"`
	Points          []surfacePoint          `json:"points,omitempty"`
	Items           []surfaceCheck          `json:"items,omitempty"`
	Steps           []surfaceWorkflowStep   `json:"steps,omitempty"`
	Tabs            []surfaceTab            `json:"tabs,omitempty"`
	Blocks          []surfaceBlock          `json:"blocks,omitempty"`
	Open            bool                    `json:"open,omitempty"`
	Columns         int                     `json:"columns,omitempty"`
}

func validSurfaceTone(tone string) bool {
	switch tone {
	case "", "neutral", "good", "warn", "bad", "info":
		return true
	}
	return false
}

func validSurfaceSeverity(sev string) bool {
	switch sev {
	case "", "critical", "high", "medium", "low", "info":
		return true
	}
	return false
}

func validWorkflowStatus(status string) bool {
	switch status {
	case "", "done", "current", "running", "blocked", "pending":
		return true
	}
	return false
}

func validSurfacePath(path string) bool {
	return len(path) <= 1024 && validGitPath(path) && !strings.ContainsAny(path, "\\:") && surfaceText(path, 1024, false)
}

func validSurfaceBind(name string) bool {
	if !surfaceFieldID.MatchString(name) {
		return false
	}
	lower := strings.ToLower(name)
	return lower != "constructor" && lower != "prototype" && lower != "__proto__"
}

func validSurfaceExpr(expr string) bool {
	return expr == "" || surfaceText(expr, 512, false)
}

func validCardAction(a surfaceCardAction) bool {
	if !surfaceFieldID.MatchString(a.ID) || !surfaceLabel(a.Label) || !surfaceText(a.Text, 2048, true) {
		return false
	}
	switch a.Mode {
	case "", "send", "queue", "prefill":
	default:
		return false
	}
	switch a.Variant {
	case "", "primary", "secondary", "destructive":
	default:
		return false
	}
	return true
}

func validSurfaceState(state map[string]any) bool {
	if len(state) > 32 {
		return false
	}
	for k, v := range state {
		if !validSurfaceBind(k) {
			return false
		}
		if !validSurfaceStateValue(v, 0) {
			return false
		}
	}
	return true
}

func validSurfaceStateValue(v any, depth int) bool {
	if depth > 3 {
		return false
	}
	switch x := v.(type) {
	case nil, bool:
		return true
	case float64:
		return !math.IsNaN(x) && !math.IsInf(x, 0)
	case int:
		return true
	case string:
		return surfaceText(x, 1024, true)
	case []any:
		if len(x) > 50 {
			return false
		}
		for _, item := range x {
			if !validSurfaceStateValue(item, depth+1) {
				return false
			}
		}
		return true
	case map[string]any:
		if len(x) > 16 {
			return false
		}
		for k, val := range x {
			if !validSurfaceBind(k) || !validSurfaceStateValue(val, depth+1) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func (b surfaceBlock) valid() bool {
	return b.validDepth(0)
}

func (b surfaceBlock) validDepth(depth int) bool {
	if depth > 2 || !surfaceLabel(b.Label) || !validSurfaceTone(b.Tone) || !validSurfaceExpr(b.Expr) {
		return false
	}
	if b.Line < 0 || b.Line > 1_000_000 {
		return false
	}
	if b.Kind != "finding" && (b.Severity != "" || b.Fix != "") {
		return false
	}
	if b.Kind != "code" && b.Kind != "diff" && (b.Code != "" || b.Language != "") {
		return false
	}
	if b.Kind != "workflow" && b.Steps != nil {
		return false
	}
	if b.Kind != "tabs" && b.Tabs != nil {
		return false
	}
	if b.Kind != "details" && b.Kind != "grid" && (b.Blocks != nil || b.Open || b.Columns != 0) {
		return false
	}
	if b.Kind != "slider" && b.Kind != "choice" && b.Kind != "toggle" && b.Kind != "editable_table" && b.Bind != "" {
		return false
	}
	if b.Kind != "slider" && (b.Min != nil || b.Max != nil || b.Step != nil) {
		return false
	}
	if b.Kind != "choice" && (b.Options != nil || b.Multiselect) {
		return false
	}
	if b.Kind != "editable_table" && b.Keys != nil {
		return false
	}
	if b.Kind != "plan" && b.PlanSteps != nil {
		return false
	}
	if b.Kind != "decision" && (b.Criteria != nil || b.DecisionOptions != nil) {
		return false
	}
	if b.Kind != "actions" && b.CardActions != nil {
		return false
	}
	if b.Kind != "plan" && b.Kind != "decision" && b.SubmitLabel != "" {
		return false
	}
	if b.Kind == "series" {
		if len(b.Series) == 0 || len(b.Series) > 4 || !surfaceLabel(b.Unit) || b.Points != nil || b.Items != nil || b.Path != "" || b.Line != 0 || b.Text != "" || b.Value != nil {
			return false
		}
		if len(b.Labels) == 0 || len(b.Labels) > 24 || slices.ContainsFunc(b.Labels, func(label string) bool { return !surfaceLabel(label) }) {
			return false
		}
		for i, series := range b.Series {
			if !surfaceLabel(series.Label) || len(series.Values) != len(b.Labels) || slices.ContainsFunc(series.Values, func(v *float64) bool { return v == nil || math.IsNaN(*v) || *v < 0 || *v > 1e12 }) {
				return false
			}
			if slices.ContainsFunc(b.Series[:i], func(previous surfaceSeries) bool { return previous.Label == series.Label }) {
				return false
			}
		}
		return true
	}
	if b.Series != nil || b.Labels != nil || (b.Unit != "" && b.Kind != "slider") {
		return false
	}
	switch b.Kind {
	case "heading", "text", "markdown", "card", "status", "metric", "badge", "tool":
		return surfaceText(b.Text, 8192, true) && b.Path == "" && b.Line == 0 && b.Points == nil && b.Items == nil && b.Value == nil
	case "finding":
		if !validSurfaceSeverity(b.Severity) || !surfaceText(b.Text, 4096, true) || !surfaceText(b.Fix, 4096, true) {
			return false
		}
		if b.Path != "" && !validSurfacePath(b.Path) {
			return false
		}
		return b.Points == nil && b.Items == nil && b.Value == nil
	case "workflow":
		if b.Path != "" || b.Line != 0 || b.Points != nil || b.Items != nil || b.Value != nil {
			return false
		}
		if len(b.Steps) > 0 {
			if len(b.Steps) > 24 || !surfaceText(b.Text, 4096, true) {
				return false
			}
			return !slices.ContainsFunc(b.Steps, func(s surfaceWorkflowStep) bool {
				return !surfaceLabel(s.Title) || !surfaceText(s.Detail, 1024, true) || !validWorkflowStatus(s.Status)
			})
		}
		return surfaceText(b.Text, 4096, true)
	case "mermaid":
		return strings.TrimSpace(b.Text) != "" && surfaceText(b.Text, 16384, true) && b.Path == "" && b.Line == 0 && b.Points == nil && b.Items == nil && b.Value == nil
	case "file":
		return validSurfacePath(b.Path) && b.Text == "" && b.Points == nil && b.Items == nil && b.Value == nil
	case "diff", "code":
		if b.Text != "" || b.Points != nil || b.Items != nil || b.Value != nil {
			return false
		}
		if b.Language != "" && !surfaceLabel(b.Language) {
			return false
		}
		if b.Path == "" && strings.TrimSpace(b.Code) == "" {
			return false
		}
		if b.Path != "" && !validSurfacePath(b.Path) {
			return false
		}
		return surfaceText(b.Code, 16384, true)
	case "progress":
		if b.Expr != "" && b.Value == nil {
			return b.Text == "" && b.Path == "" && b.Line == 0 && b.Points == nil && b.Items == nil
		}
		return b.Value != nil && *b.Value >= 0 && *b.Value <= 100 && b.Text == "" && b.Path == "" && b.Line == 0 && b.Points == nil && b.Items == nil
	case "comparison", "bar", "line", "pie":
		return len(b.Points) > 0 && len(b.Points) <= 24 && b.Items == nil && b.Path == "" && b.Line == 0 && b.Text == "" && b.Value == nil &&
			!slices.ContainsFunc(b.Points, func(p surfacePoint) bool {
				return !surfaceLabel(p.Label) || p.Value == nil || math.IsNaN(*p.Value) || *p.Value < 0 || *p.Value > 1e12
			})
	case "checklist":
		return len(b.Items) > 0 && len(b.Items) <= 24 && b.Points == nil && b.Path == "" && b.Line == 0 && b.Text == "" && b.Value == nil &&
			!slices.ContainsFunc(b.Items, func(i surfaceCheck) bool { return !surfaceLabel(i.Label) || i.Done == nil })
	case "slider":
		if !validSurfaceBind(b.Bind) || b.Min == nil || b.Max == nil || math.IsNaN(*b.Min) || math.IsNaN(*b.Max) || *b.Min >= *b.Max {
			return false
		}
		if b.Step != nil && (math.IsNaN(*b.Step) || *b.Step <= 0) {
			return false
		}
		return (b.Unit == "" || surfaceLabel(b.Unit)) && b.Text == "" && b.Path == "" && b.Points == nil && b.Items == nil && b.Value == nil
	case "choice":
		if !validSurfaceBind(b.Bind) || len(b.Options) == 0 || len(b.Options) > 12 {
			return false
		}
		for i, opt := range b.Options {
			if !surfaceLabel(opt) || slices.Contains(b.Options[:i], opt) {
				return false
			}
		}
		return b.Text == "" && b.Path == "" && b.Points == nil && b.Items == nil && b.Value == nil
	case "toggle":
		return validSurfaceBind(b.Bind) && b.Path == "" && b.Points == nil && b.Items == nil && b.Value == nil && surfaceText(b.Text, 240, false)
	case "editable_table":
		if !validSurfaceBind(b.Bind) || len(b.Keys) == 0 || len(b.Keys) > 8 {
			return false
		}
		for i, key := range b.Keys {
			if !validSurfaceBind(key) || slices.Contains(b.Keys[:i], key) {
				return false
			}
		}
		return b.Text == "" && b.Path == "" && b.Points == nil && b.Items == nil && b.Value == nil
	case "plan":
		if len(b.PlanSteps) == 0 || len(b.PlanSteps) > 16 || (b.SubmitLabel != "" && !surfaceLabel(b.SubmitLabel)) {
			return false
		}
		for _, step := range b.PlanSteps {
			if !surfaceLabel(step.Title) || !surfaceText(step.Detail, 1024, true) || !surfaceText(step.Estimate, 64, false) {
				return false
			}
			switch step.Risk {
			case "", "low", "medium", "high":
			default:
				return false
			}
			if len(step.Files) > 12 || slices.ContainsFunc(step.Files, func(p string) bool { return !validSurfacePath(p) }) {
				return false
			}
		}
		return b.Text == "" && b.Path == "" && b.Points == nil && b.Items == nil && b.Value == nil
	case "decision":
		if len(b.Criteria) == 0 || len(b.Criteria) > 8 || len(b.DecisionOptions) < 2 || len(b.DecisionOptions) > 8 || (b.SubmitLabel != "" && !surfaceLabel(b.SubmitLabel)) {
			return false
		}
		if slices.ContainsFunc(b.Criteria, func(c string) bool { return !surfaceLabel(c) }) {
			return false
		}
		for _, opt := range b.DecisionOptions {
			if !surfaceLabel(opt.Name) || len(opt.Scores) != len(b.Criteria) {
				return false
			}
			if slices.ContainsFunc(opt.Scores, func(v float64) bool { return math.IsNaN(v) || v < 1 || v > 5 }) {
				return false
			}
			if len(opt.Pros) > 8 || len(opt.Cons) > 8 ||
				slices.ContainsFunc(opt.Pros, func(s string) bool { return !surfaceLabel(s) }) ||
				slices.ContainsFunc(opt.Cons, func(s string) bool { return !surfaceLabel(s) }) {
				return false
			}
		}
		return b.Text == "" && b.Path == "" && b.Points == nil && b.Items == nil && b.Value == nil
	case "actions":
		if len(b.CardActions) == 0 || len(b.CardActions) > 8 {
			return false
		}
		seen := map[string]bool{}
		for _, act := range b.CardActions {
			if !validCardAction(act) || seen[act.ID] {
				return false
			}
			seen[act.ID] = true
		}
		return b.Text == "" && b.Path == "" && b.Points == nil && b.Items == nil && b.Value == nil
	case "tabs":
		if depth >= 2 || len(b.Tabs) == 0 || len(b.Tabs) > 8 || b.Text != "" || b.Path != "" || b.Line != 0 || b.Points != nil || b.Items != nil || b.Value != nil {
			return false
		}
		return !slices.ContainsFunc(b.Tabs, func(tab surfaceTab) bool {
			if !surfaceLabel(tab.Label) || len(tab.Blocks) == 0 || len(tab.Blocks) > 12 {
				return true
			}
			return slices.ContainsFunc(tab.Blocks, func(child surfaceBlock) bool { return !child.validDepth(depth + 1) })
		})
	case "details":
		if depth >= 2 || len(b.Blocks) == 0 || len(b.Blocks) > 12 || b.Columns != 0 || b.Text != "" || b.Path != "" || b.Line != 0 || b.Points != nil || b.Items != nil || b.Value != nil {
			return false
		}
		return !slices.ContainsFunc(b.Blocks, func(child surfaceBlock) bool { return !child.validDepth(depth + 1) })
	case "grid":
		if depth >= 2 || len(b.Blocks) == 0 || len(b.Blocks) > 12 || b.Open || (b.Columns != 0 && (b.Columns < 1 || b.Columns > 4)) || b.Text != "" || b.Path != "" || b.Line != 0 || b.Points != nil || b.Items != nil || b.Value != nil {
			return false
		}
		return !slices.ContainsFunc(b.Blocks, func(child surfaceBlock) bool { return !child.validDepth(depth + 1) })
	}
	return false
}

func (f surfaceField) validControl() bool {
	switch f.Type {
	case "", "text", "textarea", "checkbox":
		return f.Options == nil && f.Min == nil && f.Max == nil && f.Step == nil
	case "radio", "select", "multiselect":
		if len(f.Options) < 1 || len(f.Options) > 12 || f.Min != nil || f.Max != nil || f.Step != nil {
			return false
		}
		for i, v := range f.Options {
			if !surfaceLabel(v) || slices.Contains(f.Options[:i], v) {
				return false
			}
		}
		return true
	case "slider":
		if f.Options != nil || f.Min == nil || f.Max == nil || math.IsNaN(*f.Min) || math.IsNaN(*f.Max) || *f.Min >= *f.Max {
			return false
		}
		return f.Step == nil || (!math.IsNaN(*f.Step) && *f.Step > 0)
	}
	return false
}
func (f surfaceField) accepts(answer string) bool {
	switch f.Type {
	case "radio", "select":
		return slices.Contains(f.Options, answer)
	case "multiselect":
		if answer == "" {
			return f.Required != nil && !*f.Required
		}
		for _, part := range strings.Split(answer, ",") {
			if !slices.Contains(f.Options, strings.TrimSpace(part)) {
				return false
			}
		}
		return true
	case "checkbox":
		return answer == "true" || answer == "false"
	case "slider":
		if !surfaceText(answer, 64, false) {
			return false
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(answer), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
		if f.Min != nil && v < *f.Min {
			return false
		}
		if f.Max != nil && v > *f.Max {
			return false
		}
		return true
	case "", "text", "textarea":
		if f.Required != nil && *f.Required && strings.TrimSpace(answer) == "" {
			return false
		}
		return surfaceText(answer, 4096, true)
	}
	return false
}
