package ade

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

const reviewHeading = "Current workspace Git changes\n"

var errNoReviewChanges = errors.New("리뷰할 Git 변경 내역이 없습니다. 변경 후 다시 시도하세요.")

var errReadOnlyReview = errors.New("고정 Native의 읽기 전용 리뷰 권한 또는 작업 경로를 확인할 수 없습니다")

func (s *State) loadReadOnlyReviews() error {
	rows, err := s.registry.db.Query("SELECT project,workspace,session FROM read_only_reviews")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k archiveKey
		if err := rows.Scan(&k.Project, &k.Workspace, &k.Session); err != nil {
			return err
		}
		s.reviews[k] = true
	}
	return rows.Err()
}

func (s *State) reserveReview(ctx context.Context, k archiveKey) error {
	if _, err := s.registry.db.ExecContext(ctx, "INSERT INTO read_only_reviews(project,workspace,session) VALUES(?,?,?)", k.Project, k.Workspace, k.Session); err != nil {
		return err
	}
	s.mu.Lock()
	s.reviews[k] = true
	s.mu.Unlock()
	return nil
}

func (p *Provider) supportsReadOnlyReview() bool {
	if p.Protocol == protocolOMPACP {
		return slices.Contains(p.choices().agents, "plan")
	}
	if p.Protocol == protocolPiRPC {
		return true
	}
	if p.Protocol == protocolClaude {
		return false // the user's own hooks and MCP servers run in every chat
	}
	if p.Protocol == protocolCodex || plainACP(p.Protocol) {
		return false // its sandbox/ACP protocol does not guarantee tool denial
	}
	if p.Protocol != "" && p.Protocol != protocolOpenCodeV2 {
		return false
	}
	return p.securityBoundaryTrusted()
}

func readOnlyPolicy(session obj) bool {
	rules := rows(session["permissions"])
	if len(rules) != 1 || object(session["metadata"])["ezCodeReadOnlyReview"] != true {
		return false
	}
	rule := object(rules[0])
	return rule["action"] == "*" && rule["resource"] == "*" && rule["effect"] == "deny"
}

// reviewSession refuses a session that Native does not hold to reading.
func (p *Provider) reviewSession(ctx context.Context, id string) error {
	raw, err := p.call(ctx, http.MethodGet, p.sessionPath(id), nil)
	m := object(p.unwrap(raw))
	if err != nil || !p.supportsReadOnlyReview() || m["id"] != id || p.sessionDirectory(m) != p.workspace || !readOnlyPolicy(m) {
		return errReadOnlyReview
	}
	return nil
}

// reviewFile is the one file a review session is given.
func reviewFile(text string) promptAttachment {
	return promptAttachment{Name: "workspace-review.diff", Mime: "text/plain", Data: base64.StdEncoding.EncodeToString([]byte(text))}
}

const reviewBudget = 96 << 10

// Native receives a bounded snapshot as data, so reviewing a diff needs no
// filesystem, shell, plugin or delegation tool permission in the model session.
func (p *Provider) reviewEvidence(ctx context.Context, id string) (promptAttachment, error) {
	if err := p.reviewSession(ctx, id); err != nil {
		return promptAttachment{}, err
	}
	root, err := openWorkspaceRoot(p.workspace)
	if err != nil {
		return promptAttachment{}, err
	}
	defer root.Close()
	ctx, cancel := context.WithTimeout(ctx, gitReadTimeout)
	defer cancel()
	g, ok, err := discoverGit(ctx, root)
	if err != nil || !ok {
		return promptAttachment{}, errors.New("등록된 Git 작업 경로를 읽을 수 없습니다")
	}
	state, err := g.status(ctx)
	if err != nil {
		return promptAttachment{}, err
	}
	const budget = reviewBudget
	var text strings.Builder
	text.WriteString(reviewHeading)
	truncated := state.Truncated
	for i, c := range state.Changes {
		if i >= 32 || text.Len() >= budget {
			truncated = true
			break
		}
		for _, side := range []string{"staged", "unstaged"} {
			if (side == "staged" && c.Staged == "") || (side == "unstaged" && c.Unstaged == "") {
				continue
			}
			diff, err := g.diff(ctx, c.Path, side)
			if err != nil {
				return promptAttachment{}, err
			}
			fmt.Fprintf(&text, "\n%s %q\n", side, c.Path)
			if diff.Binary {
				text.WriteString("[binary]\n")
				continue
			}
			remain := budget - text.Len()
			if remain <= 0 {
				truncated = true
				break
			}
			if len(diff.Diff) > remain {
				text.WriteString(strings.ToValidUTF8(diff.Diff[:remain], ""))
				truncated = true
				break
			}
			text.WriteString(diff.Diff)
			truncated = truncated || diff.Truncated
		}
	}
	if isAgentProtocol(p.Protocol) && text.Len() == len(reviewHeading) {
		return promptAttachment{}, errNoReviewChanges
	}
	if truncated {
		text.WriteString("\n[Diff truncated]\n")
	}
	return reviewFile(text.String()), nil
}
