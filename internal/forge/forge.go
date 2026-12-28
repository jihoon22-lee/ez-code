// Package forge reads and changes pull requests on GitHub through the gh the
// user has signed in on this host. It reads and keeps no credential.
package forge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"ez-code/internal/githubhost"
)

// Client is GitHub as the user of the host sees it.
type Client struct {
	Host string // web host; empty keeps the github.com default
	// Command prepares the host's gh with arguments.
	Command func(ctx context.Context, args ...string) (*exec.Cmd, error)
}

// Problem is a kind of failure that needs its own answer from the user.
type Problem string

const (
	Missing     Problem = "missing"     // gh is not installed
	SignedOut   Problem = "signed-out"  // gh is not signed in
	Limited     Problem = "limited"     // GitHub takes no more requests until Error.Until
	Unreachable Problem = "unreachable" // no answer
	NotFound    Problem = "not-found"   // not there, or not for this account
	Refused     Problem = "refused"     // GitHub says no, in Error.Message
)

type Error struct {
	Problem Problem
	Status  int
	Message string // GitHub's own words
	Until   time.Time
}

func (e *Error) Error() string {
	return fmt.Sprintf("GitHub %s (HTTP %d): %s", e.Problem, e.Status, e.Message)
}

// Is reports whether err is this problem.
func (p Problem) Is(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Problem == p
}

const maxAnswer = 8 << 20

var errAnswer = &Error{Problem: Unreachable, Message: "the answer is cut or not what was asked for"}

// send makes one request. Its answer is given to take, status and all; a
// refusal comes back as an *Error.
func (c Client) send(ctx context.Context, method, path string, body any, take func(io.Reader) error) error {
	host, err := githubhost.Selected(c.Host)
	if err != nil {
		return err
	}
	args := []string{"api", "-i", "--hostname", host, "--method", method, "-H", "Accept: application/vnd.github+json"}
	// Enterprise Server releases do not necessarily support the public
	// cloud's pinned API version. Use the appliance's default there.
	if host == githubhost.Public {
		args = append(args, "-H", "X-GitHub-Api-Version: 2026-03-10")
	}
	var input []byte
	if body != nil {
		if input, err = json.Marshal(body); err != nil {
			return err
		}
		args = append(args, "--input", "-")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := c.Command(ctx, append(args, path)...)
	if err != nil {
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return &Error{Problem: Missing}
		}
		return err
	}
	answer := bufio.NewReaderSize(out, 64<<10)
	status, header, readErr := head(answer)
	if readErr == nil {
		if status >= 200 && status < 300 {
			readErr = take(answer)
		} else {
			readErr = refusal(status, header, answer)
		}
	}
	if readErr != nil {
		cancel() // what is left of the answer is not wanted
	}
	_, _ = io.Copy(io.Discard, answer)
	err = cmd.Wait()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit) && exit.ExitCode() == 4:
		return &Error{Problem: SignedOut}
	case status == 0:
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
			return &Error{Problem: Unreachable, Message: cause.Error()}
		}
		return &Error{Problem: Unreachable}
	}
	// gh also fails for an answer that names errors beside its data: that
	// answer says it better.
	return readErr
}

// head reads the status and the headers that gh -i puts before an answer.
func head(answer *bufio.Reader) (status int, header http.Header, err error) {
	line, err := answer.ReadString('\n')
	if err != nil {
		return 0, nil, err
	}
	fields := strings.Fields(line)
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return 0, nil, errors.New("gh printed no status")
	}
	if status, err = strconv.Atoi(fields[1]); err != nil {
		return 0, nil, err
	}
	header = http.Header{}
	for {
		if line, err = answer.ReadString('\n'); err != nil {
			return status, header, err
		}
		if line = strings.TrimRight(line, "\r\n"); line == "" {
			return status, header, nil
		}
		if name, value, ok := strings.Cut(line, ":"); ok {
			header.Add(name, strings.TrimSpace(value))
		}
	}
}

func refusal(status int, header http.Header, answer io.Reader) error {
	raw, _ := io.ReadAll(io.LimitReader(answer, 64<<10))
	var body struct {
		Message string `json:"message"`
		Errors  []any  `json:"errors"`
	}
	_ = json.Unmarshal(raw, &body)
	e := &Error{Problem: Refused, Status: status, Message: line(body.Message, 300)}
	// What is wrong stands in the errors: "A pull request already exists".
	for _, item := range body.Errors {
		text, _ := item.(string)
		if fields, ok := item.(map[string]any); ok {
			text, _ = fields["message"].(string)
		}
		if text = line(text, 300); text != "" && !strings.Contains(e.Message, text) {
			e.Message = strings.TrimPrefix(e.Message+": "+text, ": ")
		}
	}
	switch {
	case status == http.StatusUnauthorized:
		e.Problem = SignedOut
	case status == http.StatusNotFound:
		e.Problem = NotFound
	case status == http.StatusTooManyRequests, status == http.StatusForbidden && (header.Get("X-Ratelimit-Remaining") == "0" || header.Get("Retry-After") != ""):
		e.Problem, e.Until = Limited, time.Now().Add(time.Minute)
		if at, err := strconv.ParseInt(header.Get("X-Ratelimit-Reset"), 10, 64); err == nil && header.Get("X-Ratelimit-Remaining") == "0" {
			e.Until = time.Unix(at, 0)
		}
		if wait, err := strconv.Atoi(header.Get("Retry-After")); err == nil {
			e.Until = time.Now().Add(time.Duration(wait) * time.Second)
		}
	case status >= 500:
		e.Problem = Unreachable
	}
	return e
}

// into decodes an answer. A nil value only wants to know that it went well.
func into(value any) func(io.Reader) error {
	return func(answer io.Reader) error {
		if value == nil {
			return nil
		}
		raw, err := io.ReadAll(io.LimitReader(answer, maxAnswer+1))
		if err != nil || len(raw) > maxAnswer || json.Unmarshal(raw, value) != nil {
			return errAnswer
		}
		return nil
	}
}

// Draft is a pull request to be opened.
type Draft struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Draft bool   `json:"draft,omitempty"`
}

// Create opens a pull request for a branch of the repository and returns its
// number.
func (c Client) Create(ctx context.Context, repository string, draft Draft) (number int, err error) {
	var made struct{ Number int }
	if err = c.send(ctx, "POST", "/repos/"+repository+"/pulls", draft, into(&made)); err != nil {
		return 0, err
	}
	if made.Number <= 0 {
		return 0, errAnswer
	}
	return made.Number, nil
}

// Ready takes the draft state from a pull request.
func (c Client) Ready(ctx context.Context, id string) error {
	return c.graphql(ctx, "mutation($id: ID!) { markPullRequestReadyForReview(input: {pullRequestId: $id}) { pullRequest { isDraft } } }",
		map[string]string{"id": id}, new(struct{}))
}

// Merge is how a pull request goes into its base.
type Merge struct {
	Head   string `json:"sha"` // the commit the user has seen: another one is refused
	Method string `json:"merge_method"`
	Title  string `json:"commit_title,omitempty"`
	Body   string `json:"commit_message,omitempty"`
}

// Merge merges a pull request and returns the commit that made.
func (c Client) Merge(ctx context.Context, repository string, number int, merge Merge) (commit string, err error) {
	var done struct{ Sha string }
	err = c.send(ctx, "PUT", fmt.Sprintf("/repos/%s/pulls/%d/merge", repository, number), merge, into(&done))
	return done.Sha, err
}

// DeleteBranch removes a branch of the repository. One that is gone is fine.
func (c Client) DeleteBranch(ctx context.Context, repository, branch string) error {
	err := c.send(ctx, "DELETE", "/repos/"+repository+"/git/refs/heads/"+escapeRef(branch), nil, into(nil))
	var e *Error
	if errors.As(err, &e) && (e.Problem == NotFound || e.Status == http.StatusUnprocessableEntity && strings.Contains(e.Message, "does not exist")) {
		return nil
	}
	return err
}

// escapeRef writes a branch for a path of the API. Its slashes stay.
func escapeRef(branch string) string {
	var out strings.Builder
	for _, b := range []byte(branch) {
		if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.IndexByte("/-_.~", b) >= 0 {
			out.WriteByte(b)
		} else {
			fmt.Fprintf(&out, "%%%02X", b)
		}
	}
	return out.String()
}

// JobLog reads the log of a job of GitHub Actions and returns what tells why
// it failed, in at most limit bytes.
func (c Client) JobLog(ctx context.Context, repository string, job int64, limit int) (text string, cut bool, err error) {
	err = c.send(ctx, "GET", fmt.Sprintf("/repos/%s/actions/jobs/%d/logs", repository, job), nil, func(answer io.Reader) (err error) {
		text, cut, err = excerpt(answer, limit)
		return err
	})
	return text, cut, err
}

// graphql sends a query. Errors beside data concern a part of it, for example
// the checks that a token may not read: the rest counts.
func (c Client) graphql(ctx context.Context, query string, variables map[string]string, data any) error {
	var answer struct {
		Data   json.RawMessage
		Errors []struct{ Type, Message string }
	}
	if err := c.send(ctx, "POST", "/graphql", map[string]any{"query": query, "variables": variables}, into(&answer)); err != nil {
		return err
	}
	var parts map[string]json.RawMessage
	_ = json.Unmarshal(answer.Data, &parts)
	some := false
	for name, part := range parts {
		some = some || name != "rateLimit" && string(part) != "null"
	}
	if some && json.Unmarshal(answer.Data, data) == nil {
		return nil
	}
	e := &Error{Problem: Refused, Status: http.StatusOK}
	if len(answer.Errors) > 0 {
		first := answer.Errors[0]
		e.Message = line(first.Message, 300)
		switch first.Type {
		case "NOT_FOUND":
			e.Problem = NotFound
		case "RATE_LIMITED":
			e.Problem, e.Until = Limited, time.Now().Add(10*time.Minute)
		}
	}
	return e
}
