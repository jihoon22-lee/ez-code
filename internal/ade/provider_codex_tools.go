package ade

// codexToolServer is the MCP server for the settings of one thread. One process
// works for every session, so the bridge cannot tell them apart by the process,
// as with Pi: each thread gets a key of its own (toolBridge). One that is not
// open yet has no ID; bind adds it. Codex need not ask before each call: the
// tools draw in ez-code or keep its tasks and notes, as with the others.
func codexToolServer(bridge *toolBridge, dir, session string) (config obj, key string) {
	key = bridge.key(session, dir)
	return obj{"url": bridge.url, "http_headers": obj{"Authorization": "Bearer " + key}, "default_tools_approval_mode": "approve"}, key
}
