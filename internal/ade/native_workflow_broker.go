package ade

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"
)

const nativeWorkflowRequestLimit = 32 << 10

type nativeWorkflowRequest struct {
	Session   string          `json:"session"`
	Message   string          `json:"message"`
	Directory string          `json:"directory"`
	Call      string          `json:"call"`
	Document  json.RawMessage `json:"document"`
}

type nativeWorkflowIssuer struct {
	Spec   nativeHandoffSpec
	Target nativeHandoffTarget
}

type nativeWorkflowCall struct {
	Epoch   string
	Message string
	ID      string
}

// The scheduler looks up an active child under the caller's exact registered
// scope. Proposals use a durable receipt for the issuer and call identity.
type nativeWorkflowAdmission struct {
	lookup  func(context.Context, *Provider, string) (nativeWorkflowIssuer, error)
	propose func(context.Context, *Provider, nativeWorkflowIssuer, nativeWorkflowCall, nativeDelegationRequest) (string, error)
}

func (b *surfaceBroker) registerNativeWorkflowRoutes(mux *http.ServeMux, p *Provider, secret string, admission nativeWorkflowAdmission) {
	slots := make(chan struct{}, 4)
	mux.Handle("POST /native/review", b.nativeWorkflowHandler(p, secret, admission, slots, false))
	mux.Handle("POST /native/delegate", b.nativeWorkflowHandler(p, secret, admission, slots, true))
}

func (b *surfaceBroker) nativeWorkflowHandler(p *Provider, secret string, admission nativeWorkflowAdmission, slots chan struct{}, delegation bool) http.Handler {
	epoch := p.epoch
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !b.nativePeer(p, r, secret, epoch) {
			http.Error(w, "unauthorized workflow request", http.StatusUnauthorized)
			return
		}
		if !p.workflowTools || admission.lookup == nil || delegation && admission.propose == nil {
			http.Error(w, "workflow capability unavailable", http.StatusServiceUnavailable)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "workflow request limit reached", http.StatusTooManyRequests)
			return
		}
		select {
		case b.native <- struct{}{}:
			defer func() { <-b.native }()
		default:
			http.Error(w, "workflow request limit reached", http.StatusTooManyRequests)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(time.Now().Add(4 * time.Second))
		var req nativeWorkflowRequest
		err := readSurfaceJSON(w, r, nativeWorkflowRequestLimit, &req)
		_ = controller.SetReadDeadline(time.Time{})
		if err != nil || !validNativeWorkflowOrigin(req) {
			surfaceValidationError(w, err)
			return
		}
		owner, current, release, ok := b.acquireOwner(p.ID + "~" + req.Session)
		if !ok {
			http.NotFound(w, r)
			return
		}
		defer release()
		if current != p || owner.Directory != req.Directory {
			http.NotFound(w, r)
			return
		}
		scoped := p.inWorkspace(owner.Project, Workspace{ID: owner.Workspace, Directory: owner.Directory})
		issuer, err := admission.lookup(ctx, scoped, req.Session)
		if err != nil || issuer.Target.Session != req.Session || issuer.Target.Epoch != epoch ||
			delegation && !issuer.Spec.AllowDelegation || !delegation && !issuer.Spec.ReviewOnly ||
			scoped.verifyHandoffTarget(issuer.Spec, issuer.Target, true) != nil {
			http.Error(w, "workflow scope denied", http.StatusForbidden)
			return
		}
		tool := "ez_review"
		if delegation {
			tool = "ez_delegate"
		}
		if err := scoped.verifyWorkflowCall(ctx, issuer, req, tool); err != nil || !b.nativePeer(p, r, secret, epoch) {
			http.Error(w, "workflow tool call could not be confirmed", http.StatusConflict)
			return
		}
		var text string
		if delegation {
			in, err := parseNativeWorkflowDocument[nativeDelegationRequest](req.Document)
			if err != nil || validateNativeDelegation(in) != nil {
				http.Error(w, "invalid delegation request", http.StatusBadRequest)
				return
			}
			text, err = admission.propose(ctx, scoped, issuer, nativeWorkflowCall{Epoch: epoch, Message: req.Message, ID: req.Call}, in)
			if err != nil {
				http.Error(w, "delegation proposal unavailable", http.StatusConflict)
				return
			}
			encoded, err := json.Marshal(text)
			if err != nil || !surfaceText(text, 4096, true) || len(encoded) >= reviewOutputLimit || text == "" {
				text = "The app recorded a delegation proposal for user approval."
			}
		} else {
			in, err := parseNativeWorkflowDocument[nativeReviewRequest](req.Document)
			if err != nil {
				http.Error(w, "invalid review request", http.StatusBadRequest)
				return
			}
			root, err := scoped.pinWorkflowReviewRoot(issuer.Target)
			if err != nil {
				http.Error(w, "workflow directory could not be confirmed", http.StatusConflict)
				return
			}
			defer root.Close()
			text, err = runNativeWorkspaceReviewAt(ctx, root, in)
			if err != nil {
				http.Error(w, "review request unavailable", http.StatusBadRequest)
				return
			}
		}
		if ctx.Err() == nil {
			_ = controller.SetWriteDeadline(time.Now().Add(3 * time.Second))
			writeJSON(w, obj{"text": text})
		}
	})
}

func parseNativeWorkflowDocument[T any](document json.RawMessage) (T, error) {
	var parsed T
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&parsed)
	return parsed, err
}

func validNativeWorkflowOrigin(req nativeWorkflowRequest) bool {
	return historyMessageID(req.Session) && historyMessageID(req.Message) &&
		surfaceLabel(req.Call) &&
		req.Directory != "" && surfaceText(req.Directory, 4095, false)
}

func (p *Provider) verifyWorkflowCall(ctx context.Context, issuer nativeWorkflowIssuer, req nativeWorkflowRequest, tool string) error {
	if _, _, err := p.handoffSession(ctx, issuer.Spec, issuer.Target); err != nil {
		return err
	}
	message, err := p.nativeMessage(ctx, req.Session, req.Message)
	if err != nil {
		return err
	}
	role, parts := object(message["info"])["role"], rows(message["parts"])
	if p.v2() {
		role, parts = message["type"], rows(message["content"])
	}
	if role != "assistant" {
		return errors.New("workflow callback message is not an assistant message")
	}
	if p.v2() {
		if approved, err := p.checkHandoffTranscript(ctx, issuer.Spec, issuer.Target, true); err != nil || !approved {
			return errHandoffScope
		}
	} else {
		if object(message["info"])["parentID"] != issuer.Target.Message {
			return errHandoffScope
		}
		if _, state, err := p.handoffReceipt(ctx, issuer.Spec, issuer.Target); err != nil || state != handoffAccepted {
			return errHandoffScope
		}
	}
	matches := 0
	for _, raw := range parts {
		part := object(raw)
		if part["type"] == "tool" && part[p.path("tool", "name")] == tool &&
			part[p.path("callID", "id")] == req.Call && object(part["state"])["status"] == "running" {
			matches++
		}
	}
	if matches != 1 {
		return errors.New("workflow callback tool call is not uniquely running")
	}
	return nil
}

func (p *Provider) pinWorkflowReviewRoot(target nativeHandoffTarget) (*os.File, error) {
	root, err := openWorkspaceRoot(p.workspace)
	if err != nil {
		return nil, err
	}
	// Include the descriptor's actual inode in the same scope digest used
	// when persisting the task intent. No later request reopens this directory.
	binding, err := p.handoffBindingWithWorkspace(root)
	if err != nil || binding != target.Binding {
		root.Close()
		return nil, errHandoffScope
	}
	return root, nil
}
