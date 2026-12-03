package ade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

const (
	nativeHandoffTag       = "ez_code_handoff"
	nativeHandoffTextMax   = 64 << 10
	nativeHandoffResultMax = 16 << 10
)

var (
	errHandoffInvalid   = errors.New("invalid Native handoff specification")
	errHandoffScope     = errors.New("Native handoff scope could not be verified")
	errHandoffStale     = errors.New("Native handoff provider generation changed")
	errHandoffRejected  = errors.New("Native rejected the handoff request")
	errHandoffUncertain = errors.New("Native handoff receipt could not be confirmed")
)

// Text is the approved context, assembled by the Daemon. The Native delivery
// layer has no source Provider handle, source credentials or implicit transcript.
type nativeHandoffSpec struct {
	TaskID          string
	Title           string
	Agent           string
	Model           string
	Text            string
	IntentAt        int64 // Durable milliseconds since Unix epoch.
	ReviewOnly      bool  `json:"ReviewOnly,omitempty"`
	AllowDelegation bool  `json:"AllowDelegation,omitempty"`
}

// Persist this alongside the job's dispatch stage. A transport failure never
// changes these identities or establishes that the Native operation did not run.
type nativeHandoffTarget struct {
	Binding string
	Session string // V1 fills this only after create acknowledgment/reconciliation.
	Message string
	Epoch   string
}

type nativeHandoffState string

const (
	handoffCreated     nativeHandoffState = "created"
	handoffQueued      nativeHandoffState = "queued"
	handoffAccepted    nativeHandoffState = "accepted"
	handoffRunning     nativeHandoffState = "running"
	handoffResultReady nativeHandoffState = "result-ready"
	handoffSucceeded   nativeHandoffState = "succeeded"
	handoffFailed      nativeHandoffState = "failed"
	handoffInterrupted nativeHandoffState = "interrupted"
)

type nativeHandoffObservation struct {
	Target    nativeHandoffTarget
	State     nativeHandoffState
	Accepted  bool
	Evidence  string
	Result    *Message
	Truncated bool
}

func handoffDigest(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (p *Provider) handoffBinding() (string, error) {
	return p.handoffBindingWithWorkspace(nil)
}

func (p *Provider) handoffBindingWithWorkspace(root *os.File) (string, error) {
	if p.ID == "" || p.workspaceID == "" || p.projectID == "" || p.epoch == "" ||
		!filepath.IsAbs(p.workspace) || !filepath.IsAbs(p.Profile) || p.Protocol != "v1" && p.Protocol != "v2" {
		return "", errHandoffScope
	}
	paths := []string{p.workspace, p.Profile}
	identity := []string{p.ID, p.Protocol, p.projectID, p.workspaceID}
	for _, path := range paths {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path {
			return "", errHandoffScope
		}
		info, err := os.Stat(resolved)
		if root != nil && path == p.workspace {
			info, err = root.Stat()
		}
		if err != nil || !info.IsDir() {
			return "", errHandoffScope
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return "", errHandoffScope
		}
		identity = append(identity, path, fmt.Sprintf("%d:%d", stat.Dev, stat.Ino))
	}
	return handoffDigest(identity), nil
}

func (p *Provider) prepareHandoff(spec nativeHandoffSpec) (nativeHandoffTarget, error) {
	if !historyMessageID(spec.TaskID) || spec.IntentAt <= 0 || spec.IntentAt >= 1<<53 ||
		spec.Title == "" || len(spec.Title) > 240 || spec.Agent == "" || spec.Model == "" ||
		strings.TrimSpace(spec.Text) == "" || len(spec.Text) > nativeHandoffTextMax ||
		!utf8.ValidString(spec.Text) || !utf8.ValidString(spec.Title) {
		return nativeHandoffTarget{}, errHandoffInvalid
	}
	binding, err := p.handoffBinding()
	if err != nil {
		return nativeHandoffTarget{}, err
	}
	fingerprint := handoffDigest([]any{binding, spec})
	target := nativeHandoffTarget{Binding: binding, Epoch: p.epoch}
	// V1 ascending identifiers reserve the first 12 hex digits for the 48-bit
	// timestamp/counter. Order this initial prompt before Native's assistant
	// reply even if acknowledgement was delayed and the child is reconciled.
	target.Message = fmt.Sprintf("msg_%012x%s", (uint64(spec.IntentAt)<<12)&((1<<48)-1), fingerprint[:14])
	if p.v2() {
		target.Session = "ses_" + fingerprint[:26]
	}
	return target, nil
}

func (p *Provider) verifyHandoffTarget(spec nativeHandoffSpec, target nativeHandoffTarget, write bool) error {
	expected, err := p.prepareHandoff(spec)
	if err != nil {
		return err
	}
	if target.Binding != expected.Binding || target.Message != expected.Message ||
		p.v2() && target.Session != expected.Session ||
		target.Session != "" && (!historyMessageID(target.Session) || !strings.HasPrefix(target.Session, "ses")) {
		return errHandoffScope
	}
	if write && (spec.ReviewOnly || spec.AllowDelegation) && !p.nativeReviewCapability().Available {
		return errReviewProfile
	}
	if write && (target.Epoch == "" || target.Epoch != p.epoch) {
		return errHandoffStale
	}
	return nil
}

func (p *Provider) verifyHandoffSession(spec nativeHandoffSpec, target nativeHandoffTarget, row obj) (nativeHandoffTarget, error) {
	binding, err := p.handoffBinding()
	if err != nil || binding != target.Binding {
		return target, errHandoffScope
	}
	id := str(row["id"])
	if !historyMessageID(id) || !strings.HasPrefix(id, "ses") ||
		target.Session != "" && target.Session != id ||
		p.sessionDirectory(row) != p.workspace ||
		object(row["metadata"])[nativeHandoffTag] != handoffDigest(spec) {
		return target, errHandoffScope
	}
	// Changing the selected agent/model after review must not silently route
	// approved context to another provider. Also fail closed for missing fields.
	if str(row["agent"]) != spec.Agent || nativeModel(row) != spec.Model {
		return target, errHandoffScope
	}
	if key, rules := p.workflowSessionPolicy(spec); len(rules) != 0 {
		if handoffDigest(row[key]) != handoffDigest(rules) {
			return target, errHandoffScope
		}
	}
	target.Session, target.Epoch = id, p.epoch
	return target, nil
}

func (p *Provider) handoffSession(ctx context.Context, spec nativeHandoffSpec, target nativeHandoffTarget) (obj, nativeHandoffTarget, error) {
	if target.Session == "" {
		return nil, target, errHandoffUncertain
	}
	value, err := p.call(ctx, http.MethodGet, p.sessionPath(target.Session), nil)
	if err != nil {
		return nil, target, errHandoffUncertain
	}
	row := object(p.unwrap(value))
	target, err = p.verifyHandoffSession(spec, target, row)
	return row, target, err
}

func handoffWriteError(err error) error {
	switch nativeStatus(err) {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
		return errHandoffRejected
	default:
		return errHandoffUncertain
	}
}

// Call only after persisting create intent. An uncertain V1 result must be
// reconciled using recoverHandoffSession; it is unsafe to repeat creation.
func (p *Provider) createHandoff(ctx context.Context, spec nativeHandoffSpec, target nativeHandoffTarget) (nativeHandoffTarget, error) {
	if err := p.verifyHandoffTarget(spec, target, true); err != nil {
		return target, err
	}
	if !p.v2() && target.Session != "" {
		_, verified, err := p.handoffSession(ctx, spec, target)
		return verified, err
	}
	modelProvider, model, ok := strings.Cut(spec.Model, "/")
	catalog := p.choices()
	if !ok || modelProvider == "" || model == "" || !slices.Contains(catalog.agents, spec.Agent) ||
		!slices.Contains(catalog.models, spec.Model) {
		return target, errHandoffInvalid
	}
	input := obj{"title": spec.Title, "agent": spec.Agent, "model": obj{"id": model, "providerID": modelProvider},
		"metadata": obj{nativeHandoffTag: handoffDigest(spec)}}
	if key, rules := p.workflowSessionPolicy(spec); len(rules) != 0 {
		input[key] = rules
	}
	if p.v2() {
		input["id"] = target.Session
		input["location"] = obj{"directory": p.workspace}
	}
	value, err := p.call(ctx, http.MethodPost, p.path("/session", "/api/session"), input)
	if err != nil {
		return target, handoffWriteError(err)
	}
	return p.verifyHandoffSession(spec, target, object(p.unwrap(value)))
}

func (p *Provider) recoverHandoffSession(ctx context.Context, spec nativeHandoffSpec, target nativeHandoffTarget) (nativeHandoffTarget, error) {
	if err := p.verifyHandoffTarget(spec, target, false); err != nil {
		return target, err
	}
	if target.Session != "" {
		_, verified, err := p.handoffSession(ctx, spec, target)
		return verified, err
	}
	// V1 does not accept a caller-supplied session ID. Scan only the registered
	// directory with a finite page budget and never infer absence from a scan.
	query := url.Values{"directory": {p.workspace}, "limit": {"100"}, "archived": {"true"}}
	cursors := map[string]bool{}
	var found *nativeHandoffTarget
	marker := handoffDigest(spec)
	for page := 0; page < 5; page++ {
		rows, next, err := p.v1ImportPage(ctx, query)
		if err != nil {
			return target, errHandoffUncertain
		}
		for _, raw := range rows {
			row := object(raw)
			if object(row["metadata"])[nativeHandoffTag] != marker {
				continue
			}
			match, err := p.verifyHandoffSession(spec, target, row)
			if err != nil {
				return target, err
			}
			if found != nil && found.Session != match.Session {
				return target, errHandoffScope
			}
			found = &match
		}
		if next == "" {
			if found != nil {
				return *found, nil
			}
			break
		}
		if cursors[next] {
			break
		}
		cursors[next] = true
		query.Del("start")
		query.Set("cursor", next)
		query.Set("limit", "100")
	}
	return target, errHandoffUncertain
}

// Call only after persisting the first prompt attempt. A previously accepted
// ID is recognized by an exact read, but an unseen V1 attempt must never be
// resent by a recovery worker.
func (p *Provider) sendHandoff(ctx context.Context, spec nativeHandoffSpec, target nativeHandoffTarget) (nativeHandoffObservation, error) {
	reading := nativeHandoffObservation{Target: target}
	if err := p.verifyHandoffTarget(spec, target, true); err != nil {
		return reading, err
	}
	_, verified, err := p.handoffSession(ctx, spec, target)
	if err != nil {
		return reading, err
	}
	reading.Target = verified
	if existing, state, err := p.handoffReceipt(ctx, spec, verified); err != nil || existing != nil {
		if existing != nil && err == nil {
			reading.State, reading.Accepted, reading.Evidence = state, true, p.handoffEvidence(state)
		}
		return reading, err
	}
	found, err := p.checkHandoffTranscript(ctx, spec, verified, false)
	if err != nil {
		return reading, err
	}
	if found {
		reading.State, reading.Accepted, reading.Evidence = handoffAccepted, true, "native.message"
		return reading, nil
	}
	if err := p.handoffReservedInbox(ctx, verified); err != nil {
		return reading, err
	}
	modelProvider, model, _ := strings.Cut(spec.Model, "/")
	body := obj{"id": target.Message, "text": spec.Text, "delivery": "queue", "metadata": obj{nativeHandoffTag: handoffDigest(spec)}}
	if !p.v2() {
		body = obj{"messageID": target.Message, "parts": []obj{{"type": "text", "text": spec.Text}},
			"agent": spec.Agent, "model": obj{"providerID": modelProvider, "modelID": model}}
	}
	value, err := p.call(ctx, http.MethodPost, p.sessionPath(target.Session)+p.path("/prompt_async", "/prompt"), body)
	if err != nil {
		return reading, handoffWriteError(err)
	}
	if p.v2() && !handoffInboxMatch(object(p.unwrap(value)), spec, target) {
		return reading, errHandoffUncertain
	}
	reading.State, reading.Accepted, reading.Evidence = handoffAccepted, true, "native.prompt"
	return reading, nil
}

func (p *Provider) handoffEvidence(state nativeHandoffState) string {
	if state == handoffQueued {
		return "native.inbox"
	}
	return "native.message"
}

func handoffInboxMatch(item obj, spec nativeHandoffSpec, target nativeHandoffTarget) bool {
	payload := object(item["payload"])
	return item["id"] == target.Message && item["sessionID"] == target.Session &&
		item["type"] == "user" && payload["text"] == spec.Text &&
		object(payload["metadata"])[nativeHandoffTag] == handoffDigest(spec)
}

func (p *Provider) handoffMessageMatch(row obj, spec nativeHandoffSpec, target nativeHandoffTarget) bool {
	if p.historyItemID(row, target.Session) != target.Message {
		return false
	}
	message, visible := p.messageProjection(row)
	if !visible || message.Role != "user" || message.Text != spec.Text {
		return false
	}
	return !p.v2() || object(row["metadata"])[nativeHandoffTag] == handoffDigest(spec)
}

func (p *Provider) handoffReceipt(ctx context.Context, spec nativeHandoffSpec, target nativeHandoffTarget) (obj, nativeHandoffState, error) {
	base := p.sessionPath(target.Session)
	readMessage := func() (obj, bool, error) {
		value, err := p.call(ctx, http.MethodGet, base+"/message/"+url.PathEscape(target.Message), nil)
		if nativeStatus(err) == http.StatusNotFound {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, errHandoffUncertain
		}
		row := object(p.unwrap(value))
		if !p.handoffMessageMatch(row, spec, target) {
			return nil, false, errHandoffScope
		}
		return row, true, nil
	}
	if row, ok, err := readMessage(); ok || err != nil {
		return row, handoffAccepted, err
	}
	if !p.v2() {
		return nil, handoffCreated, nil
	}
	value, err := p.call(ctx, http.MethodGet, base+"/inbox", nil)
	if err != nil {
		return nil, handoffCreated, errHandoffUncertain
	}
	items, ok := p.unwrap(value).([]any)
	if !ok {
		return nil, handoffCreated, errHandoffUncertain
	}
	for _, raw := range items {
		row := object(raw)
		if row["id"] == target.Message {
			if !handoffInboxMatch(row, spec, target) {
				return nil, handoffCreated, errHandoffScope
			}
			return row, handoffQueued, nil
		}
	}
	// It may have moved from the inbox to the transcript between the reads.
	if row, ok, err := readMessage(); ok || err != nil {
		return row, handoffAccepted, err
	}
	return nil, handoffCreated, nil
}
