package ade

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"
)

func (p *Provider) executionHistory(ctx context.Context, session Session) ([]obj, error) {
	if !nativeID(session.Native) || session.Provider != p.ID || session.Workspace != p.workspaceID || session.Project != p.projectID {
		return nil, errors.New("invalid native execution history scope")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	snapshot, snapshotErr := p.v2ExecutionSnapshot(ctx, session)
	var messages []obj
	var messageErr error
	if p.followed(session.Native) {
		messages, messageErr = p.v2ExecutionMessages(ctx, session.Native)
	}
	jobs, jobErr := p.executionJobs(ctx, session.Native)
	return append(append(snapshot, messages...), jobs...), errors.Join(snapshotErr, messageErr, jobErr)
}

func (p *Provider) v2ExecutionSnapshot(ctx context.Context, session Session) ([]obj, error) {
	response, err := p.call(ctx, http.MethodGet, p.sessionPath(session.Native), nil)
	if err != nil {
		return nil, err
	}
	info := object(p.unwrap(response))
	if info["id"] != session.Native || p.sessionDirectory(info) != p.workspace {
		return nil, errors.New("invalid native execution snapshot ownership")
	}
	clock := object(info["time"])
	started, _ := clock["busy"].(float64)
	ended, _ := clock["idle"].(float64)
	if started <= 0 {
		return nil, nil
	}
	status := str(info["outcome"])
	if executing(session.Status) && started >= ended {
		status = "running"
		ended = 0
	} else {
		switch status {
		case "succeeded", "failed", "interrupted":
			if ended < started {
				return nil, nil
			}
		default:
			status = "idle"
			if ended < started {
				return nil, nil
			}
		}
	}
	observed := started
	if ended > 0 {
		observed = ended
	}
	return []obj{v2ExecutionEvent("session.execution.snapshot", observed, obj{
		"sessionID": session.Native, "status": status, "started": started, "ended": ended,
	})}, nil
}

func v2ExecutionEvent(typ string, observed float64, data obj) obj {
	return obj{"type": typ, "source": "rest", "created": observed, "data": data}
}

func (p *Provider) v2ExecutionMessages(ctx context.Context, sessionID string) ([]obj, error) {
	// The pinned serve profile keeps message projections but leaves durable
	// event payload persistence off. Its experimental log only has a watermark.
	query := "/message?limit=32&order=desc&type=assistant"
	response, err := p.call(ctx, http.MethodGet, p.sessionPath(sessionID)+query, nil)
	if err != nil {
		return nil, err
	}
	items, ok := p.unwrap(response).([]any)
	if !ok {
		return nil, errors.New("invalid native execution message page")
	}
	slices.Reverse(items)
	var history []obj
	for _, value := range items {
		message := object(value)
		if !nativeID(message["id"]) || message["type"] != "assistant" {
			return nil, errors.New("invalid native execution assistant message")
		}
		messageID := str(message["id"])
		clock := object(message["time"])
		created, ok := clock["created"].(float64)
		if !ok {
			continue // of a run nobody saw here, so there is nothing to recover
		}
		contents, ok := message["content"].([]any)
		if !ok {
			return nil, errors.New("invalid native execution step content")
		}
		step := obj{"sessionID": sessionID, "assistantMessageID": messageID, "started": created}
		history = append(history, v2ExecutionEvent("session.step.started", created, step))
		for _, value := range contents {
			tool := object(value)
			if times := object(object(tool["state"])["time"]); tool["type"] != "tool" || tool["time"] == nil && times["start"] == nil {
				continue
			}
			events, err := v2ExecutionTool(sessionID, messageID, tool)
			if err != nil {
				return nil, err
			}
			history = append(history, events...)
		}
		finish := str(message["finish"])
		if completed, ok := clock["completed"].(float64); ok && completed >= created {
			data := obj{"sessionID": sessionID, "assistantMessageID": messageID, "finish": finish}
			if message["error"] != nil || finish == "error" || finish == "content-filter" {
				history = append(history, v2ExecutionEvent("session.step.failed", completed, data))
			} else if finish != "" {
				history = append(history, v2ExecutionEvent("session.step.ended", completed, data))
			}
		}
	}
	return history, nil
}

func v2ExecutionTool(sessionID, messageID string, tool obj) ([]obj, error) {
	clock := object(tool["time"])
	state := object(tool["state"])
	stateClock := object(state["time"])
	created, ok := clock["created"].(float64)
	if !ok {
		created, ok = stateClock["start"].(float64)
	}
	if !ok || !nativeID(tool["id"]) || !nativeID(tool["name"]) {
		return nil, errors.New("invalid native execution tool")
	}
	data := obj{"sessionID": sessionID, "assistantMessageID": messageID, "id": tool["id"], "name": tool["name"]}
	for _, key := range []string{"input", "metadata"} {
		if value, ok := state[key].(map[string]any); ok {
			data[key] = value
		}
	}
	events := []obj{v2ExecutionEvent("session.tool.input.started", created, data)}
	status := str(state["status"])
	switch status {
	case "streaming":
		return events, nil
	case "running":
		ran, ok := clock["ran"].(float64)
		if !ok {
			ran = created
		}
		return append(events, v2ExecutionEvent("session.tool.called", ran, data)), nil
	case "completed", "error":
		if ran, ok := clock["ran"].(float64); ok {
			events = append(events, v2ExecutionEvent("session.tool.called", ran, data))
		}
		completed, ok := clock["completed"].(float64)
		if !ok {
			if end, hasEnd := stateClock["end"].(float64); hasEnd {
				completed = end
			} else {
				completed = created
			}
		}
		typ := "session.tool.success"
		if status == "error" {
			typ = "session.tool.failed"
		}
		return append(events, v2ExecutionEvent(typ, completed, data)), nil
	default:
		return nil, errors.New("invalid native execution tool status")
	}
}

// withoutDeadCommands takes commands that run no more out of a list of jobs. A
// command ends with OpenCode, and once that is started again it goes on listing
// the job as running. Its list of commands is right.
func (p *Provider) withoutDeadCommands(ctx context.Context, jobs []any) []any {
	runs := func(v any) bool {
		job := object(v)
		return job["kind"] == "shell" && job["status"] == "running"
	}
	if !slices.ContainsFunc(jobs, runs) {
		return jobs
	}
	shells, err := p.runningShells(ctx)
	if err != nil {
		return jobs
	}
	return slices.DeleteFunc(jobs, func(v any) bool {
		return runs(v) && !slices.ContainsFunc(shells, func(shell obj) bool { return shell["id"] == object(v)["id"] })
	})
}

func (p *Provider) executionJobs(ctx context.Context, sessionID string) ([]obj, error) {
	if p.jobSupport != nil && p.jobSupport.Load() < 0 {
		return nil, nil
	}
	query := url.Values{"sessionID": {sessionID}, "descendants": {"false"}}
	observedAt := float64(time.Now().UnixMilli())
	response, err := p.call(ctx, http.MethodGet, "/api/experimental/job?"+query.Encode(), nil)
	if err != nil {
		if p.jobSupport != nil {
			unavailable := nativeStatus(err) == http.StatusMethodNotAllowed
			if nativeStatus(err) == http.StatusNotFound {
				// The scoped Job route can also return 404 when the session was deleted.
				value, getErr := p.call(ctx, http.MethodGet, p.sessionPath(sessionID), nil)
				unavailable = getErr == nil && object(p.unwrap(value))["id"] == sessionID
			}
			if unavailable {
				p.jobSupport.Store(-1)
				return nil, nil
			}
		}
		return nil, err
	}
	items, ok := p.unwrap(response).([]any)
	if !ok {
		return nil, errors.New("invalid native execution job list")
	}
	items = p.withoutDeadCommands(ctx, items)
	var history []obj
	ids := make([]any, 0, len(items))
	seen := map[string]bool{}
	for _, value := range items {
		job := object(value)
		id := str(job["id"])
		if job["sessionID"] != sessionID || !nativeID(id) || seen[id] {
			return nil, errors.New("invalid native execution job ownership")
		}
		switch str(job["status"]) {
		case "running", "completed", "error", "cancelled":
		default:
			return nil, errors.New("invalid native execution job status")
		}
		switch str(job["kind"]) {
		case "shell", "subagent", "image", "video", "codemode":
		default:
			return nil, errors.New("invalid native execution job kind")
		}
		clock := object(job["time"])
		observed, ok := clock["started"].(float64)
		if !ok {
			return nil, errors.New("invalid native execution job time")
		}
		if completed, ok := clock["completed"].(float64); ok {
			observed = completed
		}
		seen[id] = true
		ids = append(ids, id)
		history = append(history, v2ExecutionEvent("experimental.job.updated", observed, obj{"info": job}))
	}
	if p.jobSupport != nil {
		p.jobSupport.Store(1)
	}
	return append(history, v2ExecutionEvent("experimental.job.snapshot", observedAt, obj{"sessionID": sessionID, "ids": ids})), nil
}
