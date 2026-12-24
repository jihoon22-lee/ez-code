package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Tool is something an agent can do with the tasks and notes of the Project it
// works on. All ways ez-code offers tools to agents make theirs from it.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Input       json.RawMessage `json:"input"` // JSON Schema
	Writes      bool            `json:"writes,omitempty"`
}

// Tools are the tools Call runs.
func Tools() []Tool {
	return []Tool{{
		Name:        "ez_tasks",
		Description: "Read the tasks the user keeps for this project in ez-code. Without `task`, lists the open ones; with `task` (its number), returns that task with its acceptance criteria, links and comments.",
		Input: json.RawMessage(`{"type":"object","properties":{
			"task":{"type":"integer","description":"Number of the task to read."},
			"query":{"type":"string","description":"List the tasks that hold all of these words, also done ones."},
			"status":{"type":"string","enum":["proposed","todo","doing","review","done","held"],"description":"List only the tasks with this status."},
			"from":{"type":"integer","description":"Where to go on in a long text, as the answer before said."}
			},"additionalProperties":false}`),
	}, {
		Name:        "ez_task_update",
		Description: "Report on a task: change its status, mark an acceptance criterion as met with the evidence, or add a comment. Set the status to `review` when the work is finished: only the user marks a task as done.",
		Input: json.RawMessage(`{"type":"object","properties":{
			"task":{"type":"integer","description":"Number of the task."},
			"status":{"type":"string","enum":["todo","doing","review","held"]},
			"criteria":{"type":"array","description":"The criteria to mark.","items":{"type":"object","properties":{
				"id":{"type":"string","description":"ID of the criterion as ez_tasks shows it, such as c1."},
				"met":{"type":"boolean"},
				"note":{"type":"string","description":"The evidence: how you know that it is met, or why it is not."}
				},"required":["id","met","note"],"additionalProperties":false}},
			"comment":{"type":"string","description":"What the user should know, in Markdown."}
			},"required":["task"],"additionalProperties":false}`),
		Writes: true,
	}, {
		Name:        "ez_task_propose",
		Description: "Suggest a new task for this project: work you found that is not part of what you were asked to do. The user decides whether to take it on. Do not use it for steps of your current work.",
		Input: json.RawMessage(`{"type":"object","properties":{
			"title":{"type":"string","description":"What is to be done, on one line."},
			"body":{"type":"string","description":"Why, where and what is known, in Markdown."},
			"criteria":{"type":"array","items":{"type":"string"},"description":"What must hold for the task to be done, each checkable."},
			"priority":{"type":"string","enum":["low","normal","high"]}
			},"required":["title"],"additionalProperties":false}`),
		Writes: true,
	}, {
		Name:        "ez_notes",
		Description: "Read the notes the user and other agents keep for this project. Without `note`, lists them; with `note` (its ID), returns the text.",
		Input: json.RawMessage(`{"type":"object","properties":{
			"note":{"type":"string","description":"ID of the note to read."},
			"query":{"type":"string","description":"List only the notes that hold all of these words."},
			"from":{"type":"integer","description":"Where to go on in a long text, as the answer before said."}
			},"additionalProperties":false}`),
	}, {
		Name:        "ez_note_write",
		Description: "Keep something a later session on this project should know, such as a decision with its reason or how to run something. Not for progress (use ez_task_update) and never for secrets. Without `note`, creates one; with `note`, replaces its text, or adds to the end with `append`. A note the user wrote can only be added to, a pinned one not at all.",
		Input: json.RawMessage(`{"type":"object","properties":{
			"note":{"type":"string","description":"ID of the note to change."},
			"title":{"type":"string","description":"The first line of the text when left out."},
			"text":{"type":"string","description":"The text, in Markdown."},
			"append":{"type":"boolean","description":"Add the text to the end of the note and keep what is there."}
			},"required":["text"],"additionalProperties":false}`),
		Writes: true,
	}}
}

type (
	tasksInput struct {
		Task   *whole `json:"task"`
		Query  string `json:"query"`
		Status string `json:"status"`
		From   whole  `json:"from"`
	}
	updateInput struct {
		Task     *whole `json:"task"`
		Status   string `json:"status"`
		Criteria []struct {
			ID   string `json:"id"`
			Met  *bool  `json:"met"`
			Note string `json:"note"`
		} `json:"criteria"`
		Comment string `json:"comment"`
	}
	proposeInput struct {
		Title    string   `json:"title"`
		Body     string   `json:"body"`
		Criteria []string `json:"criteria"`
		Priority string   `json:"priority"`
	}
	notesInput struct {
		Note  string `json:"note"`
		Query string `json:"query"`
		From  whole  `json:"from"`
	}
	noteInput struct {
		Note   string `json:"note"`
		Title  string `json:"title"`
		Text   string `json:"text"`
		Append bool   `json:"append"`
	}
)

// Call runs a tool for an agent and returns what the model reads. by.Session
// is the session the call came from, which the caller knows and the model does
// not say. The error of a call the model can correct is a *Refusal; nothing is
// stored then.
func (s *Store) Call(ctx context.Context, place, name string, by Actor, tool string, input json.RawMessage) (string, error) {
	by.Kind = Agent
	c := call{s, ctx, place, name, by}
	switch tool {
	case "ez_tasks":
		return run(input, c.tasks)
	case "ez_task_update":
		return run(input, c.update)
	case "ez_task_propose":
		return run(input, c.propose)
	case "ez_notes":
		return run(input, c.notes)
	case "ez_note_write":
		return run(input, c.write)
	}
	return "", misused("There is no tool " + quoted(tool) + ".")
}

type call struct {
	store       *Store
	ctx         context.Context
	place, name string
	by          Actor
}

func run[T any](input json.RawMessage, f func(T) (string, error)) (string, error) {
	var in T
	if err := decode(input, &in); err != nil {
		return "", err
	}
	return f(in)
}

// misused refuses a call that does not hold what the tool needs.
func misused(agent string) error {
	return refuse(Invalid, "에이전트가 도구를 잘못 불렀습니다.", agent)
}

// decode reads the input of a tool. It takes nothing it does not know: a field
// that was meant for something and is quietly left out is worse than a second
// try. What the model leaves out it may also send as null.
func decode(input json.RawMessage, into any) error {
	if len(bytes.TrimSpace(input)) == 0 {
		return nil
	}
	err := jsonv2.Unmarshal(input, into, jsonv2.RejectUnknownMembers(true))
	if err == nil {
		return nil
	}
	var wrong *jsonv2.SemanticError
	var broken *jsontext.SyntacticError
	switch {
	case errors.As(err, &wrong) && wrong.JSONPointer != "":
		field := quoted(strings.TrimPrefix(string(wrong.JSONPointer), "/"))
		if errors.Is(err, jsonv2.ErrUnknownName) {
			return misused("Leave out " + field + ": this tool has no such field.")
		}
		return misused("The field " + field + " must be " + typeName(wrong.GoType) + ".")
	case errors.As(err, &broken) && errors.Is(err, jsontext.ErrDuplicateName):
		return misused("Give the field " + quoted(strings.TrimPrefix(string(broken.JSONPointer), "/")) + " only once.")
	}
	return misused("Send one JSON object with the fields of this tool and nothing else.")
}

func typeName(t reflect.Type) string {
	if t == nil {
		return "of another type"
	}
	switch t.Kind() {
	case reflect.Bool:
		return "true or false"
	case reflect.Int:
		return "a whole number"
	case reflect.Slice:
		return "a list"
	case reflect.Struct:
		return "an object"
	}
	return "a text"
}

// whole is a number without a fraction. Some clients write 12 as 12.0.
type whole int

func (w *whole) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return nil
	}
	n, err := strconv.ParseFloat(string(raw), 64)
	if err != nil || n != math.Trunc(n) || math.Abs(n) > math.MaxInt32 {
		return errors.New("not a whole number")
	}
	*w = whole(n)
	return nil
}

// noTask tells a model that a number is not one of this Project.
func noTask(err error, task whole) error {
	if errors.Is(err, ErrNotFound) {
		return refuse(Invalid, "이 프로젝트에 그 번호의 작업이 없습니다.",
			fmt.Sprintf("There is no task #%d in this project. Call ez_tasks without task to list them.", task))
	}
	return err
}

func noNote(err error, id string) error {
	if errors.Is(err, ErrNotFound) {
		return refuse(Invalid, "이 프로젝트에 그 메모가 없습니다.",
			"There is no note "+quoted(id)+" in this project. Call ez_notes without note to list them.")
	}
	return err
}

func (c call) tasks(in tasksInput) (string, error) {
	var a answer
	switch {
	case in.Task != nil && in.Status != "":
		return "", misused("ez_tasks only reads. To change the status of a task call ez_task_update; to read it leave out status.")
	case in.Task != nil && in.Query != "":
		return "", misused("Give either task or query.")
	case in.Status != "" && standing[in.Status] == "":
		return "", misused(`The field "status" must be proposed, todo, doing, review, done or held.`)
	case in.Task != nil:
		t, err := c.store.Task(c.ctx, c.place, strconv.Itoa(int(*in.Task)))
		if err != nil {
			return "", noTask(err, *in.Task)
		}
		a.task(t, c.by)
	case strings.TrimSpace(in.Query) != "":
		hits, err := c.store.search(c.ctx, []string{c.place}, "task", in.Status, in.Query, 0)
		if err != nil {
			return "", err
		}
		a.hits("Tasks", hits)
	default:
		var rows []Row
		err := c.store.read(c.ctx, c.place, func(v view) (err error) {
			if in.Status == "" {
				rows, err = v.rows(openTasks)
			} else {
				rows, err = v.rows("status=? ORDER BY closed DESC, position", in.Status)
			}
			return err
		})
		if err != nil {
			return "", err
		}
		a.list(rows, in.Status)
	}
	return a.page(int(in.From))
}

func (a *answer) list(rows []Row, status string) {
	switch {
	case len(rows) == 0 && status == "":
		a.say("There are no open tasks in this project.")
	case len(rows) == 0:
		a.say("No task of this project has the status %s.", status)
	default:
		a.say("Number of tasks: %d. Call ez_tasks with the number of one to read it.\n", len(rows))
	}
	status = ""
	for _, r := range rows {
		if r.Status != status {
			status = r.Status
			a.say("\nStatus: %s\n", standing[status])
		}
		a.row(r)
	}
}

func (a *answer) hits(what string, hits []Hit) {
	if len(hits) == 0 {
		a.say("%s with all of these words: none. Try fewer or other words.", what)
		return
	}
	a.say("%s with all of these words: %d.", what, len(hits))
	if len(hits) == maxHits {
		a.say(" There may be more, add a word to narrow it down.")
	}
	a.say("\n\n")
	for _, h := range hits {
		if h.Kind == "task" {
			a.say("#%d (%s) ", h.Number, h.Status)
		} else {
			a.say("%s ", h.ID)
		}
		a.quote(h.Title)
		if h.Excerpt != "" {
			a.say(": ")
			a.quote(h.Excerpt)
		}
		a.say("\n")
	}
}

func (c call) update(in updateInput) (string, error) {
	if in.Task == nil {
		return "", misused(`Give the number of the task in "task".`)
	}
	change := Change{Comment: in.Comment}
	if in.Status != "" {
		change.Status = &in.Status
	}
	for i, m := range in.Criteria {
		if m.Met == nil {
			return "", misused(fmt.Sprintf(`Say in "criteria/%d/met" whether the criterion is met: true or false.`, i))
		}
		change.Marks = append(change.Marks, Mark{ID: m.ID, Met: *m.Met, Note: m.Note})
	}
	if change.Status == nil && len(change.Marks) == 0 && strings.TrimSpace(in.Comment) == "" {
		return "", misused("Give a status, criteria or a comment.")
	}
	t, err := c.store.Update(c.ctx, c.place, strconv.Itoa(int(*in.Task)), c.by, 0, change)
	if err != nil {
		return "", noTask(err, *in.Task)
	}
	text := fmt.Sprintf("Task #%d has the status %s.", t.Number, t.Status)
	if t.Total > 0 {
		text += fmt.Sprintf(" Criteria met: %d of %d.", t.Met, t.Total)
	}
	if strings.TrimSpace(in.Comment) != "" {
		text += " Your comment is added."
	}
	return text, nil
}

func (c call) propose(in proposeInput) (string, error) {
	priority := slices.Index(priorityNames, in.Priority)
	if in.Priority == "" {
		priority = 1
	}
	if priority < 0 {
		return "", misused(`The field "priority" must be low, normal or high.`)
	}
	t, err := c.store.Create(c.ctx, c.place, c.name, c.by, Draft{Title: in.Title, Body: in.Body, Criteria: in.Criteria, Priority: priority - 1})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Task #%d is proposed. The user decides whether to take it on: do not start on it now.", t.Number), nil
}

var priorityNames = []string{"low", "normal", "high"} // -1, 0, 1

func priorityName(priority int) string { return priorityNames[priority+1] }

func (c call) notes(in notesInput) (string, error) {
	var a answer
	switch {
	case in.Note != "" && in.Query != "":
		return "", misused("Give either note or query.")
	case in.Note != "":
		n, err := c.store.Note(c.ctx, c.place, in.Note)
		if err != nil {
			return "", noNote(err, in.Note)
		}
		a.say("Note ")
		a.note(n.NoteRow)
		if len(n.Links) > 0 {
			a.say("\nLinks:\n")
		}
		for _, l := range n.Links {
			a.link(l, c.by)
		}
		a.say("\nText:\n")
		a.quote(n.Body)
	case strings.TrimSpace(in.Query) != "":
		hits, err := c.store.search(c.ctx, []string{c.place}, "note", "", in.Query, 0)
		if err != nil {
			return "", err
		}
		a.hits("Notes", hits)
	default:
		var rows []NoteRow
		err := c.store.read(c.ctx, c.place, func(v view) (err error) {
			rows, err = v.notes()
			return err
		})
		if err != nil {
			return "", err
		}
		if len(rows) == 0 {
			a.say("There are no notes in this project.")
		} else {
			a.say("Number of notes: %d. Call ez_notes with the ID of one to read it.\n\n", len(rows))
		}
		for _, n := range rows {
			a.note(n)
		}
	}
	return a.page(int(in.From))
}

// note is a line of a list of notes.
func (a *answer) note(n NoteRow) {
	a.say("%s ", n.ID)
	a.quote(n.Title)
	about := "by the " + n.Editor
	if n.Pinned {
		about = "pinned, " + about
	}
	a.say(" (%s, %s)\n", about, minute(n.Updated))
}

func (c call) write(in noteInput) (string, error) {
	if strings.TrimSpace(in.Text) == "" {
		return "", misused(`Say in "text" what is to be kept.`)
	}
	if in.Note == "" {
		if in.Append {
			return "", misused(`Name in "note" the note to add to, or leave out append to create one.`)
		}
		n, err := c.store.CreateNote(c.ctx, c.place, c.name, c.by, NoteDraft{Title: in.Title, Body: in.Text})
		if err != nil {
			return "", err
		}
		return "The note is kept as " + n.ID + ".", nil
	}
	var change NoteChange
	if in.Title != "" {
		change.Title = &in.Title
	}
	did := "has the new text"
	if in.Append {
		change.Append, did = in.Text, "has your text at its end"
	} else {
		change.Body = &in.Text
	}
	n, err := c.store.UpdateNote(c.ctx, c.place, in.Note, c.by, 0, change)
	if err != nil {
		return "", noNote(err, in.Note)
	}
	return "The note " + n.ID + " " + did + ".", nil
}
