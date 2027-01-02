package ade

// The web's wire types come from the Go structs: reflect gives the shape as
// encoding/json writes it, the sources give the comments and the constants of
// named string types. TestWebTypes holds web/src/lib/wire.gen.ts to them.

import (
	"cmp"
	"encoding"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ez-code/internal/ade/testdata/webtypes"
	"ez-code/internal/commands"
	"ez-code/internal/compat"
	"ez-code/internal/forge"
	"ez-code/internal/progress"
	"ez-code/internal/tasks"
)

var updateWebTypes = flag.Bool("update-web-types", false, "write web/src/lib/wire.gen.ts")

type webType struct {
	name string
	typ  reflect.Type
}

func exported[T any](name string) webType { return webType{name, reflect.TypeFor[T]()} }

// webTypes are the exported types, in the order of the file. A struct that is
// not listed is written inline where it is used.
var webTypes = []webType{
	exported[Workspace]("Workspace"),
	exported[Project]("Project"),
	exported[Health]("ProviderHealth"),
	exported[providerCapabilities]("ProviderCapabilities"),
	exported[providerDistribution]("ProviderDistribution"),
	exported[compat.FeatureStatus]("ProviderFeatureStatus"),
	exported[compat.Report]("ProviderCompatibility"),
	exported[agentMedia]("AgentFileSupport"),
	exported[nativeModelSpeed]("ModelSpeed"),
	exported[providerView]("Provider"),
	exported[Attention]("SessionAttention"),
	exported[SessionRetry]("SessionRetry"),
	exported[SessionCompaction]("SessionCompaction"),
	exported[Session]("Session"),
	exported[toolLocation]("ToolLocation"),
	exported[conversationPart]("ConversationPart"),
	exported[messageUsage]("MessageUsage"),
	exported[messageTiming]("MessageTiming"),
	exported[historyMessage]("Message"),
	exported[projectGrantTarget]("ProjectGrantTarget"),
	exported[projectGrant]("ProjectGrant"),
	exported[boundaryGrantView]("BoundaryGrant"),
	exported[boundaryCheck]("BoundaryCheck"),
	exported[projectAccessItem]("ProjectAccessItem"),
	exported[projectAccessView]("ProjectAccess"),
	exported[projectAutoView]("ProjectAuto"),
	exported[savedGrant]("SavedGrant"),
	exported[savedAnswer]("SavedAnswer"),
	exported[savedAnswers]("SavedAnswers"),
	exported[removalBlock]("RemovalBlock"),
	exported[removalClear]("RemovalClear"),
	exported[projectRemoval]("ProjectRemoval"),
	exported[gitHookView]("GitHooks"),
	exported[hookRunView]("HookRun"),
	exported[hookRunAnswer]("HookRunAnswer"),
	exported[attentionCall]("AttentionCall"),
	exported[inboxEntry]("AttentionItem"),
	exported[autoAnswer]("AutoAnswer"),
	exported[queueItem]("QueueItem"),
	exported[progress.State]("ProgressState"),
	exported[progress.Tool]("ProgressTool"),
	exported[progress.Plan]("ProgressPlan"),
	exported[progress.Item]("ProgressItem"),
	exported[progress.Agents]("ProgressAgents"),
	exported[progress.Agent]("ProgressAgent"),
	exported[progress.Ask]("ProgressAsk"),
	exported[progress.Wait]("ProgressWait"),
	exported[progress.Note]("ProgressNote"),
	exported[progress.Summary]("ProgressSummary"),
	exported[progressEvent]("ProgressEvent"),
	exported[progressView]("ProgressDetail"),
	exported[tasks.Row]("TaskRow"),
	exported[tasks.Task]("Task"),
	exported[tasks.Criterion]("TaskCriterion"),
	exported[tasks.Link]("TaskLink"),
	exported[tasks.Entry]("TaskEntry"),
	exported[tasks.Draft]("TaskDraft"),
	exported[tasks.Change]("TaskChange"),
	exported[tasks.Mark]("TaskMark"),
	exported[tasks.Move]("TaskMove"),
	exported[tasks.NoteRow]("NoteRow"),
	exported[tasks.Note]("Note"),
	exported[tasks.NoteDraft]("NoteDraft"),
	exported[tasks.NoteChange]("NoteChange"),
	exported[projectWork]("ProjectWork"),
	exported[workHit]("WorkHit"),
	exported[taskAssignment]("TaskAssignment"),
	exported[assignedTask]("AssignedTask"),
	exported[handoffAnswer]("HandoffAnswer"),
	exported[sessionResume]("SessionResume"),
	exported[taskReview]("TaskReviewRequest"),
	exported[tasks.Named]("TaskName"),
	exported[commands.Command]("ProjectCommand"),
	exported[commands.Run]("CommandRun"),
	exported[projectCommands]("ProjectCommands"),
	exported[commandOutput]("CommandOutput"),
	exported[workspaceFlow]("WorkspaceFlow"),
	exported[flowNumbers]("FlowNumbers"),
	exported[flowCheck]("FlowCheck"),
	exported[flowRetry]("FlowRetry"),
	exported[baseChange]("BaseChange"),
	exported[flowChanges]("FlowChanges"),
	exported[projectWorktree]("ProjectWorktree"),
	exported[forge.Check]("PullCheck"),
	exported[forge.Pull]("PullRequest"),
	exported[repositoryView]("PullRepository"),
	exported[pullView]("PullView"),
	exported[pullUpdate]("PullUpdate"),
	exported[pullDraft]("PullDraft"),
	exported[pullMerge]("PullMerge"),
	exported[checkFailure]("CheckFailure"),
	exported[scheduleRepeat]("ScheduleRepeat"),
	exported[scheduleStatus]("ScheduleStatus"),
	exported[scheduleNotice]("ScheduleNotice"),
	exported[schedule]("Schedule"),
	exported[agentPreset]("AgentPreset"),
	exported[scheduleList]("ScheduleList"),
	exported[scheduledDay]("ScheduledDay"),
	exported[scheduleCalendar]("ScheduleCalendar"),
	exported[importCandidate]("ImportCandidate"),
	exported[generatedSurface]("GeneratedSurfaceEntry"),
	exported[surfaceDocument]("SurfaceDocument"),
	exported[surfaceBlock]("SurfaceBlock"),
	exported[surfaceTab]("SurfaceTab"),
	exported[surfaceWorkflowStep]("SurfaceWorkflowStep"),
	exported[surfacePlanStep]("SurfacePlanStep"),
	exported[surfaceDecisionOption]("SurfaceDecisionOption"),
	exported[surfaceCardAction]("SurfaceCardAction"),
	exported[surfaceField]("SurfaceFormField"),
	exported[extensionItem]("ExtensionItem"),
	exported[mcpDefinitionView]("McpDefinitionView"),
}

const updateWebTypesCommand = "go test -tags sqlite_fts5 ./internal/ade -run TestWebTypes -update-web-types"

func TestWebTypes(t *testing.T) {
	got, err := generateWebTypes("../..", webTypes)
	if err != nil {
		t.Fatal(err)
	}
	const file = "../../web/src/lib/wire.gen.ts"
	if *updateWebTypes {
		if err := os.WriteFile(file, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	have, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("%v\nWrite it with: %s", err, updateWebTypesCommand)
	}
	if string(have) == got {
		return
	}
	old, next := strings.Split(string(have), "\n"), strings.Split(got, "\n")
	line := 0
	for line < len(old)-1 && line < len(next)-1 && old[line] == next[line] {
		line++
	}
	t.Fatalf("web/src/lib/wire.gen.ts is out of date with the Go structs (line %d: %q, now %q).\nUpdate it with: %s",
		line+1, old[line], next[line], updateWebTypesCommand)
}

// Small structs that hold one mapping rule each.
type genBase struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type GenOptional struct {
	Seen bool `json:"seen"`
}

// genColor is a named string type.
type genColor string

const (
	genRed  genColor = "red"
	genBlue genColor = "blue"
)

// The generator reads these from the source, which the linter cannot see.
var _ = []any{genRed, genBlue, genAll{}.hidden}

type genPlain string

// genChild is listed, so it is named where it is used.
type genChild struct {
	Name string `json:"name"`
}

// genAll is every rule.
//
// Its comment has two paragraphs.
type genAll struct {
	genBase
	*GenOptional
	// Shadows the embedded title.
	Title   int     `json:"title"`
	Count   int64   `json:"count,omitempty"`
	Ratio   float64 `json:"ratio,omitzero"`
	On      bool    // a trailing comment
	Skipped string  `json:"-"`
	hidden  string
	Colors  []genColor      `json:"colors"`
	Plain   genPlain        `json:"plain"`
	ByName  map[string]*int `json:"by-name"`
	Any     any             `json:"any"`
	Raw     json.RawMessage `json:"raw"`
	Object  obj             `json:"object"`
	Bytes   []byte          `json:"bytes"`
	Maybe   *genChild       `json:"maybe"`
	Left    *genChild       `json:"left,omitempty"`
	Struct  genChild        `json:"struct,omitempty"`
	Zero    genChild        `json:"zero,omitzero"`
	Inline  []*struct {
		A string `json:"a,omitempty"`
	} `json:"inline"`
	State string        `json:"state" ts:"'running' | 'ended'"`
	Older []string      `json:"older" ts:"?"`
	Both  string        `json:"both" ts:"?'a' | 'b'"`
	Wait  chan struct{} `json:"wait" ts:"unknown"`
	Job   webtypes.Job  `json:"job"`
}

const genWant = `
/** genColor is a named string type. */
export type Color = "red" | "blue";

/** genChild is listed, so it is named where it is used. */
export interface Child {
  name: string;
}

/**
 * genAll is every rule.
 *
 * Its comment has two paragraphs.
 */
export interface All {
  id: string;
  seen?: boolean;
  /** Shadows the embedded title. */
  title: number;
  count?: number;
  ratio?: number;
  /** a trailing comment */
  On: boolean;
  colors: Color[];
  plain: string;
  "by-name": Record<string, number | null>;
  any: unknown;
  raw: unknown;
  object: Record<string, unknown>;
  bytes: string;
  maybe: Child | null;
  left?: Child;
  struct: Child;
  zero?: Child;
  inline: ({
    a?: string;
  } | null)[];
  state: "running" | "ended";
  older?: string[];
  both?: "a" | "b";
  wait: unknown;
  job: {
    /** Where the job is. */
    phase: "queued" | "done";
  };
}
`

type genChan struct {
	Wait chan int `json:"wait"`
}
type genFunc struct {
	Run []func() `json:"run"`
}
type genOwnJSON struct {
	At time.Time `json:"at"`
}
type genLoop struct {
	Next *genLoop `json:"next"`
}

type genListedOwnJSON struct{ ID string }

func (genListedOwnJSON) MarshalJSON() ([]byte, error) { return []byte(`""`), nil }

// genHolder leaves genLoop unlisted: a listed type may refer to itself, an
// inline one may not.
type genHolder struct {
	Loop genLoop `json:"loop"`
}

func TestWebTypesGenerator(t *testing.T) {
	got, err := generateWebTypes("../..", []webType{exported[genColor]("Color"), exported[genChild]("Child"), exported[genAll]("All")})
	if err != nil {
		t.Fatal(err)
	}
	_, got, _ = strings.Cut(got, "-update-web-types\n")
	if got != genWant {
		t.Errorf("generated:\n%s", got)
	}
	for field, typ := range map[string]webType{
		"genChan.Wait": exported[genChan]("T"), "genFunc.Run": exported[genFunc]("T"),
		"genOwnJSON.At": exported[genOwnJSON]("T"), "genLoop.Next": exported[genHolder]("T"),
		"genListedOwnJSON": exported[genListedOwnJSON]("T"),
	} {
		if _, err := generateWebTypes("../..", []webType{typ}); err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("%s: %v", field, err)
		}
	}
}

type webGenerator struct {
	root    string // of the module
	names   map[reflect.Type]string
	sources map[string]*webSource // by package path
}

// webSource is what reflect cannot tell about a package.
type webSource struct {
	docs   map[string]string   // by "Type" and "Type.Field"
	consts map[string][]string // the values of a named string type, by its name
}

type webField struct {
	name, expr, doc string
	optional        bool
	depth           int // of embedding
}

func generateWebTypes(root string, types []webType) (string, error) {
	g := &webGenerator{root: root, names: map[reflect.Type]string{}, sources: map[string]*webSource{}}
	for _, w := range types {
		g.names[w.typ] = w.name
	}
	var out strings.Builder
	out.WriteString("// Code generated from the Go structs of the Daemon. DO NOT EDIT.\n// Update: " + updateWebTypesCommand + "\n")
	for _, w := range types {
		source, err := g.source(w.typ.PkgPath())
		if err != nil {
			return "", err
		}
		out.WriteString("\n" + jsdoc("", source.docs[w.typ.Name()]))
		if w.typ.Kind() == reflect.Struct {
			body, err := g.object(w.typ, "", nil)
			if err != nil {
				return "", err
			}
			out.WriteString("export interface " + w.name + " " + body + "\n")
		} else {
			expr, err := g.kind(w.typ, "", nil)
			if err != nil {
				return "", fmt.Errorf("%s: %w", w.name, err)
			}
			out.WriteString("export type " + w.name + " = " + expr + ";\n")
		}
	}
	return out.String(), nil
}

// expr is how a value of t is written where it is used.
func (g *webGenerator) expr(t reflect.Type, indent string, inline []reflect.Type) (string, error) {
	if name, ok := g.names[t]; ok {
		return name, nil
	}
	return g.kind(t, indent, inline)
}

func (g *webGenerator) kind(t reflect.Type, indent string, inline []reflect.Type) (string, error) {
	if t == reflect.TypeFor[json.RawMessage]() {
		return "unknown", nil
	}
	if err := refuseOwnJSON(t); err != nil {
		return "", err
	}
	switch t.Kind() {
	case reflect.Bool:
		return "boolean", nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return "number", nil
	case reflect.String:
		source, err := g.source(t.PkgPath())
		if err != nil {
			return "", err
		}
		var union []string
		for _, value := range source.consts[t.Name()] {
			union = append(union, strconv.Quote(value))
		}
		if len(union) == 0 {
			return "string", nil
		}
		return strings.Join(union, " | "), nil
	case reflect.Pointer:
		elem, err := g.expr(t.Elem(), indent, inline)
		return elem + " | null", err
	case reflect.Slice, reflect.Array:
		if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
			return "string", nil // base64
		}
		elem, err := g.expr(t.Elem(), indent, inline)
		if strings.Contains(elem, " | ") && !strings.HasSuffix(elem, "}") {
			elem = "(" + elem + ")"
		}
		return elem + "[]", err
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return "", fmt.Errorf("unsupported map key %s", t.Key())
		}
		elem, err := g.expr(t.Elem(), indent, inline)
		return "Record<string, " + elem + ">", err
	case reflect.Interface:
		if t.NumMethod() == 0 {
			return "unknown", nil
		}
	case reflect.Struct:
		if slices.Contains(inline, t) {
			return "", fmt.Errorf("%s contains itself; add it to webTypes", t)
		}
		return g.object(t, indent, append(inline, t))
	}
	return "", fmt.Errorf("unsupported type %s", t)
}

// refuseOwnJSON stops at a type whose JSON reflect cannot tell.
func refuseOwnJSON(t reflect.Type) error {
	for _, custom := range []reflect.Type{reflect.TypeFor[json.Marshaler](), reflect.TypeFor[encoding.TextMarshaler]()} {
		if t.Kind() != reflect.Pointer && reflect.PointerTo(t).Implements(custom) {
			return fmt.Errorf("%s writes its own JSON; give the field a ts tag", t)
		}
	}
	return nil
}

var tsIdentifier = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// object is the braces of a struct.
func (g *webGenerator) object(t reflect.Type, indent string, inline []reflect.Type) (string, error) {
	fields, err := g.fields(t, indent+"  ", inline, 0, false)
	if err != nil {
		return "", err
	}
	// As encoding/json: of two fields with one name the less embedded wins.
	depth := map[string]int{}
	for _, f := range fields {
		if d, ok := depth[f.name]; !ok || f.depth < d {
			depth[f.name] = f.depth
		}
	}
	var out strings.Builder
	out.WriteString("{\n")
	written := map[string]bool{}
	for _, f := range fields {
		if f.depth != depth[f.name] {
			continue
		}
		if written[f.name] {
			return "", fmt.Errorf("%s: two fields are called %q", t, f.name)
		}
		written[f.name] = true
		name, mark := f.name, ":"
		if !tsIdentifier.MatchString(name) {
			name = strconv.Quote(name)
		}
		if f.optional {
			mark = "?:"
		}
		out.WriteString(jsdoc(indent+"  ", f.doc) + indent + "  " + name + mark + " " + f.expr + ";\n")
	}
	out.WriteString(indent + "}")
	return out.String(), nil
}

func (g *webGenerator) fields(t reflect.Type, indent string, inline []reflect.Type, depth int, optional bool) ([]webField, error) {
	// Here too: a listed or an embedded struct does not pass through kind.
	if err := refuseOwnJSON(t); err != nil {
		return nil, err
	}
	source, err := g.source(t.PkgPath())
	if err != nil {
		return nil, err
	}
	var result []webField
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, options, _ := strings.Cut(tag, ",")
		if f.Anonymous && name == "" {
			embedded, pointer := f.Type, f.Type.Kind() == reflect.Pointer
			if pointer {
				embedded = embedded.Elem()
			}
			if embedded.Kind() == reflect.Struct {
				// A nil embedded pointer leaves its fields out.
				inner, err := g.fields(embedded, indent, inline, depth+1, optional || pointer)
				if err != nil {
					return nil, err
				}
				result = append(result, inner...)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		field := webField{name: name, doc: source.docs[t.Name()+"."+f.Name], optional: optional, depth: depth}
		typ, omitted := f.Type, false
		for option := range strings.SplitSeq(options, ",") {
			switch {
			case option == "omitzero", option == "omitempty" && typ.Kind() != reflect.Struct:
				omitted = true
			case option == "string":
				return nil, fmt.Errorf("%s.%s: the string option is not supported", t, f.Name)
			}
		}
		if omitted && typ.Kind() == reflect.Pointer {
			typ = typ.Elem() // left out instead of null
		}
		override, older := strings.CutPrefix(f.Tag.Get("ts"), "?")
		field.optional = field.optional || omitted || older
		if override != "" {
			field.expr = strings.ReplaceAll(override, "'", `"`)
		} else if field.expr, err = g.expr(typ, indent, inline); err != nil {
			return nil, fmt.Errorf("%s.%s: %w", t, f.Name, err)
		}
		result = append(result, field)
	}
	return result, nil
}

// source parses a package of this module; any other has no comments to carry.
func (g *webGenerator) source(path string) (*webSource, error) {
	if s := g.sources[path]; s != nil {
		return s, nil
	}
	s := &webSource{docs: map[string]string{}, consts: map[string][]string{}}
	g.sources[path] = s
	dir, ok := strings.CutPrefix(path, "ez-code/")
	if !ok {
		return s, nil
	}
	files, err := filepath.Glob(filepath.Join(g.root, dir, "*.go")) // sorted
	if err != nil || len(files) == 0 {
		return nil, fmt.Errorf("no sources of %s under %s: %v", path, g.root, err)
	}
	for _, file := range files {
		parsed, err := parser.ParseFile(gotoken.NewFileSet(), file, nil, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		for _, decl := range parsed.Decls {
			if decl, ok := decl.(*ast.GenDecl); ok {
				s.read(decl)
			}
		}
	}
	return s, nil
}

func (s *webSource) read(decl *ast.GenDecl) {
	for _, spec := range decl.Specs {
		switch spec := spec.(type) {
		case *ast.TypeSpec:
			doc := spec.Doc
			if doc == nil && len(decl.Specs) == 1 {
				doc = decl.Doc
			}
			s.docs[spec.Name.Name] = doc.Text()
			structure, ok := spec.Type.(*ast.StructType)
			if !ok {
				continue
			}
			for _, field := range structure.Fields.List {
				for _, name := range field.Names {
					s.docs[spec.Name.Name+"."+name.Name] = cmp.Or(field.Doc.Text(), field.Comment.Text())
				}
			}
		case *ast.ValueSpec:
			named, ok := spec.Type.(*ast.Ident)
			if !ok || decl.Tok != gotoken.CONST {
				continue
			}
			for _, value := range spec.Values {
				if literal, ok := value.(*ast.BasicLit); ok && literal.Kind == gotoken.STRING {
					text, _ := strconv.Unquote(literal.Value)
					s.consts[named.Name] = append(s.consts[named.Name], text)
				}
			}
		}
	}
}

func jsdoc(indent, text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "*/", `*\/`))
	switch {
	case text == "":
		return ""
	case !strings.Contains(text, "\n"):
		return indent + "/** " + text + " */\n"
	}
	var lines strings.Builder
	for line := range strings.SplitSeq(text, "\n") {
		lines.WriteString(strings.TrimRight(indent+" * "+line, " ") + "\n")
	}
	return indent + "/**\n" + lines.String() + indent + " */\n"
}
