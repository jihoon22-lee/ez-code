package ade

import (
	_ "embed"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
)

// The contract is what ez-code asks of an OpenCode serve process: the
// operations it requests and the events it acts on. It is compared with the
// schema a Provider publishes at /openapi.json, for the pinned binaries in
// tests and, at start, for a Provider whose executable is not a pinned file.

//go:embed native_contract.json
var nativeContractFile []byte

type contractOperation struct {
	Method string   `json:"method"`
	Path   string   `json:"path"` // {} stands for one path segment
	Pins   []string `json:"pins,omitempty"`
}

type contractEvent struct {
	Type string   `json:"type"`
	Pins []string `json:"pins,omitempty"`
}

type nativeContractSpec struct {
	Operations []contractOperation `json:"operations"`
	Events     []contractEvent     `json:"events"`
	// Undeclared events are accepted by the code and named by no pinned schema.
	Undeclared []string `json:"undeclared"`
}

var nativeContract = func() nativeContractSpec {
	var spec nativeContractSpec
	if err := json.Unmarshal(nativeContractFile, &spec); err != nil {
		panic(err)
	}
	return spec
}()

// An entry without pins holds for every pinned version.
func contractHolds(pins []string, pin string) bool {
	return len(pins) == 0 || slices.Contains(pins, pin)
}

func (o contractOperation) name() string { return o.Method + " " + o.Path }

// contractPath replaces every path parameter of a schema path with {}.
func contractPath(path string) string {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			parts[i] = "{}"
		}
	}
	return strings.Join(parts, "/")
}

// contractedRequest reports whether a request ez-code sent is an operation of
// the contract, on any pin. endpoint is the request path without its query.
func contractedRequest(method, endpoint string) bool {
	parts := strings.Split(endpoint, "/")
	for _, o := range nativeContract.Operations {
		if o.Method != method {
			continue
		}
		want := strings.Split(o.Path, "/")
		if len(want) != len(parts) {
			continue
		}
		match := true
		for i := range want {
			if want[i] != parts[i] && (want[i] != "{}" || parts[i] == "") {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// nativeSchema is the part of a Provider's OpenAPI document the contract
// reads: its operations, and the event names /api/event lets a client
// subscribe to (every pinned version declares its events there; 2.2.5
// declares them nowhere else).
type nativeSchema struct {
	Operations []string `json:"operations"`
	Events     []string `json:"events"`
}

func parseNativeSchema(raw []byte) (nativeSchema, error) {
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nativeSchema{}, err
	}
	if len(doc.Paths) == 0 {
		return nativeSchema{}, errors.New("the document has no paths")
	}
	var schema nativeSchema
	for path, item := range doc.Paths {
		for method := range item {
			switch method {
			case "get", "post", "put", "patch", "delete":
				schema.Operations = append(schema.Operations, strings.ToUpper(method)+" "+contractPath(path))
			}
		}
	}
	var subscribe struct {
		Parameters any `json:"parameters"`
	}
	if raw := doc.Paths["/api/event"]["get"]; raw != nil {
		_ = json.Unmarshal(raw, &subscribe)
	}
	seen := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for _, name := range rows(v["enum"]) {
				if name := str(name); strings.Contains(name, ".") && !seen[name] {
					seen[name] = true
					schema.Events = append(schema.Events, name)
				}
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(subscribe.Parameters)
	slices.Sort(schema.Operations)
	slices.Sort(schema.Events)
	return schema, nil
}

// missing lists what the contract needs of the pinned version pin and the
// schema does not have, operations first.
func (c nativeContractSpec) missing(schema nativeSchema, pin string) []string {
	var missing []string
	for _, o := range c.Operations {
		if contractHolds(o.Pins, pin) && !slices.Contains(schema.Operations, o.name()) {
			missing = append(missing, o.name())
		}
	}
	for _, e := range c.Events {
		if contractHolds(e.Pins, pin) && !slices.Contains(schema.Events, e.Type) {
			missing = append(missing, "event "+e.Type)
		}
	}
	return missing
}

// uncontractedRequests remembers the requests a Provider was sent that the
// contract does not name, so a path added to the code without an entry shows
// up in every suite that drives a real binary. Entries are few by design; the
// cap only bounds a mistake.
type uncontractedRequests struct {
	mu   sync.Mutex
	seen []string
}

func (u *uncontractedRequests) note(method, endpoint string) {
	if u == nil || contractedRequest(method, endpoint) {
		return
	}
	name := method + " " + endpoint
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.seen) < 32 && !slices.Contains(u.seen, name) {
		u.seen = append(u.seen, name)
	}
}

func (u *uncontractedRequests) list() []string {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.seen)
}
