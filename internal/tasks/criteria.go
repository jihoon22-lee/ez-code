package tasks

import (
	"encoding/json"
	"slices"
	"strconv"
	"unicode/utf8"
)

// checklist is how the acceptance criteria of a task are stored.
//
// An ID belongs to one text. An agent marks a criterion by its ID, and between
// its reading and its marking the user may have written another text in that
// place: the mark must not land on what the agent has not read. So a new text
// gets a new ID, and Last sees to it that no ID ever comes back.
type checklist struct {
	Last  int         `json:"last"` // number of the newest ID there ever was
	Items []Criterion `json:"items"`
}

func readChecklist(raw string) (checklist, error) {
	var c checklist
	err := json.Unmarshal([]byte(raw), &c)
	c.Items = orNone(c.Items)
	return c, err
}

func (c checklist) String() string {
	raw, _ := json.Marshal(c) // strings, numbers and booleans always work
	return string(raw)
}

func (c checklist) met() (n int) {
	for _, item := range c.Items {
		if item.Met {
			n++
		}
	}
	return n
}

func (c checklist) index(id string) int {
	return slices.IndexFunc(c.Items, func(item Criterion) bool { return item.ID == id })
}

func (c *checklist) add(text string) *Criterion {
	c.Last++
	c.Items = append(c.Items, Criterion{ID: "c" + strconv.Itoa(c.Last), Text: text})
	return &c.Items[len(c.Items)-1]
}

func newChecklist(texts []string) (checklist, error) {
	c := checklist{Items: []Criterion{}}
	if len(texts) > maxCriteria {
		return c, tooManyCriteria()
	}
	for _, text := range texts {
		text, err := checkCriterion(text)
		if err != nil {
			return c, err
		}
		c.add(text)
	}
	return c, nil
}

func tooManyCriteria() error {
	return refuse(Invalid, "완료 조건은 30개까지 둘 수 있습니다.", "Give at most 30 criteria.")
}

// replace is the list the user sent in place of c. It returns what the history
// tells of marks the user set or took away, and whether the list itself, its
// texts or their order, is another one.
func (c checklist) replace(list []Criterion, at int64) (next checklist, marks []Entry, changed bool, err error) {
	next = checklist{Last: c.Last, Items: []Criterion{}}
	if len(list) > maxCriteria {
		return c, nil, false, tooManyCriteria()
	}
	for _, sent := range list {
		text, err := checkCriterion(sent.Text)
		if err != nil {
			return c, nil, false, err
		}
		var old Criterion
		if i := c.index(sent.ID); i >= 0 {
			old = c.Items[i]
		}
		if old.ID != "" && old.Text == text && next.index(old.ID) < 0 {
			if sent.Met != old.Met {
				old.Met, old.By, old.Note, old.At = sent.Met, User, "", at
				marks = append(marks, marked(old))
			}
			next.Items = append(next.Items, old)
			continue
		}
		item := next.add(text)
		// What an agent marked was the old text. The browser only sends its
		// mark along: the user has not said so of the new one.
		if sent.Met && !(old.Met && old.By == Agent) {
			item.Met, item.By, item.At = true, User, at
		}
	}
	changed = !slices.EqualFunc(c.Items, next.Items, func(a, b Criterion) bool { return a.ID == b.ID })
	return next, marks, changed, nil
}

// mark sets one mark and returns what the history tells of it, nil when it
// says nothing new.
func (c checklist) mark(by Actor, m Mark, at int64) (*Entry, error) {
	i := c.index(m.ID)
	if i < 0 {
		return nil, refuse(Invalid, "그 완료 조건은 없어졌거나 내용이 바뀌었습니다.",
			"There is no criterion "+quoted(m.ID)+" in this task. The user may have changed it: read the task again and use the IDs you find there.")
	}
	item, note := &c.Items[i], oneLine(m.Note)
	switch {
	case by.Kind == Agent && item.By == User:
		return nil, refuse(Forbidden, "사용자가 표시한 완료 조건은 에이전트가 바꿀 수 없습니다.",
			"The user marked criterion "+item.ID+" and only the user changes that. Say in a comment what you found.")
	case by.Kind == Agent && note == "":
		return nil, refuse(Invalid, "완료 조건을 표시하려면 근거를 적어야 합니다.",
			"Say in the note of criterion "+item.ID+" how you know whether it is met.")
	case utf8.RuneCountInString(note) > maxCriterion:
		return nil, refuse(Invalid, "완료 조건의 근거는 500자까지 쓸 수 있습니다.",
			"Shorten the note of criterion "+item.ID+" to 500 characters. A comment can hold more.")
	case item.Met == m.Met && (note == "" || note == item.Note):
		return nil, nil
	}
	item.Met, item.By, item.Note, item.At = m.Met, by.Kind, note, at
	e := marked(*item)
	return &e, nil
}

func marked(c Criterion) Entry {
	state := "open"
	if c.Met {
		state = "met"
	}
	return Entry{Kind: "criterion", From: c.Text, To: state, Text: c.Note}
}
