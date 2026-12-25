// Package tasks keeps what a user wants done in a Project and what is worth
// remembering there, and lets agents read it, report on it and suggest more.
// The user decides: only they accept a suggestion, call a task done, change
// what it asks for or delete it. All rules and all SQL for this are here. The
// package knows nothing of sessions, HTTP or Providers: a place is an opaque
// name that says whose tasks they are, a session an opaque key.
//
// Every call names the place, and an ID of another place is not found there.
// A change goes with its history in one transaction. All times are
// milliseconds since the epoch.
package tasks

// Who does something.
const (
	User  = "user"
	Agent = "agent"
	App   = "app" // ez-code itself, which follows the run of a session
)

// Where a task stands.
const (
	Proposed = "proposed" // an agent suggested it and the user has not decided
	Todo     = "todo"
	Doing    = "doing"
	Review   = "review" // finished, but the user has not checked it
	Done     = "done"
	Held     = "held"
)

// What a link leads to, and in what form its target says so.
const (
	LinkSession   = "session"   // the stored key of the session
	LinkWorkspace = "workspace" // its directory
	LinkIssue     = "issue"     // owner/name#12
	LinkPR        = "pr"        // owner/name#12
	LinkSchedule  = "schedule"  // its ID
	LinkNote      = "note"      // its ID
)

// Assigned is the role of the session a task was given to.
const Assigned = "assigned"

// What a place and its items hold at most.
const (
	maxTasks     = 2000
	maxNotes     = 500
	maxProposals = 20
	maxHistory   = 300 // rows per item
	maxLinks     = 50  // per item
	maxCriteria  = 30  // per task

	maxTitle     = 200      // runes
	maxCriterion = 500      // runes, also of the note that says why it is met
	maxComment   = 4000     // runes
	maxLabel     = 200      // runes
	maxRun       = 500      // runes
	maxQuery     = 200      // runes
	maxBody      = 64 << 10 // bytes
	maxTarget    = 1024     // bytes
)

// An Actor is who reads or changes something.
type Actor struct {
	Kind    string // User, Agent or App
	Session string // stored key of the agent's session, "" otherwise
	Label   string // title of that session at this moment
}

// Row is a task in a list, without its text.
type Row struct {
	ID       string `json:"id"`
	Number   int    `json:"number"` // what people call it by: of its place, and never given twice
	Title    string `json:"title"`
	Status   string `json:"status" ts:"'proposed' | 'todo' | 'doing' | 'review' | 'done' | 'held'"`
	Priority int    `json:"priority" ts:"-1 | 0 | 1"`
	Starts   string `json:"starts,omitempty"` // YYYY-MM-DD
	Due      string `json:"due,omitempty"`    // YYYY-MM-DD
	HasBody  bool   `json:"hasBody,omitempty"`
	Total    int    `json:"total,omitempty"` // acceptance criteria
	Met      int    `json:"met,omitempty"`   // those of them that are met
	Retry    bool   `json:"retry,omitempty"` // a failed check goes back to the session, a few times
	Author   string `json:"author" ts:"'user' | 'agent'"`
	// Counts the changes an edit can collide with. Comments, links and what a
	// run reports only move updated.
	Revision int64  `json:"revision"`
	Created  int64  `json:"created"`
	Updated  int64  `json:"updated"`
	Closed   int64  `json:"closed,omitempty"` // when it was done
	Links    []Link `json:"links"`
}

// Task is a task with all that is kept of it.
type Task struct {
	Row
	Body     string      `json:"body"` // Markdown
	Criteria []Criterion `json:"criteria"`
	History  []Entry     `json:"history"` // oldest first
}

// Criterion is one thing that must hold for a task to be done.
type Criterion struct {
	// Belongs to this text for good: another text gets another ID.
	ID   string `json:"id"`
	Text string `json:"text"`
	Met  bool   `json:"met"`
	By   string `json:"by,omitempty" ts:"'user' | 'agent'"` // who marked it, met or not
	Note string `json:"note,omitempty"`                     // why
	At   int64  `json:"at,omitempty"`
}

// Link ties a task or a note to something else.
type Link struct {
	Kind    string `json:"kind" ts:"'session' | 'workspace' | 'issue' | 'pr' | 'schedule' | 'note'"`
	Target  string `json:"target"`
	Label   string `json:"label,omitempty"`
	Role    string `json:"role,omitempty" ts:"'assigned'"` // of the session the task was given to
	Created int64  `json:"created,omitempty"`
}

// Entry is a line of an item's history.
type Entry struct {
	ID      int64  `json:"id"`
	At      int64  `json:"at"`
	Actor   string `json:"actor" ts:"'user' | 'agent' | 'app'"`
	Session string `json:"session,omitempty"` // key of the agent's session
	Label   string `json:"label,omitempty"`   // title of that session then: it outlives the session
	Kind    string `json:"kind" ts:"'created' | 'proposed' | 'accepted' | 'status' | 'edited' | 'criterion' | 'comment' | 'linked' | 'unlinked' | 'assigned' | 'run' | 'check' | 'retry'"`
	// accepted and status: the statuses. criterion: its text, and met or open.
	// linked and unlinked: the kind of link in to. run: how it went, in to.
	// check: how the user's check went, in to, and the ID of its run, in from.
	// retry: what became of checks that failed, in to, and the how manieth time
	// they went back to the session, in from.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// edited: the names of the changed fields, separated by commas. criterion:
	// the note. linked, unlinked and assigned: the label. run: what went wrong.
	// check: its name. retry: the names of the checks, or why it ended.
	Text string `json:"text,omitempty"`
}

// Draft is a new task.
type Draft struct {
	Title    string   `json:"title"`
	Body     string   `json:"body,omitempty"`
	Priority int      `json:"priority,omitempty" ts:"-1 | 0 | 1"`
	Starts   string   `json:"starts,omitempty"`
	Due      string   `json:"due,omitempty"`
	Status   string   `json:"status,omitempty" ts:"'todo' | 'doing' | 'held'"` // todo when left out
	Criteria []string `json:"criteria,omitempty"`
	Links    []Link   `json:"links,omitempty"`
	Retry    bool     `json:"retry,omitempty"`
}

// Change is what one Update does. What is left out stays as it is; all of it
// happens or none.
type Change struct {
	Title    *string `json:"title,omitempty"`
	Body     *string `json:"body,omitempty"`
	Priority *int    `json:"priority,omitempty" ts:"-1 | 0 | 1"`
	Starts   *string `json:"starts,omitempty"` // "" for none
	Due      *string `json:"due,omitempty"`    // "" for none
	Status   *string `json:"status,omitempty" ts:"'todo' | 'doing' | 'review' | 'done' | 'held'"`
	Retry    *bool   `json:"retry,omitempty"`
	// The whole list in its order, new ones without an ID. Only id, text and
	// met are read.
	Criteria *[]Criterion `json:"criteria,omitempty"`
	Marks    []Mark       `json:"marks,omitempty"`
	Comment  string       `json:"comment,omitempty"`
	Move     *Move        `json:"move,omitempty"`
}

// Mark says of one criterion whether it is met, and why.
type Mark struct {
	ID   string `json:"id"`
	Met  bool   `json:"met"`
	Note string `json:"note,omitempty"`
}

// Move puts a task in its place on the board.
type Move struct {
	Status string `json:"status,omitempty" ts:"'proposed' | 'todo' | 'doing' | 'review' | 'done' | 'held'"` // where it is now when left out
	Before string `json:"before,omitempty"`                                                                 // the task that comes next; at the end when left out
}

// NoteRow is a note in a list.
type NoteRow struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Excerpt  string `json:"excerpt,omitempty"` // how the text begins, on one line
	Pinned   bool   `json:"pinned,omitempty"`
	Author   string `json:"author" ts:"'user' | 'agent'"`
	Editor   string `json:"editor" ts:"'user' | 'agent'"` // user: agents only add to it
	Revision int64  `json:"revision"`
	Created  int64  `json:"created"`
	Updated  int64  `json:"updated"`
	Links    []Link `json:"links"`
}

// Note is a note with its text.
type Note struct {
	NoteRow
	Body    string  `json:"body"`    // Markdown
	History []Entry `json:"history"` // oldest first
}

// NoteDraft is a new note.
type NoteDraft struct {
	Title  string `json:"title,omitempty"` // the first line of the text when left out
	Body   string `json:"body,omitempty"`
	Pinned bool   `json:"pinned,omitempty"`
	Links  []Link `json:"links,omitempty"`
}

// NoteChange is what one UpdateNote does. What is left out stays as it is.
type NoteChange struct {
	Title  *string `json:"title,omitempty"`
	Body   *string `json:"body,omitempty"`
	Pinned *bool   `json:"pinned,omitempty"`
	Append string  `json:"append,omitempty"` // goes to the end of the text
}

// List is what a place holds.
type List struct {
	// The overview reads a subset. These are counts outside that subset.
	OmittedReview int       `json:"omittedReview,omitempty"`
	OmittedDue    int       `json:"omittedDue,omitempty"`
	Tasks         []Row     `json:"tasks"`  // the open ones in their order, then the last ones done, newest first
	Notes         []NoteRow `json:"notes"`  // pinned ones first, then newest first
	Closed        int       `json:"closed"` // how many tasks are done in all
}

// Ref is a task that is linked to something.
type Ref struct {
	Place  string `json:"-"` // can be a folder of the host, which is nothing for a browser
	ID     string `json:"id"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	Status string `json:"status" ts:"'proposed' | 'todo' | 'doing' | 'review' | 'done' | 'held'"`
	Role   string `json:"role,omitempty" ts:"'assigned'"`
}

// Hit is what a search found.
type Hit struct {
	Place   string `json:"-"` // as in Ref
	Kind    string `json:"kind" ts:"'task' | 'note'"`
	ID      string `json:"id"`
	Number  int    `json:"number,omitempty"` // of a task
	Title   string `json:"title"`
	Status  string `json:"status,omitempty" ts:"'proposed' | 'todo' | 'doing' | 'review' | 'done' | 'held'"` // of a task
	Excerpt string `json:"excerpt,omitempty"`                                                                // around the match, on one line
}
