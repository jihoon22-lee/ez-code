package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ez-code/internal/logtext"
)

// Repository is what decides how pull requests are made and merged in it.
type Repository struct {
	Name    string   `json:"name"`    // owner/name
	Default string   `json:"default"` // the branch new work starts from
	Writes  bool     `json:"writes"`  // the user may push to it and merge
	Methods []string `json:"methods"` // of merging: squash, merge, rebase
	Deletes bool     `json:"deletes"` // GitHub removes a merged branch itself
}

// Pull is a pull request of a branch.
type Pull struct {
	ID         string  `json:"-"`
	Repository string  `json:"repository"`
	Number     int     `json:"number"`
	Title      string  `json:"title"`
	URL        string  `json:"url"`
	Author     string  `json:"author,omitempty"`
	State      string  `json:"state" ts:"'open' | 'merged' | 'closed'"`
	Draft      bool    `json:"draft,omitempty"`
	Branch     string  `json:"branch"`
	Base       string  `json:"base"`
	Head       string  `json:"head"` // the commit it is at
	Created    int64   `json:"created"`
	Updated    int64   `json:"updated"`
	Ended      int64   `json:"ended,omitempty"` // merged or closed
	Conflict   bool    `json:"conflict,omitempty"`
	Merge      string  `json:"merge,omitempty" ts:"'ready' | 'behind' | 'blocked' | 'unknown'"` // whether GitHub would merge an open one now
	Review     string  `json:"review,omitempty" ts:"'approved' | 'changes' | 'required'"`
	Commit     string  `json:"commit,omitempty"` // that merged it
	Checks     string  `json:"checks,omitempty" ts:"'running' | 'passed' | 'failed'"`
	Runs       []Check `json:"runs"`
	More       int     `json:"more,omitempty"` // checks beyond those in runs
}

// Check is one check of a pull request's last commit.
type Check struct {
	Name     string `json:"name"`
	Workflow string `json:"workflow,omitempty"`
	State    string `json:"state" ts:"'waiting' | 'running' | 'passed' | 'failed' | 'cancelled' | 'skipped'"`
	Job      int64  `json:"job,omitempty"` // of GitHub Actions: its log can be read
	URL      string `json:"url,omitempty"`
	Note     string `json:"note,omitempty"` // what the check says of itself
	Started  int64  `json:"started,omitempty"`
	Ended    int64  `json:"ended,omitempty"`
}

// MaxBranches is how many branches one request asks about.
const MaxBranches = 20

const pullFragment = `fragment pull on PullRequest {
  id number title url state isDraft createdAt updatedAt mergedAt closedAt
  headRefName headRefOid baseRefName isCrossRepository mergeable mergeStateStatus reviewDecision
  mergeCommit { oid } author { login }
  commits(last: 1) { nodes { commit { statusCheckRollup { state contexts(first: 100) { totalCount nodes {
    __typename
    ... on CheckRun { databaseId name status conclusion detailsUrl startedAt completedAt title summary checkSuite { app { slug } workflowRun { workflow { name } } } }
    ... on StatusContext { context state targetUrl description createdAt }
  } } } } } }
}`

type pullNode struct {
	ID, Title, URL, State                       string
	Number                                      int
	IsDraft, IsCrossRepository                  bool
	CreatedAt, UpdatedAt, MergedAt, ClosedAt    string
	HeadRefName, HeadRefOid, BaseRefName        string
	Mergeable, MergeStateStatus, ReviewDecision string
	MergeCommit                                 *struct{ Oid string }
	Author                                      *struct{ Login string }
	Commits                                     struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State    string
					Contexts struct {
						TotalCount int
						Nodes      []checkNode
					}
				}
			}
		}
	}
}

type checkNode struct {
	Typename                           string `json:"__typename"`
	DatabaseID                         int64
	Name, Status, Conclusion           string
	DetailsURL, StartedAt, CompletedAt string
	Title, Summary                     string
	CheckSuite                         struct {
		App         *struct{ Slug string }
		WorkflowRun *struct{ Workflow struct{ Name string } }
	}
	Context, State, TargetURL, Description, CreatedAt string
}

// Read returns a repository and, by branch, the pull request of each of the
// branches that has one: the open one, else the latest. Those from forks are
// left out: a fork may have a branch of the same name.
func (c Client) Read(ctx context.Context, repository string, branches []string) (Repository, map[string]Pull, error) {
	owner, name, ok := strings.Cut(repository, "/")
	if !ok || len(branches) > MaxBranches {
		return Repository{}, nil, fmt.Errorf("cannot ask %q about %d branches", repository, len(branches))
	}
	var query, parameters strings.Builder
	variables := map[string]string{"owner": owner, "name": name}
	for i, branch := range branches {
		alias := fmt.Sprintf("b%d", i)
		variables[alias] = branch
		fmt.Fprintf(&parameters, ", $%s: String!", alias)
		fmt.Fprintf(&query, "    %s: pullRequests(headRefName: $%s, first: 5, orderBy: {field: CREATED_AT, direction: DESC}) { nodes { ...pull } }\n", alias, alias)
	}
	text := "query($owner: String!, $name: String!" + parameters.String() + ") {\n  repository(owner: $owner, name: $name) {\n" +
		"    nameWithOwner viewerPermission mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed deleteBranchOnMerge defaultBranchRef { name }\n" +
		query.String() + "  }\n}\n"
	if len(branches) > 0 {
		text += pullFragment
	}
	var r struct {
		NameWithOwner, ViewerPermission                                                 string
		MergeCommitAllowed, SquashMergeAllowed, RebaseMergeAllowed, DeleteBranchOnMerge bool
		DefaultBranchRef                                                                *struct{ Name string }
	}
	var answer struct{ Repository json.RawMessage }
	if err := c.graphql(ctx, text, variables, &answer); err != nil {
		return Repository{}, nil, err
	}
	var lists map[string]json.RawMessage // by alias, among the fields of r
	if json.Unmarshal(answer.Repository, &r) != nil || json.Unmarshal(answer.Repository, &lists) != nil {
		return Repository{}, nil, errAnswer
	}
	out := Repository{Name: r.NameWithOwner, Writes: r.ViewerPermission == "ADMIN" || r.ViewerPermission == "MAINTAIN" || r.ViewerPermission == "WRITE",
		Deletes: r.DeleteBranchOnMerge, Methods: []string{}}
	if r.DefaultBranchRef != nil {
		out.Default = r.DefaultBranchRef.Name
	}
	for _, method := range []struct {
		name    string
		allowed bool
	}{{"squash", r.SquashMergeAllowed}, {"merge", r.MergeCommitAllowed}, {"rebase", r.RebaseMergeAllowed}} {
		if method.allowed {
			out.Methods = append(out.Methods, method.name)
		}
	}
	pulls := map[string]Pull{}
	for i, branch := range branches {
		var list struct{ Nodes []pullNode }
		if json.Unmarshal(lists[fmt.Sprintf("b%d", i)], &list) != nil {
			return Repository{}, nil, errAnswer
		}
		best := -1
		for at, node := range list.Nodes {
			if !node.IsCrossRepository && node.HeadRefName == branch && (best < 0 || node.State == "OPEN" && list.Nodes[best].State != "OPEN") {
				best = at
			}
		}
		if best >= 0 {
			pulls[branch] = list.Nodes[best].pull(out.Name)
		}
	}
	return out, pulls, nil
}

func (n pullNode) pull(repository string) Pull {
	p := Pull{ID: n.ID, Repository: repository, Number: n.Number, Title: line(n.Title, 300), URL: link(n.URL), State: strings.ToLower(n.State), Draft: n.IsDraft,
		Branch: n.HeadRefName, Base: n.BaseRefName, Head: n.HeadRefOid, Created: at(n.CreatedAt), Updated: at(n.UpdatedAt),
		Ended: max(at(n.MergedAt), at(n.ClosedAt)), Conflict: n.Mergeable == "CONFLICTING", Runs: []Check{}}
	if n.MergeCommit != nil {
		p.Commit = n.MergeCommit.Oid
	}
	if n.Author != nil {
		p.Author = line(n.Author.Login, 100)
	}
	p.Review = map[string]string{"APPROVED": "approved", "CHANGES_REQUESTED": "changes", "REVIEW_REQUIRED": "required"}[n.ReviewDecision]
	if p.State == "open" {
		switch n.MergeStateStatus {
		case "CLEAN", "UNSTABLE", "HAS_HOOKS":
			p.Merge = "ready" // a check that is not required may be missing
		case "BEHIND":
			p.Merge = "behind"
		case "BLOCKED", "DIRTY", "DRAFT":
			p.Merge = "blocked"
		default:
			p.Merge = "unknown" // GitHub works it out after each push
		}
	}
	for _, node := range n.Commits.Nodes {
		rollup := node.Commit.StatusCheckRollup
		if rollup == nil {
			continue
		}
		p.Checks = map[string]string{"SUCCESS": "passed", "PENDING": "running", "EXPECTED": "running", "FAILURE": "failed", "ERROR": "failed"}[rollup.State]
		for _, check := range rollup.Contexts.Nodes {
			p.Runs = append(p.Runs, check.check())
		}
		p.More = max(0, rollup.Contexts.TotalCount-len(rollup.Contexts.Nodes))
	}
	return p
}

func (n checkNode) check() Check {
	if n.Typename == "StatusContext" {
		state := map[string]string{"SUCCESS": "passed", "FAILURE": "failed", "ERROR": "failed"}[n.State]
		if state == "" {
			state = "running"
		}
		return Check{Name: line(n.Context, 200), State: state, URL: link(n.TargetURL), Note: line(n.Description, 500), Started: at(n.CreatedAt)}
	}
	c := Check{Name: line(n.Name, 200), URL: link(n.DetailsURL), Note: line(strings.TrimSpace(n.Title+"\n"+n.Summary), 500), Started: at(n.StartedAt), Ended: at(n.CompletedAt)}
	switch {
	case n.Status == "IN_PROGRESS":
		c.State = "running"
	case n.Status != "COMPLETED":
		c.State = "waiting"
	case n.Conclusion == "SUCCESS":
		c.State = "passed"
	case n.Conclusion == "SKIPPED" || n.Conclusion == "NEUTRAL":
		c.State = "skipped"
	case n.Conclusion == "CANCELLED" || n.Conclusion == "STALE":
		c.State = "cancelled"
	default:
		c.State = "failed"
	}
	if suite := n.CheckSuite; suite.App != nil && suite.App.Slug == "github-actions" {
		c.Job = n.DatabaseID // a check run of Actions has the number of its job
		if suite.WorkflowRun != nil {
			c.Workflow = line(suite.WorkflowRun.Workflow.Name, 200)
		}
	}
	return c
}

func at(text string) int64 {
	t, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// link is an address the web may open.
func link(text string) string {
	if strings.HasPrefix(text, "https://") && !strings.ContainsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return text
	}
	return ""
}

// line is a text of others in one line: a title, a name.
func line(text string, limit int) string {
	text = strings.Join(strings.Fields(logtext.Plain(text)), " ")
	if len(text) <= limit {
		return text
	}
	text = text[:limit]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text + "…"
}
