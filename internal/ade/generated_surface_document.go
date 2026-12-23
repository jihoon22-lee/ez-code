package ade

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	surfaceCatalogID   = "urn:ez-code:a2ui:catalog:v1"
	surfaceNativeLimit = 64 << 10
	surfaceAnswerLimit = 16 << 10
	surfaceJSONDepth   = 16
)

var (
	errSurfaceDocument = errors.New("invalid generated surface document")
	surfaceFieldID     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,63}$`)
)

type surfaceSection struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

type surfaceField struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Type     string   `json:"type,omitempty"`
	Options  []string `json:"options,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	Step     *float64 `json:"step,omitempty"`
	Required *bool    `json:"required,omitempty"`
}

type surfaceDocument struct {
	Kind     string              `json:"kind" ts:"'panel' | 'table' | 'review' | 'form'"`
	Layout   string              `json:"layout,omitempty" ts:"'row' | 'column' | 'grid'"`
	Blocks   []surfaceBlock      `json:"blocks,omitempty"`
	State    map[string]any      `json:"state,omitempty"`
	Actions  []surfaceCardAction `json:"actions,omitempty"`
	Title    string              `json:"title"`
	Columns  []string            `json:"columns,omitempty"`
	Rows     [][]string          `json:"rows,omitempty"`
	Sections []surfaceSection    `json:"sections,omitempty"`
	Fields   []surfaceField      `json:"fields,omitempty"`
	Fallback string              `json:"fallback"`
}

// nativeSurfaceRequest is what the tool sends for one ez_surface call. Scope,
// Slot and Actions are left out for a session's surface, as releases before
// v0.9.1 sent it. Where a surface goes comes from the calling session alone:
// a request that names a Project or a Workspace is not one of these.
type nativeSurfaceRequest struct {
	Session   string          `json:"session"`
	Message   string          `json:"message"`
	Call      string          `json:"call,omitempty"`
	Directory string          `json:"directory,omitempty"`
	Scope     string          `json:"scope,omitempty"`
	Slot      string          `json:"slot,omitempty"`
	Actions   []surfaceAction `json:"actions,omitempty"`
	Document  surfaceDocument `json:"document"`
}

// nativeSurfaceRemoval is what the tool sends for one ez_surface_remove call.
type nativeSurfaceRemoval struct {
	Session   string `json:"session"`
	Message   string `json:"message"`
	Call      string `json:"call,omitempty"`
	Directory string `json:"directory,omitempty"`
	Scope     string `json:"scope"`
	Slot      string `json:"slot"`
}

// surfaceAction is a button of a Workspace's or a Project's surface. Pressed,
// it queues a prompt for the session that wrote the surface.
type surfaceAction struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type surfaceAnswer struct {
	Action  string            `json:"action"`
	Version string            `json:"version"`
	Values  map[string]string `json:"values"`
}

func surfaceText(value string, limit int, multiline bool) bool {
	return len(value) <= limit && utf8.ValidString(value) && strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && !(multiline && (r == '\n' || r == '\r' || r == '\t'))
	}) == -1
}

func surfaceLabel(value string) bool {
	return strings.TrimSpace(value) != "" && surfaceText(value, 240, false)
}

func (doc surfaceDocument) validHeader() bool {
	return surfaceLabel(doc.Title) && strings.TrimSpace(doc.Fallback) != "" && surfaceText(doc.Fallback, 8192, true)
}

func (doc surfaceDocument) valid() bool {
	if !doc.validHeader() || (doc.Kind != "panel" && (doc.Layout != "" || doc.Blocks != nil || doc.State != nil)) {
		return false
	}
	if len(doc.Actions) > 8 {
		return false
	}
	actionIDs := map[string]bool{}
	for _, a := range doc.Actions {
		if !validCardAction(a) || actionIDs[a.ID] {
			return false
		}
		actionIDs[a.ID] = true
	}
	switch doc.Kind {
	case "panel":
		return doc.Columns == nil && doc.Rows == nil && doc.Sections == nil && doc.Fields == nil &&
			(doc.Layout == "" || doc.Layout == "row" || doc.Layout == "column" || doc.Layout == "grid") &&
			validSurfaceState(doc.State) &&
			len(doc.Blocks) > 0 && len(doc.Blocks) <= 24 &&
			!slices.ContainsFunc(doc.Blocks, func(block surfaceBlock) bool { return !block.valid() })
	case "table":
		if len(doc.Columns) == 0 || len(doc.Columns) > 12 || len(doc.Rows) == 0 || len(doc.Rows) > 80 || doc.Sections != nil || doc.Fields != nil {
			return false
		}
		for _, label := range doc.Columns {
			if !surfaceLabel(label) {
				return false
			}
		}
		for _, row := range doc.Rows {
			if len(row) != len(doc.Columns) {
				return false
			}
			for _, cell := range row {
				if !surfaceText(cell, 1024, true) {
					return false
				}
			}
		}
		return true
	case "review":
		if len(doc.Sections) == 0 || len(doc.Sections) > 16 || doc.Columns != nil || doc.Rows != nil || doc.Fields != nil {
			return false
		}
		for _, section := range doc.Sections {
			if !surfaceLabel(section.Title) || strings.TrimSpace(section.Text) == "" || !surfaceText(section.Text, 8192, true) {
				return false
			}
		}
		return true
	case "form":
		if len(doc.Fields) == 0 || len(doc.Fields) > 16 || doc.Columns != nil || doc.Rows != nil || doc.Sections != nil {
			return false
		}
		fields := map[string]bool{}
		for _, field := range doc.Fields {
			canonical := strings.ToLower(field.ID)
			if !surfaceFieldID.MatchString(field.ID) || canonical == "constructor" || canonical == "prototype" ||
				!field.validControl() || !surfaceLabel(field.Label) || fields[canonical] {
				return false
			}
			fields[canonical] = true
		}
		return true
	default:
		return false
	}
}

func (doc surfaceDocument) validAnswer(values map[string]string) bool {
	if doc.Kind != "form" || len(doc.Fields) != len(values) {
		return false
	}
	for _, field := range doc.Fields {
		answer, ok := values[field.ID]
		if !ok || !field.accepts(answer) {
			return false
		}
	}
	return true
}

func readSurfaceJSON(w http.ResponseWriter, r *http.Request, limit int64, out any) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		return err
	}
	if !utf8.Valid(raw) {
		return errSurfaceDocument
	}
	tokens := json.NewDecoder(bytes.NewReader(raw))
	tokens.UseNumber()
	if err := inspectSurfaceJSON(tokens, 1); err != nil {
		return errSurfaceDocument
	}
	if _, err := tokens.Token(); err != io.EOF {
		return errSurfaceDocument
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return errSurfaceDocument
	}
	return nil
}

func inspectSurfaceJSON(decoder *json.Decoder, depth int) error {
	if depth > surfaceJSONDepth {
		return errSurfaceDocument
	}
	token, err := decoder.Token()
	if err != nil || token == nil {
		return errSurfaceDocument
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	keys := map[string]bool{}
	for decoder.More() {
		if delim == '{' {
			raw, err := decoder.Token()
			key, ok := raw.(string)
			// Go's typed decoding accepts case-insensitive property names.
			// Detect repeated aliases before decoding into a single field.
			canonical := strings.ToLower(key)
			if err != nil || !ok || keys[canonical] {
				return errSurfaceDocument
			}
			keys[canonical] = true
		}
		if err := inspectSurfaceJSON(decoder, depth+1); err != nil {
			return err
		}
	}
	_, err = decoder.Token()
	return err
}

func surfaceLiteral(id, variant, value string) obj {
	// A2UI's default Text body variant interprets Markdown. These variants
	// render plain text and cannot fetch resources from model-created text.
	return obj{"id": id, "component": "Text", "variant": variant, "text": value}
}

func surfaceBinding(path string) obj {
	return obj{"@path": path}
}

func surfaceEnvelope(id, operation string, payload obj) obj {
	payload["surfaceId"] = id
	return obj{"version": "1.0", operation: payload}
}

func generatedSurfaceMessages(id string, doc surfaceDocument, pending bool, actions ...surfaceAction) []obj {
	components := []obj{surfaceLiteral("title", "h2", doc.Title)}
	children := []string{"title"}
	var updates []obj
	switch doc.Kind {
	case "panel":
		childIDs := make([]string, len(doc.Blocks))
		axis := "Column"
		if doc.Layout == "row" || doc.Layout == "grid" {
			axis = "Row"
		}
		for i := range doc.Blocks {
			childIDs[i] = "block_" + strconv.Itoa(i)
		}
		children = append(children, "layout")
		components = append(components, obj{"id": "layout", "component": axis, "children": childIDs})
		for i, child := range childIDs {
			components = append(components, obj{"id": child, "component": "EzDisplay", "block": surfaceBinding("/blocks/" + strconv.Itoa(i))})
		}
		updates = append(updates, surfaceEnvelope(id, "updateDataModel", obj{"path": "/blocks", "value": doc.Blocks}))
	case "table":
		components = append(components, obj{"id": "table", "component": "EzTable",
			"columns": surfaceBinding("/table/columns"), "rows": surfaceBinding("/table/rows"),
		})
		children = append(children, "table")
		updates = append(updates, surfaceEnvelope(id, "updateDataModel", obj{
			"path": "/table", "value": obj{"columns": doc.Columns, "rows": doc.Rows},
		}))
	case "review":
		for i, section := range doc.Sections {
			title, body := "section_title_"+strconv.Itoa(i), "section_text_"+strconv.Itoa(i)
			components = append(components, surfaceLiteral(title, "h3", section.Title), surfaceLiteral(body, "caption", section.Text))
			children = append(children, title, body)
		}
	case "form":
		if pending {
			values, context := obj{}, obj{}
			for i, field := range doc.Fields {
				id := "field_" + strconv.Itoa(i)
				value := surfaceBinding("/values/" + field.ID)
				component := obj{"id": id, "component": "TextField", "label": field.Label, "value": value}
				if field.Type != "" && field.Type != "text" {
					component["component"] = "EzChoice"
					component["field"] = field.ID
					component["type"] = field.Type
					options := field.Options
					if options == nil {
						options = []string{}
					}
					component["options"] = options
				}
				components = append(components, component)
				children = append(children, id)
				values[field.ID], context[field.ID] = "", value
				if field.Type == "checkbox" {
					values[field.ID] = "false"
				}
			}
			components = append(components, surfaceLiteral("submit_label", "caption", "보내기"),
				obj{"id": "submit", "component": "Button", "child": "submit_label",
					"action": obj{"event": obj{"name": "submit", "context": context}},
				},
			)
			children = append(children, "submit")
			updates = append(updates, surfaceEnvelope(id, "updateDataModel", obj{"path": "/values", "value": values}))
		}
	}
	if doc.Kind == "form" && !pending {
		components = append(components, surfaceLiteral("fallback", "caption", doc.Fallback))
		children = append(children, "fallback")
	}
	for i, action := range actions {
		label, button := "action_label_"+strconv.Itoa(i), "action_"+strconv.Itoa(i)
		components = append(components, surfaceLiteral(label, "caption", action.Label),
			obj{"id": button, "component": "Button", "child": label, "action": obj{"event": obj{"name": action.ID}}})
		children = append(children, button)
	}
	root := obj{"id": "root", "component": "Column", "children": children}
	messages := []obj{
		surfaceEnvelope(id, "createSurface", obj{"catalogId": surfaceCatalogID}),
		surfaceEnvelope(id, "updateComponents", obj{"components": append([]obj{root}, components...)}),
	}
	return append(messages, updates...)
}
