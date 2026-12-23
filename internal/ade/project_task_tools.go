package ade

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"ez-code/internal/tasks"
)

// An agent reaches the tasks and notes of its Project through tools that
// internal/tasks defines and answers. This file says for which session, and so
// for which Project, a call is made. OpenCode calls through ez-code's plugin
// (nativeProjectTool), OMP through the MCP bridge, and Pi through ez-code's
// extension, which uses the bridge as well.

var (
	errTasksUnavailable = errors.New("The tasks and notes of this project cannot be reached right now. Go on without them.")
	errTasksReadOnly    = errors.New("This session only reviews: it may read tasks and notes and change none. Say in your answer what should be changed.")
)

// nativeToolRequest is what OpenCode's plugin sends for one call of a tool.
type nativeToolRequest struct {
	Session   string          `json:"session"`
	Message   string          `json:"message"`
	Call      string          `json:"call,omitempty"`
	Directory string          `json:"directory,omitempty"`
	Tool      string          `json:"tool"`
	Input     json.RawMessage `json:"input"`
}

func projectTool(name string) (tasks.Tool, bool) {
	for _, tool := range tasks.Tools() {
		if tool.Name == name {
			return tool, true
		}
	}
	return tasks.Tool{}, false
}

func validNativeTool(r nativeToolRequest) bool {
	return historyMessageID(r.Session) && historyMessageID(r.Message) &&
		surfaceText(r.Call, 240, false) && (r.Call == "" || surfaceLabel(r.Call)) &&
		surfaceText(r.Directory, 4095, false)
}

func (b *surfaceBroker) nativeProjectTool(w http.ResponseWriter, r *http.Request, p *Provider, _ string) {
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(4 * time.Second))
	var request nativeToolRequest
	err := readSurfaceJSON(w, r, surfaceNativeLimit, &request)
	_ = controller.SetReadDeadline(time.Time{})
	tool, known := projectTool(request.Tool)
	if err != nil || !known || !validNativeTool(request) {
		surfaceValidationError(w, err)
		return
	}
	owner, release, ok := b.nativeOwner(w, r, p, request.Session, request.Directory)
	if !ok {
		return
	}
	defer release()
	verification, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	_, err = p.verifySurfaceCall(verification, owner, request.Message, request.Call, tool.Name)
	cancel()
	if err != nil {
		http.Error(w, "the call could not be confirmed", http.StatusConflict)
		return
	}
	// A refusal says what the agent may do instead: it is an answer, too.
	text, err := b.runProjectTool(r.Context(), owner, tool, request.Input)
	if err != nil {
		text = err.Error()
	}
	writeJSON(w, obj{"text": text})
}

// mcpProjectTools is the same for the MCP bridge.
func mcpProjectTools() []bridgeTool {
	list := []bridgeTool{}
	for _, tool := range tasks.Tools() {
		list = append(list, bridgeTool{mcp.Tool{
			Name: tool.Name, Description: tool.Description, InputSchema: tool.Input,
			Annotations: &mcp.ToolAnnotations{ReadOnlyHint: !tool.Writes},
		}, func(b *surfaceBroker, ctx context.Context, bind mcpBinding, args json.RawMessage) (string, error) {
			owner, release, err := b.mcpOwner(bind, "")
			if err != nil {
				return "", err
			}
			defer release()
			return b.runProjectTool(ctx, owner, tool, args)
		}})
	}
	return list
}

// runProjectTool answers a call of the session owner, whose Project the caller
// holds. An error is a sentence for the agent.
func (b *surfaceBroker) runProjectTool(ctx context.Context, owner surfaceOwner, tool tasks.Tool, input json.RawMessage) (string, error) {
	s := b.state
	s.mu.Lock()
	kept, project, readOnly := s.tasks, s.projects[owner.Project], b.readOnlyLocked(owner)
	// An agent that another one sent out acts for the session the user knows,
	// and may do no more than that one.
	speaker := s.sessions[owner.Session]
	for parent := range s.above(speaker) {
		speaker = parent
		readOnly = readOnly || b.readOnlyLocked(surfaceOwner{Project: parent.Project, Workspace: parent.Workspace, StorageScope: parent.StorageScope, Session: parent.Key})
	}
	s.mu.Unlock()
	if kept == nil {
		return "", errTasksUnavailable
	}
	if tool.Writes {
		if readOnly {
			return "", errTasksReadOnly
		}
		// No request of a browser: counted as one, so that a rollback does not
		// put the registry back over it.
		leave, err := kept.admission.enter(ctx)
		if err != nil {
			return "", errTasksUnavailable
		}
		defer leave()
	}
	place, err := kept.place(ctx, project.ID)
	if err != nil {
		return "", errTasksUnavailable
	}
	by := tasks.Actor{Kind: tasks.Agent, Session: speaker.storedKey(), Label: speaker.Title}
	text, err := kept.store.Call(ctx, place, project.Name, by, tool.Name, input)
	return text, taskToolError(err)
}

// taskToolError is what an agent is told of err.
func taskToolError(err error) error {
	var refusal *tasks.Refusal
	if err == nil || errors.As(err, &refusal) {
		return err // the text of a refusal is the one for a model
	}
	return errTasksUnavailable
}
