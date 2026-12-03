package ade

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
)

type nativeHandoffCancel struct {
	Target      nativeHandoffTarget
	Requested   bool // Native acknowledged the action; settlement requires observation.
	Interrupted bool // V2 reports whether cancel reached a live execution.
}

func (p *Provider) observeHandoff(ctx context.Context, spec nativeHandoffSpec, target nativeHandoffTarget) (nativeHandoffObservation, error) {
	read := nativeHandoffObservation{Target: target}
	if err := p.verifyHandoffTarget(spec, target, false); err != nil {
		return read, err
	}
	if target.Session == "" {
		var err error
		target, err = p.recoverHandoffSession(ctx, spec, target)
		if err != nil {
			return read, err
		}
	}
	_, verified, err := p.handoffSession(ctx, spec, target)
	if err != nil {
		return read, err
	}
	receipt, state, err := p.handoffReceipt(ctx, spec, verified)
	read.Target, read.State = verified, state
	if err != nil {
		return read, err
	}
	if receipt == nil {
		read.Evidence = "native.session"
		return read, nil
	}
	read.Accepted, read.Evidence = true, p.handoffEvidence(state)
	if state == handoffQueued {
		return read, nil
	}
	// A handoff owns a newly created child. No unrelated user turn may turn
	// its latest session outcome into this workflow's outcome.
	if _, err := p.checkHandoffTranscript(ctx, spec, verified, true); err != nil {
		return read, err
	}
	activity, err := p.activity(ctx)
	if err != nil {
		return read, errHandoffUncertain
	}
	if executing(activity[verified.Session]) {
		read.State, read.Evidence = handoffRunning, "native.activity"
		return read, nil
	}
	if p.v2() {
		return p.observeV2HandoffResult(ctx, spec, read, receipt)
	}
	return p.observeV1HandoffResult(ctx, read)
}

func handoffTime(row obj, field string) float64 {
	value, _ := object(row["time"])[field].(float64)
	return value
}

func (p *Provider) observeV2HandoffResult(ctx context.Context, spec nativeHandoffSpec, read nativeHandoffObservation, receipt obj) (nativeHandoffObservation, error) {
	row, _, err := p.handoffSession(ctx, spec, read.Target)
	if err != nil {
		return read, err
	}
	idle, created := handoffTime(row, "idle"), handoffTime(receipt, "created")
	if created <= 0 || idle < created || idle < handoffTime(row, "busy") {
		return read, nil
	}
	switch nativeHandoffState(str(row["outcome"])) {
	case handoffInterrupted:
		read.State = handoffInterrupted
	case handoffFailed:
		read.State = handoffFailed
	case handoffSucceeded:
		read.State = handoffSucceeded
	default:
		return read, nil
	}
	value, err := p.call(ctx, http.MethodGet, p.sessionPath(read.Target.Session)+"/message?type=assistant&order=desc&limit=20", nil)
	if err != nil {
		return read, errHandoffUncertain
	}
	messages, ok := p.unwrap(value).([]any)
	if !ok {
		return read, errHandoffUncertain
	}
	var final obj
	for _, raw := range messages {
		assistant := object(raw)
		if p.historyItemID(assistant, read.Target.Session) == "" || assistant["type"] != "assistant" {
			return read, errHandoffScope
		}
		stamp := handoffTime(assistant, "created")
		if stamp >= created && stamp <= idle && (final == nil || handoffTime(final, "created") < stamp) {
			final = assistant
		}
	}
	if final != nil && handoffTime(final, "completed") >= handoffTime(final, "created") {
		read = p.withHandoffResult(read, final)
	}
	read.Evidence = "native.session.outcome"
	return read, nil
}

func (p *Provider) observeV1HandoffResult(ctx context.Context, read nativeHandoffObservation) (nativeHandoffObservation, error) {
	value, err := p.call(ctx, http.MethodGet, p.sessionPath(read.Target.Session)+"/message?limit=64", nil)
	if err != nil {
		return read, errHandoffUncertain
	}
	messages, ok := value.([]any)
	if !ok {
		return read, errHandoffUncertain
	}
	var final obj
	var youngest struct {
		stamp float64
		id    string
	}
	for _, raw := range messages {
		message := object(raw)
		id := p.historyItemID(message, read.Target.Session)
		if id == "" {
			return read, errHandoffScope
		}
		info := object(message["info"])
		if info["role"] != "assistant" || info["parentID"] != read.Target.Message || info["summary"] == true {
			continue
		}
		stamp := handoffTime(info, "created")
		if stamp > youngest.stamp || stamp == youngest.stamp && cmp.Compare(id, youngest.id) > 0 {
			youngest.stamp, youngest.id, final = stamp, id, message
		}
	}
	info := object(final["info"])
	if handoffTime(info, "completed") <= 0 || handoffTime(info, "completed") < handoffTime(info, "created") {
		return read, nil
	}
	if failure := object(info["error"]); failure != nil {
		switch str(failure["name"]) {
		case "MessageAbortedError", "AbortError":
			read.State = handoffInterrupted
		default:
			read.State = handoffFailed
		}
	} else {
		switch str(info["finish"]) {
		case "stop", "length":
			// V1 idle carries no success outcome. This is a finalized assistant
			// result attached to the admitted message, not inferred run success.
			read.State = handoffResultReady
		case "error", "content-filter":
			read.State = handoffFailed
		default:
			return read, nil
		}
	}
	read.Evidence = "native.assistant"
	return p.withHandoffResult(read, final), nil
}

func (p *Provider) withHandoffResult(read nativeHandoffObservation, row obj) nativeHandoffObservation {
	message, visible := p.messageProjection(row)
	if !visible || message.Role != "assistant" || !historyMessageID(message.ID) {
		return read
	}
	if len(message.Text) > nativeHandoffResultMax {
		prefix := message.Text[:nativeHandoffResultMax]
		for !utf8.ValidString(prefix) && len(prefix) > 0 {
			prefix = prefix[:len(prefix)-1]
		}
		message.Text, read.Truncated = prefix, true
	}
	read.Result = &message
	return read
}

func (p *Provider) checkHandoffTranscript(ctx context.Context, spec nativeHandoffSpec, target nativeHandoffTarget, delivered bool) (bool, error) {
	path := p.sessionPath(target.Session) + "/message"
	path += p.path("?limit=64", "?type=user&limit=2")
	value, err := p.call(ctx, http.MethodGet, path, nil)
	if err != nil {
		return false, errHandoffUncertain
	}
	messages, ok := p.unwrap(value).([]any)
	if !ok {
		return false, errHandoffUncertain
	}
	found := false
	for _, raw := range messages {
		row := object(raw)
		if p.historyItemID(row, target.Session) == "" {
			return false, errHandoffScope
		}
		role := str(row["type"])
		if !p.v2() {
			role = str(object(row["info"])["role"])
		}
		if role == "user" {
			if !p.handoffMessageMatch(row, spec, target) || found {
				return false, errHandoffScope
			}
			found = true
		}
	}
	if p.v2() && delivered && !found {
		return false, errHandoffUncertain
	}
	return found, nil
}

func (p *Provider) cancelHandoff(ctx context.Context, spec nativeHandoffSpec, target nativeHandoffTarget) (nativeHandoffCancel, error) {
	ack := nativeHandoffCancel{Target: target}
	if err := p.verifyHandoffTarget(spec, target, true); err != nil {
		return ack, err
	}
	_, verified, err := p.handoffSession(ctx, spec, target)
	if err != nil {
		return ack, err
	}
	ack.Target = verified
	if _, err := p.checkHandoffTranscript(ctx, spec, verified, false); err != nil {
		return ack, err
	}
	path := p.sessionPath(target.Session)
	if p.v2() {
		if err := p.handoffReservedInbox(ctx, verified); err != nil {
			return ack, err
		}
		// Idempotently cancel this exact queued item first. If it moved into
		// execution meanwhile, interrupt the dedicated owned child below.
		if _, err := p.call(ctx, http.MethodDelete, path+"/inbox/"+url.PathEscape(target.Message), nil); err != nil {
			return ack, handoffWriteError(err)
		}
	}
	value, err := p.call(ctx, http.MethodPost, path+p.path("/abort", "/interrupt"), nil)
	if err != nil {
		return ack, handoffWriteError(err)
	}
	if p.v2() {
		interrupted, ok := object(value)["interrupted"].(bool)
		if !ok {
			return ack, errHandoffUncertain
		}
		ack.Interrupted = interrupted
	}
	ack.Requested = true
	return ack, nil
}

func (p *Provider) handoffReservedInbox(ctx context.Context, target nativeHandoffTarget) error {
	if !p.v2() {
		return nil
	}
	value, err := p.call(ctx, http.MethodGet, p.sessionPath(target.Session)+"/inbox", nil)
	if err != nil {
		return errHandoffUncertain
	}
	inbox, ok := p.unwrap(value).([]any)
	if !ok {
		return errHandoffUncertain
	}
	if slices.ContainsFunc(inbox, func(item any) bool {
		id := str(object(item)["id"])
		return strings.TrimSpace(id) == "" || id != target.Message
	}) {
		return errHandoffScope
	}
	return nil
}
