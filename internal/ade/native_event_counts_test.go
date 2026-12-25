package ade

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// What an event carries besides its type: none of it may be kept.
const (
	countedText    = "TEXT-SENTINEL please refactor the billing module"
	countedSession = "ses_SENTINEL42"
	countedPath    = "/home/sentinel/project"
)

func countedEvent(typ any) obj {
	return obj{"type": typ, "id": "evt_SENTINEL", "location": obj{"directory": countedPath},
		"data": obj{"sessionID": countedSession, "delta": countedText, "info": obj{"title": countedText}}}
}

// Names that are not shaped like an event type: a path, an ID, text, an
// over-long name and the like are counted without being kept.
var unshapedTypes = []any{nil, 42.0, "", countedPath, countedSession, countedText, "Session.Created", "session text",
	"session..created", ".session", "session.", "1session", "session.-created", "세션.생성", strings.Repeat("a", maxNativeEventTypeName+1),
	"session.created/" + countedSession, "session.created\n"}

type countedType struct {
	Type, Handling     string
	Count, First, Last int64
}

type countedProvider struct {
	Provider                      string
	Total                         int64
	Types                         []countedType
	Untyped, Overflow, Unparsable int64
}

func decodeCounts(t *testing.T, view any) []countedProvider {
	t.Helper()
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{countedText, countedSession, countedPath, "SENTINEL", "evt_"} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("the counts hold %q: %s", secret, raw)
		}
	}
	var out []countedProvider
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNativeEventCountsKeepTypeNamesAndTimesOnly(t *testing.T) {
	var c nativeEventCounts
	at := time.UnixMilli(1_796_900_000_000)
	ms := at.UnixMilli()
	c.note("p1", countedEvent("session.text.delta"), at)
	c.note("p1", countedEvent("env_secret.updated"), at.Add(time.Second))
	c.note("p1", countedEvent("session.text.delta"), at.Add(2*time.Second))
	c.note("p1", countedEvent("question.asked"), at.Add(3*time.Second))
	for _, typ := range unshapedTypes {
		c.note("p1", countedEvent(typ), at)
	}
	c.noteUnparsable("p1")
	c.noteUnparsable("p1")
	c.note("p2", countedEvent("session.created"), at)
	got := decodeCounts(t, c.view([]string{"p1", "quiet"}))
	want := []countedProvider{
		{Provider: "p1", Total: int64(6 + len(unshapedTypes)), Untyped: int64(len(unshapedTypes)), Unparsable: 2, Types: []countedType{
			{"env_secret.updated", "declared", 1, ms + 1000, ms + 1000},
			{"question.asked", "unknown", 1, ms + 3000, ms + 3000},
			{"session.text.delta", "handled", 2, ms, ms + 2000},
		}},
		{Provider: "quiet", Types: []countedType{}},
	}
	if !slices.EqualFunc(got, want, func(a, b countedProvider) bool {
		return a.Provider == b.Provider && a.Total == b.Total && a.Untyped == b.Untyped && a.Overflow == b.Overflow &&
			a.Unparsable == b.Unparsable && slices.Equal(a.Types, b.Types)
	}) {
		t.Fatalf("counts %+v\nwant %+v", got, want)
	}
	c.forget("p1")
	if got := decodeCounts(t, c.view([]string{"p1"})); got[0].Total != 0 || len(got[0].Types) != 0 {
		t.Fatalf("a removed Provider's counts stayed: %+v", got)
	}
}

func TestNativeEventCountsNameAtMostTheLimitOfTypes(t *testing.T) {
	var c nativeEventCounts
	at := time.Now()
	for i := range maxNativeEventTypes {
		c.note("p1", obj{"type": fmt.Sprintf("flood.n%d", i)}, at)
	}
	c.note("p1", obj{"type": "flood.extra"}, at)
	c.note("p1", obj{"type": "flood.extra"}, at)
	c.note("p1", obj{"type": "flood.n0"}, at)
	got := decodeCounts(t, c.view([]string{"p1"}))[0]
	if len(got.Types) != maxNativeEventTypes || got.Overflow != 2 || got.Total != maxNativeEventTypes+3 {
		t.Fatalf("%d types, overflow %d, total %d", len(got.Types), got.Overflow, got.Total)
	}
	if i := slices.IndexFunc(got.Types, func(c countedType) bool { return c.Type == "flood.n0" }); i < 0 || got.Types[i].Count != 2 {
		t.Fatal("a type counted by name stopped being counted once the limit was reached")
	}
}

// Every type a pinned schema declares is shaped like one, so none of them is
// counted without its name; and each is either handled or declared.
func TestEveryPinnedEventTypeIsCountedByName(t *testing.T) {
	for _, version := range pinnedVersions() {
		for _, typ := range loadSchemaSummary(t, version).Events {
			if !nativeEventTypeName(typ) {
				t.Errorf("%s declares %q, which is not counted by name", version, typ)
			}
			if nativeEventHandling(typ) == "unknown" {
				t.Errorf("%s declares %q, which the Daemon calls unknown", version, typ)
			}
		}
	}
	for _, typ := range append([]string{"session.updated", "message.part.updated", "question.asked"}, "") {
		if nativeEventHandling(typ) != "unknown" {
			t.Errorf("%q is not unknown", typ)
		}
	}
}

// The contract's declared list is the rest of what the pinned schemas
// declare: every event a pinned schema declares is either acted on or declared.
func TestDeclaredEventsAreTheRestOfThePinnedSchemas(t *testing.T) {
	handled := map[string]bool{}
	for _, e := range nativeContract.Events {
		handled[e.Type] = true
	}
	rest := map[string]bool{}
	for _, version := range pinnedVersions() {
		for _, typ := range loadSchemaSummary(t, version).Events {
			if !handled[typ] {
				rest[typ] = true
			}
		}
	}
	if want := slices.Sorted(maps.Keys(rest)); !slices.Equal(nativeContract.Declared, want) {
		t.Fatalf("declared %v\nwant %v", nativeContract.Declared, want)
	}
}

// Every pinned binary defines two events for its event stream itself, which
// no pinned schema declares: server.connected, which opens every stream
// (scripts/test-stack prints it as outside the schema summary of each
// version), and global.disposed beside it (scripts/native-contract-test.py
// finds both in each official binary). The Daemon knows them and lets them
// pass, so the diagnostics do not call them unknown.
func TestTheStreamsOwnEventsAreKnown(t *testing.T) {
	for _, name := range []string{"server.connected", "global.disposed"} {
		if got := nativeEventHandling(name); got != "declared" {
			t.Errorf("%s is %q, want declared", name, got)
		}
	}
	// The contract's stream list holds only what nothing else names.
	named := map[string]bool{}
	for _, name := range nativeContract.Declared {
		named[name] = true
	}
	for _, e := range nativeContract.Events {
		named[e.Type] = true
	}
	for _, version := range pinnedVersions() {
		for _, typ := range loadSchemaSummary(t, version).Events {
			named[typ] = true
		}
	}
	for _, name := range nativeContract.Stream {
		if named[name] {
			t.Errorf("stream lists %q, which a pinned schema or the contract already names", name)
		}
		if !nativeEventTypeName(name) {
			t.Errorf("stream lists %q, which is not counted by name", name)
		}
	}
}

// Frames of a Provider's event stream that are no JSON object: counted as
// unparsable, without anything they carry.
var unparsableFrames = []string{"{" + countedText, "null", `["` + countedSession + `"]`, `"` + countedPath + `"`, ""}

// The stream hands on each frame whose data is a JSON object, also one split
// over data lines, and reports each frame with data that is not one; a
// comment or a frame without data is neither.
func TestTheEventStreamReportsFramesItCannotRead(t *testing.T) {
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept-Encoding"); got != "identity" {
			t.Errorf("event stream wanted %q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"session.created\"}\n\n")
		for _, frame := range unparsableFrames {
			fmt.Fprintf(w, "data: %s\n\n", frame)
		}
		fmt.Fprint(w, ": keep-alive\n\nevent: ping\nid: 7\n\ndata: {\"type\":\ndata: \"session.text.delta\"}\n\n")
	}))
	defer native.Close()
	p := &Provider{Config: Config{ID: "p1", Protocol: "v2"}, address: native.URL, client: native.Client()}
	var types []string
	unparsable := 0
	if err := p.subscribe(t.Context(), func() {}, func(e obj) { types = append(types, str(e["type"])) }, func() { unparsable++ }); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(types, []string{"session.created", "session.text.delta"}) || unparsable != len(unparsableFrames) {
		t.Fatalf("events %v, %d unparsable of %d", types, unparsable, len(unparsableFrames))
	}
}

// The counts come from the events a Provider's stream really brings, and
// GET /api/diagnostics shows them for each registered Provider with when
// the Daemon started counting, without anything an event carries.
func TestDiagnosticsCountTheNativeEventsOfEachProvider(t *testing.T) {
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	s := newState()
	s.startedAt = time.Now().UnixMilli()
	p := &Provider{Config: Config{ID: "p1", Protocol: "v2"}}
	quiet := &Provider{Config: Config{ID: "p0", Protocol: "v2"}}
	s.providers[p.ID], s.providers[quiet.ID] = p, quiet
	s.controls = map[string]*providerControl{p.ID: {config: p.Config, lifecycle: "running"}, quiet.ID: {config: quiet.Config, lifecycle: "stopped"}}
	sent := []any{"session.created", "session.text.delta", "session.text.delta", "env_secret.updated", "question.asked"}
	sent = append(sent, unshapedTypes...)
	native := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/event":
			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			for _, typ := range sent {
				raw, _ := json.Marshal(countedEvent(typ))
				fmt.Fprintf(w, "data: %s\n\n", raw)
			}
			for _, frame := range unparsableFrames {
				fmt.Fprintf(w, "data: %s\n\n", frame)
			}
			// Neither a comment nor a frame without data is an event.
			fmt.Fprint(w, ": keep-alive\n\nevent: ping\n\n")
			flusher.Flush()
			<-r.Context().Done()
		case "/api/session/active":
			writeJSON(w, obj{"data": obj{}})
		default:
			writeJSON(w, obj{"data": []obj{}})
		}
	}))
	defer native.Close()
	p.address, p.client = native.URL, native.Client()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go s.monitor(ctx, p)
	deadline := time.Now().Add(5 * time.Second)
	frames := int64(len(sent) + len(unparsableFrames))
	for decodeCounts(t, s.eventCounts.view([]string{p.ID}))[0].Total < frames {
		if time.Now().After(deadline) {
			t.Fatalf("counted %+v of %d frames", decodeCounts(t, s.eventCounts.view([]string{p.ID})), frames)
		}
		time.Sleep(10 * time.Millisecond)
	}

	w := httptest.NewRecorder()
	s.diagnostics(w, httptest.NewRequest("GET", "/api/diagnostics", nil))
	body := w.Body.String()
	var out struct {
		NativeEvents struct {
			Since     int64             `json:"since"`
			Providers []json.RawMessage `json:"providers"`
		} `json:"nativeEvents"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if out.NativeEvents.Since != s.startedAt || len(out.NativeEvents.Providers) != 2 {
		t.Fatalf("nativeEvents %s", body)
	}
	got := decodeCounts(t, out.NativeEvents.Providers)
	if got[0].Provider != "p0" || got[0].Total != 0 || got[1].Provider != "p1" || got[1].Total != frames ||
		got[1].Untyped != int64(len(unshapedTypes)) || got[1].Unparsable != int64(len(unparsableFrames)) {
		t.Fatalf("providers %+v", got)
	}
	handling := map[string]string{}
	for _, c := range got[1].Types {
		handling[c.Type] = fmt.Sprint(c.Handling, " ", c.Count)
	}
	if !maps.Equal(handling, map[string]string{"session.created": "handled 1", "session.text.delta": "handled 2", "env_secret.updated": "declared 1", "question.asked": "unknown 1"}) {
		t.Fatalf("types %v", handling)
	}
	for _, secret := range []string{countedText, countedSession, countedPath, "SENTINEL"} {
		if strings.Contains(body, secret) {
			t.Fatalf("GET /api/diagnostics holds %q", secret)
		}
	}
}

// A Provider registered again under the same ID starts from no counts.
func TestRemovingAProviderDropsItsEventCounts(t *testing.T) {
	t.Setenv("EZ_CODE_INSTANCE_ROOT", t.TempDir())
	s := newState()
	c := Config{ID: "p1", Protocol: "v2", Version: "2.4.3", Profile: t.TempDir()}
	if err := writeProvidersJSON([]Config{c}); err != nil {
		t.Fatal(err)
	}
	s.providers[c.ID] = inactiveProvider(c)
	s.controls = map[string]*providerControl{c.ID: {config: c, lifecycle: "stopped"}}
	s.eventCounts.note(c.ID, obj{"type": "session.created"}, time.Now())
	mux := http.NewServeMux()
	s.providerCRUDRoutes(mux, t.Context(), "", "")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("DELETE", "/api/providers/p1", nil))
	if w.Code != http.StatusNoContent {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := decodeCounts(t, s.eventCounts.view([]string{c.ID})); got[0].Total != 0 {
		t.Fatalf("counts after the removal: %+v", got)
	}
}

func TestDaemonAnnouncesNativeEventCounts(t *testing.T) {
	if !slices.Contains(daemonFeatures, "native-event-counts-v1") {
		t.Fatal("native-event-counts-v1 is not announced")
	}
	// The diagnostics screen shows the counts only when the Daemon has them;
	// a Gateway needs nothing new of its Daemon.
	if slices.Contains(gatewayFeatures, "native-event-counts-v1") {
		t.Fatal("the Gateway requires native-event-counts-v1 of its Daemon")
	}
}
