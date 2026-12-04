package ade

import (
	"math"
	"slices"
	"strings"
)

type surfacePoint struct {
	Label string   `json:"label"`
	Value *float64 `json:"value"`
}
type surfaceCheck struct {
	Label string `json:"label"`
	Done  *bool  `json:"done"`
}
type surfaceSeries struct {
	Label  string     `json:"label"`
	Values []*float64 `json:"values"`
}
type surfaceBlock struct {
	Labels []string        `json:"labels,omitempty"`
	Series []surfaceSeries `json:"series,omitempty"`
	Unit   string          `json:"unit,omitempty"`
	Kind   string          `json:"kind"`
	Label  string          `json:"label"`
	Text   string          `json:"text,omitempty"`
	Path   string          `json:"path,omitempty"`
	Value  *float64        `json:"value,omitempty"`
	Points []surfacePoint  `json:"points,omitempty"`
	Items  []surfaceCheck  `json:"items,omitempty"`
}

func (b surfaceBlock) valid() bool {
	if !surfaceLabel(b.Label) {
		return false
	}
	if b.Kind == "series" {
		if len(b.Series) == 0 || len(b.Series) > 4 || !surfaceLabel(b.Unit) || b.Points != nil || b.Items != nil || b.Path != "" || b.Text != "" || b.Value != nil {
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
	if b.Series != nil || b.Labels != nil || b.Unit != "" {
		return false
	}
	switch b.Kind {
	case "heading", "text", "markdown", "card", "status", "metric", "badge", "finding", "tool", "workflow":
		return surfaceText(b.Text, 4096, true) && b.Path == "" && b.Points == nil && b.Items == nil && b.Value == nil
	case "file", "diff", "code":
		return len(b.Path) <= 1024 && validGitPath(b.Path) && !strings.ContainsAny(b.Path, "\\:") && surfaceText(b.Path, 1024, false) && b.Text == "" && b.Points == nil && b.Items == nil && b.Value == nil
	case "progress":
		return b.Value != nil && *b.Value >= 0 && *b.Value <= 100 && b.Text == "" && b.Path == "" && b.Points == nil && b.Items == nil
	case "comparison", "bar", "line", "pie":
		return len(b.Points) > 0 && len(b.Points) <= 24 && b.Items == nil && b.Path == "" && b.Text == "" && b.Value == nil &&
			!slices.ContainsFunc(b.Points, func(p surfacePoint) bool {
				return !surfaceLabel(p.Label) || p.Value == nil || math.IsNaN(*p.Value) || *p.Value < 0 || *p.Value > 1e12
			})
	case "checklist":
		return len(b.Items) > 0 && len(b.Items) <= 24 && b.Points == nil && b.Path == "" && b.Text == "" && b.Value == nil &&
			!slices.ContainsFunc(b.Items, func(i surfaceCheck) bool { return !surfaceLabel(i.Label) || i.Done == nil })
	}
	return false
}

func (f surfaceField) validControl() bool {
	switch f.Type {
	case "", "text", "checkbox":
		return f.Options == nil
	case "radio", "select":
		if len(f.Options) < 1 || len(f.Options) > 12 {
			return false
		}
		for i, v := range f.Options {
			if !surfaceLabel(v) || slices.Contains(f.Options[:i], v) {
				return false
			}
		}
		return true
	}
	return false
}
func (f surfaceField) accepts(answer string) bool {
	switch f.Type {
	case "radio", "select":
		return slices.Contains(f.Options, answer)
	case "checkbox":
		return answer == "true" || answer == "false"
	case "", "text":
		return surfaceText(answer, 1024, true)
	}
	return false
}
