package ade

// boundaryGrant is one grant the user gave a session to reach into another
// Project ("이 세션에서 허용"): an OpenCode request pattern that the session
// and the sessions descending from it may use without asking again.
type boundaryGrant struct {
	ID      string `json:"id"`
	Pattern string `json:"pattern"`
}

// patterns lists the grants of the root session root, oldest first.
func (st *projectScopeState) patterns(root string) []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []string
	for _, grant := range st.grants[root] {
		out = append(out, grant.Pattern)
	}
	return out
}
