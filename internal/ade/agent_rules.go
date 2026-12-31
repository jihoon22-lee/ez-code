package ade

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
)

// The rules that made OpenCode ask.
//
// OpenCode goes through the rules of the agent, which has those of the user's and
// the repository's configuration in it, and then through the session's. The last
// that matches decides, and without one it asks. The question does not say which
// rule that was, so the Daemon looks again before it answers one by itself
// (attention_auto.go). Seen in 2.2.5 to 2.6.7.

// errRulesUnknown: nobody can tell them for this request. With any other error
// they are not known yet.
var (
	errRulesUnknown = errors.New("the rules of the agent are not known")
	errNotLoaded    = errors.New("the workspace is still being loaded")
)

// askingRules are the rules a request of OpenCode went through, in their order:
// all of them, and those of others than ez-code.
func (s *State) askingRules(ctx context.Context, p *Provider, who asker, req AttentionRequest) (all, others []scopeRule, err error) {
	agent, err := p.calledBy(ctx, req.toolCall())
	if err != nil {
		return nil, nil, err
	}
	listed, err := p.located(ctx, "/api/agent")
	if err != nil {
		return nil, nil, err
	}
	at := slices.IndexFunc(listed, func(v any) bool { return object(v)["id"] == agent })
	if at < 0 {
		return nil, nil, errRulesUnknown
	}
	for _, rule := range rows(object(listed[at])["permissions"]) {
		all = append(all, scopeRuleOf(rule))
	}
	raw, err := p.call(ctx, http.MethodGet, p.sessionPath(req.Native), nil)
	if err != nil {
		return nil, nil, err
	}
	info := object(p.unwrap(raw))
	if str(info["id"]) != req.Native || p.sessionDirectory(info) != p.workspace {
		return nil, nil, errRulesUnknown
	}
	session := readScopeSession(info)
	// The session of a subagent begins with the rules of the one that started it,
	// so it can have a block from before the user allowed something.
	s.mu.Lock()
	registry := s.scopeRegistryLocked()
	s.mu.Unlock()
	ours := slices.Concat(s.projectScopeRules(p, who.row), scopeRules(registry, who.row.Project, scopeAccess{}))
	others = slices.Clone(all)
	for _, rule := range session.foreign(nil, ours) {
		if rule := scopeRuleOf(rule); !slices.Contains(ours, rule) {
			others = append(others, rule)
		}
	}
	return append(all, session.view...), others, nil
}

// calledBy is the agent whose model used a tool.
func (p *Provider) calledBy(ctx context.Context, call toolCall) (string, error) {
	if known := p.calls.get(call); known.agent != "" {
		return known.agent, nil
	}
	if call.id == "" || !historyMessageID(call.message) {
		return "", errRulesUnknown
	}
	message, err := p.nativeMessage(ctx, call.session, call.message)
	if err != nil {
		return "", err
	}
	agent := str(message["agent"])
	if agent == "" {
		return "", errRulesUnknown
	}
	p.calls.change(call, func(known *calledTool) { known.agent = agent })
	return agent, nil
}

// otherPlugins reports whether a plugin that is neither OpenCode's nor ez-code's
// is loaded in the workspace: it can ask too, and nothing tells its questions.
func (p *Provider) otherPlugins(ctx context.Context) (bool, error) {
	listed, err := p.located(ctx, "/api/plugin")
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(listed, func(v any) bool {
		source := object(object(v)["source"])
		return source["type"] != "builtin" && !p.ownPlugin(source)
	}), nil
}

// ownPlugin reports whether a plugin is one that ez-code put into the profile.
func (p *Provider) ownPlugin(source obj) bool {
	path := str(source["path"])
	return p.Profile != "" && source["type"] == "local" && slices.ContainsFunc([]string{boundaryPluginDir, surfacePluginDir}, func(name string) bool {
		dir := filepath.Join(p.Profile, name)
		return path == dir || filepath.Dir(path) == dir
	})
}

// located reads a list of OpenCode's for the workspace. Each has entries of its
// own, once they are loaded.
func (p *Provider) located(ctx context.Context, path string) ([]any, error) {
	raw, err := p.call(ctx, http.MethodGet, path+"?location%5Bdirectory%5D="+url.QueryEscape(p.workspace), nil)
	if err != nil {
		return nil, err
	}
	listed := rows(p.unwrap(raw))
	if len(listed) == 0 {
		return nil, errNotLoaded
	}
	return listed, nil
}

// nativeRuling is what OpenCode decides by the rules about one resource.
func nativeRuling(rules []scopeRule, action, resource string) string {
	for _, rule := range slices.Backward(rules) {
		if nativeMatch(rule.Action, action) && nativeMatch(rule.Resource, resource) {
			return rule.Effect
		}
	}
	return "ask"
}

// nativeMatch matches the way OpenCode does: "*" is any run of characters, a "/"
// and a line break too, "?" is one, and a pattern that ends in " *" also matches
// without that ending.
func nativeMatch(pattern, text string) bool {
	pattern, text = strings.ReplaceAll(pattern, `\`, "/"), strings.ReplaceAll(text, `\`, "/")
	if head, ok := strings.CutSuffix(pattern, " *"); ok && wildcardMatch([]rune(head), []rune(text)) {
		return true
	}
	return wildcardMatch([]rune(pattern), []rune(text))
}

func wildcardMatch(pattern, text []rune) bool {
	at, star, from := 0, -1, 0 // star is the last "*" and from what it has taken up to
	for i := 0; i < len(text); {
		switch {
		case at < len(pattern) && pattern[at] == '*':
			star, from = at, i
			at++
		case at < len(pattern) && (pattern[at] == '?' || pattern[at] == text[i]):
			at++
			i++
		case star >= 0:
			from++
			at, i = star+1, from
		default:
			return false
		}
	}
	for at < len(pattern) && pattern[at] == '*' {
		at++
	}
	return at == len(pattern)
}
