package ade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// extensionRuntime holds per-provider writer locks, the MCP tool cache and
// the "saved but not applied" marker. Its zero value is ready to use.
type extensionRuntime struct {
	mu         sync.Mutex
	writers    map[string]*sync.Mutex
	probes     map[string]bool
	probeSlots chan struct{}
	tools      map[string]*mcpToolList
	toolOrder  []string
	pending    map[string]string // provider ID -> epoch when a reload is still owed
}

const maxCachedToolLists = 32

func (x *extensionRuntime) writer(id string) *sync.Mutex {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.writers == nil {
		x.writers = map[string]*sync.Mutex{}
	}
	if x.writers[id] == nil {
		x.writers[id] = &sync.Mutex{}
	}
	return x.writers[id]
}

// beginProbe allows one probe per server and two overall.
// beginProbe reserves a probe for key. It returns "" when reserved, or the
// reason it is refused: this server is already being probed, or every slot
// is busy with other servers.
func (x *extensionRuntime) beginProbe(key string) string {
	x.mu.Lock()
	if x.probes == nil {
		x.probes = map[string]bool{}
		x.probeSlots = make(chan struct{}, 2)
	}
	if x.probes[key] {
		x.mu.Unlock()
		return "이미 이 서버의 도구 목록을 불러오는 중입니다. 잠시 후 다시 시도하세요."
	}
	x.probes[key] = true
	slots := x.probeSlots
	x.mu.Unlock()
	select {
	case slots <- struct{}{}:
		return ""
	default:
		x.mu.Lock()
		delete(x.probes, key)
		x.mu.Unlock()
		return "다른 서버의 도구 목록을 불러오는 중입니다. 잠시 후 다시 시도하세요."
	}
}

func (x *extensionRuntime) endProbe(key string) {
	x.mu.Lock()
	delete(x.probes, key)
	slots := x.probeSlots
	x.mu.Unlock()
	<-slots
}

func (x *extensionRuntime) cached(key string) *mcpToolList {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.tools[key]
}

func (x *extensionRuntime) store(key string, list *mcpToolList) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.tools == nil {
		x.tools = map[string]*mcpToolList{}
	}
	if _, ok := x.tools[key]; !ok {
		x.toolOrder = append(x.toolOrder, key)
	}
	x.tools[key] = list
	for len(x.toolOrder) > maxCachedToolLists {
		delete(x.tools, x.toolOrder[0])
		x.toolOrder = x.toolOrder[1:]
	}
}

func (x *extensionRuntime) markPending(id, epoch string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.pending == nil {
		x.pending = map[string]string{}
	}
	x.pending[id] = epoch
}

func (x *extensionRuntime) clearPending(id string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	delete(x.pending, id)
}

// isPending reports an owed reload; a new provider epoch re-read everything.
func (x *extensionRuntime) isPending(id, epoch string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.pending[id] != "" && x.pending[id] == epoch
}

// toolCacheKey identifies a definition, including its secrets, per provider.
func toolCacheKey(provider, name string, entry map[string]any) string {
	raw, _ := json.Marshal(entry)
	sum := sha256.Sum256(append([]byte(provider+"\x00"+name+"\x00"), raw...))
	return hex.EncodeToString(sum[:])
}

type applyResult struct {
	State        string   `json:"state"` // live | pending | saved | failed
	Message      string   `json:"message,omitempty"`
	Affected     []impact `json:"affected,omitempty"`
	Confirmation string   `json:"confirmation,omitempty"`
}

func (s *State) extensionRoutes(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/providers/{id}/mcp/{name}", s.putMCPServer)
	mux.HandleFunc("PATCH /api/providers/{id}/mcp/{name}", s.toggleMCPServer)
	mux.HandleFunc("GET /api/providers/{id}/mcp/{name}/delete-impact", s.deleteMCPServer)
	mux.HandleFunc("DELETE /api/providers/{id}/mcp/{name}", s.deleteMCPServer)
	mux.HandleFunc("POST /api/providers/{id}/mcp/{name}/tools", s.listMCPServerTools)
	mux.HandleFunc("POST /api/providers/{id}/extensions/mcp-test", s.testMCPServer)
	mux.HandleFunc("GET /api/providers/{id}/skills/{name}", s.getSkill)
	mux.HandleFunc("PUT /api/providers/{id}/skills/{name}", s.putSkill)
	mux.HandleFunc("DELETE /api/providers/{id}/skills/{name}", s.deleteSkill)
	mux.HandleFunc("POST /api/providers/{id}/extensions/apply", s.applyExtensions)
}

// extensionTarget resolves a managed provider or writes the refusal.
func (s *State) extensionTarget(w http.ResponseWriter, r *http.Request) (*providerControl, Config, bool) {
	c := s.control(r.PathValue("id"))
	if c == nil {
		http.NotFound(w, r)
		return nil, Config{}, false
	}
	s.mu.Lock()
	cfg := c.config
	s.mu.Unlock()
	if ok, reason := extensionManagement(cfg); !ok {
		http.Error(w, reason, http.StatusForbidden)
		return nil, cfg, false
	}
	return c, cfg, true
}

// onlineProvider returns the running provider, or nil when it is offline.
func (s *State) onlineProvider(id string) *Provider {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.controls[id]
	if c == nil || c.lifecycle != "running" || !s.health[id].API {
		return nil
	}
	return s.providers[id]
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errManagedConfig), errors.Is(err, errManagedSymlink):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, "관리 설정을 저장하지 못했습니다.", http.StatusInternalServerError)
	}
}

// nativeConfigDoc is one config document Native reports for the default location.
type nativeConfigDoc struct {
	path string
	info map[string]any
}

func nativeConfigDocs(ctx context.Context, p *Provider) ([]nativeConfigDoc, error) {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := p.call(callCtx, http.MethodGet, "/api/config", nil)
	if err != nil {
		return nil, err
	}
	var docs []nativeConfigDoc
	for _, item := range rows(raw) {
		entry := object(item)
		if str(entry["type"]) == "document" {
			docs = append(docs, nativeConfigDoc{path: str(entry["path"]), info: object(entry["info"])})
		}
	}
	return docs, nil
}

// managedConfigPaths lists the spellings Native may report for the managed file.
func managedConfigPaths(c Config) []string {
	paths := []string{filepath.Join(c.Profile, managedExtensionConfig)}
	if real, err := filepath.EvalSymlinks(c.Profile); err == nil {
		paths = append(paths, filepath.Join(real, managedExtensionConfig))
	}
	return paths
}

// externalMCPDefinition finds a server defined outside the managed file.
func externalMCPDefinition(docs []nativeConfigDoc, managed []string, name string) map[string]any {
	for i := len(docs) - 1; i >= 0; i-- {
		if slices.Contains(managed, docs[i].path) {
			continue
		}
		if entry := object(managedServers(docs[i].info, false)[name]); entry != nil {
			return entry
		}
	}
	return nil
}

// runtimeLocations lists Native locations already loaded by the serve. Each
// keeps its own MCP connections; unloaded locations read the file when loaded.
//
// Native also lists a folder the Daemon could not have it drop (a Project
// that was left, a drop that failed: forgetLocations), and a request that
// names a folder runs its config again. A Provider that reads project config
// is asked only about the folders the Daemon would ask it about, and its own
// start folder.
func (s *State) runtimeLocations(ctx context.Context, p *Provider) []string {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var out []string
	if raw, err := p.call(callCtx, http.MethodGet, "/api/debug/location", nil); err == nil {
		gated := p.trust != nil && !p.trustSaid && useProjectConfig(p.Config)
		own, asked := "", false
		for _, item := range rows(raw) {
			dir := str(object(item)["directory"])
			if !filepath.IsAbs(dir) {
				continue
			}
			if gated && !p.trust.covers(p.ID, dir) {
				if !asked {
					asked = true
					if at, err := p.call(callCtx, http.MethodGet, "/api/location", nil); err == nil {
						own = str(object(at)["directory"])
					}
				}
				if !filepath.IsAbs(own) || dir != own {
					continue
				}
			}
			out = append(out, dir)
		}
		return out
	}
	// Without Native's list, use only workspaces this provider has sessions
	// in: a runtime call would make the serve load any other location.
	s.mu.Lock()
	used := map[string]bool{}
	for _, row := range s.sessions {
		if row.Provider == p.ID {
			used[row.Project+"\x00"+row.Workspace] = true
		}
	}
	for _, project := range s.projects {
		for _, ws := range project.Workspaces {
			if used[project.ID+"\x00"+ws.ID] && !p.withholds(ws.Directory) {
				out = append(out, ws.Directory)
			}
		}
	}
	s.mu.Unlock()
	if p.workspace != "" {
		out = append(out, p.workspace)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// mcpRuntimeWait bounds how long a save waits for Native's runtime MCP call.
// Native answers PUT only once the server has connected (verified on 2.2.5
// and 2.4.3 with a server that takes 20 s to initialize), and keeps
// connecting after the client gives up, so a timeout means "still starting".
var mcpRuntimeWait = 8 * time.Second

// applyMCPRuntime makes a saved MCP change live in every loaded location
// through Native's runtime endpoints. Unlike a location reload it neither
// restarts other servers nor cancels pending permission requests.
func (s *State) applyMCPRuntime(ctx context.Context, id, name string, entry map[string]any) applyResult {
	p := s.onlineProvider(id)
	if p == nil {
		return applyResult{State: "saved", Message: "저장했습니다. Provider를 시작하면 적용됩니다."}
	}
	var failed, starting atomic.Int32
	var wg sync.WaitGroup
	for _, dir := range s.runtimeLocations(ctx, p) {
		wg.Go(func() {
			callCtx, cancel := context.WithTimeout(ctx, mcpRuntimeWait)
			defer cancel()
			path := "/api/experimental/mcp/" + url.PathEscape(name) + "?location%5Bdirectory%5D=" + url.QueryEscape(dir)
			var err error
			if entry == nil {
				_, err = p.call(callCtx, http.MethodDelete, path, nil)
				var native *nativeHTTPError
				if errors.As(err, &native) && native.status == http.StatusNotFound {
					err = nil
				}
			} else {
				_, err = p.call(callCtx, http.MethodPut, path, obj{"config": entry})
			}
			switch {
			case err == nil:
			case errors.Is(callCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil:
				// Native finishes the call after we stop waiting: a PUT keeps
				// connecting, and a DELETE waits for a pending connect and then
				// removes the server (verified on 2.2.5 and 2.4.3).
				starting.Add(1)
			default:
				failed.Add(1)
			}
		})
	}
	wg.Wait()
	if failed.Load() > 0 {
		return applyResult{State: "failed", Message: "저장했지만 일부 작업 경로에 바로 적용하지 못했습니다. Provider를 다시 시작하면 적용됩니다."}
	}
	if starting.Load() > 0 {
		switch {
		case entry == nil:
			return applyResult{State: "live", Message: "삭제했습니다. 연결 중이던 서버를 정리하는 중입니다."}
		case entry["disabled"] == true:
			return applyResult{State: "live", Message: "껐습니다. 연결 중이던 서버를 정리하는 중입니다."}
		}
		return applyResult{State: "live", Message: "적용했습니다. 서버가 아직 시작 중입니다."}
	}
	return applyResult{State: "live", Message: "적용했습니다."}
}

// attentionImpact keeps sessions a reload would disturb. Verified on 2.2.5
// and 2.4.3: a held run survives /api/location/reload, but Native documents
// that pending permissions and questions are cancelled.
func attentionImpact(all []impact) []impact {
	var out []impact
	for _, item := range all {
		// A run and a running command go on; a session with both and a
		// pending approval is kept for the approval.
		if item.held {
			out = append(out, item)
		}
	}
	return out
}

// reloadExtensions applies skill changes with POST /api/location/reload,
// asking for confirmation when pending approvals or questions would be lost.
func (s *State) reloadExtensions(ctx context.Context, c *providerControl, id, confirmationToken string, settled func(context.Context, *Provider) bool) applyResult {
	p := s.onlineProvider(id)
	if p == nil {
		s.extensions.clearPending(id)
		return applyResult{State: "saved", Message: "저장했습니다. Provider를 시작하면 적용됩니다."}
	}
	if !c.op.TryLock() {
		s.extensions.markPending(id, p.epoch)
		return applyResult{State: "pending", Message: "다른 Provider 작업이 진행 중이라 적용을 미뤘습니다. 잠시 후 적용하세요."}
	}
	defer c.op.Unlock()
	if affected := attentionImpact(s.impact(ctx, p)); len(affected) > 0 {
		if !c.confirmImpact("extensions-reload", p.epoch, confirmationToken, affected, time.Now()) {
			s.extensions.markPending(id, p.epoch)
			return applyResult{
				State:        "pending",
				Message:      "응답을 기다리는 승인·질문이 있어 아직 적용하지 않았습니다. 지금 적용하면 해당 요청이 취소됩니다.",
				Affected:     affected,
				Confirmation: c.confirm.token,
			}
		}
	}
	c.confirm = confirmation{}
	reloadCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	// The reload names no location and runs the config of every folder
	// Native holds: the ones the Daemon would not ask about go first, and
	// the reload waits for that.
	err := s.forgetLocations(reloadCtx, p)
	if err == nil {
		_, err = p.call(reloadCtx, http.MethodPost, "/api/location/reload", nil)
	}
	cancel()
	if err != nil {
		s.extensions.markPending(id, p.epoch)
		return applyResult{State: "failed", Message: "저장했지만 적용하지 못했습니다. 다시 적용하거나 Provider를 다시 시작하세요."}
	}
	s.extensions.clearPending(id)
	select {
	case p.refreshRequests <- nil:
	default:
	}
	if settled != nil {
		deadline := time.Now().Add(6 * time.Second)
		for !settled(ctx, p) && time.Now().Before(deadline) && ctx.Err() == nil {
			time.Sleep(200 * time.Millisecond)
		}
	}
	return applyResult{State: "live", Message: "적용했습니다."}
}

// ---- MCP ----

type mcpPutInput struct {
	mcpInput
	Create       bool   `json:"create,omitempty"`
	Confirmation string `json:"confirmation,omitempty"`
}

// confirmMCPChange asks before a runtime change can disturb running work:
// replacing, disabling or removing a server that sessions may be calling.
// Nothing is written until the same affected set is confirmed with the
// token, the flow a provider restart uses. Adding a new name never asks.
func (s *State) confirmMCPChange(w http.ResponseWriter, r *http.Request, c *providerControl, id, name, submitted string) bool {
	p := s.onlineProvider(id)
	if p == nil {
		return true
	}
	if !c.op.TryLock() {
		http.Error(w, "다른 Provider 작업이 진행 중입니다. 잠시 후 다시 시도하세요.", http.StatusConflict)
		return false
	}
	defer c.op.Unlock()
	affected := s.impact(r.Context(), p)
	if len(affected) == 0 {
		return true
	}
	if !c.confirmImpact("mcp:"+name, p.epoch, submitted, affected, time.Now()) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		writeJSON(w, obj{"message": "실행 중인 작업이 이 서버를 쓰고 있을 수 있습니다. 확인 후 적용하세요.", "confirmation": c.confirm.token, "affected": affected})
		return false
	}
	c.confirm = confirmation{}
	return true
}

func validNameOr400(w http.ResponseWriter, name string) bool {
	if !validMCPName(name) {
		http.Error(w, "서버 이름은 영문·숫자로 시작하고 영문·숫자·_- 조합 64자 이하로 입력하세요.", http.StatusBadRequest)
		return false
	}
	return true
}

// refuseExternalMCP explains why a server defined elsewhere cannot be edited.
func (s *State) refuseExternalMCP(w http.ResponseWriter, r *http.Request, cfg Config, name string) bool {
	p := s.onlineProvider(cfg.ID)
	if p == nil {
		return false
	}
	docs, err := nativeConfigDocs(r.Context(), p)
	if err != nil {
		return false
	}
	if externalMCPDefinition(docs, managedConfigPaths(cfg), name) != nil {
		http.Error(w, "다른 설정 파일에서 정의한 서버라 ez-code에서 편집할 수 없습니다.", http.StatusConflict)
		return true
	}
	return false
}

func (s *State) putMCPServer(w http.ResponseWriter, r *http.Request) {
	c, cfg, ok := s.extensionTarget(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if !validNameOr400(w, name) {
		return
	}
	var in mcpPutInput
	if !input(w, r, &in) {
		return
	}
	if !in.Create && !s.confirmMCPChange(w, r, c, cfg.ID, name, in.Confirmation) {
		return
	}
	lock := s.extensions.writer(cfg.ID)
	lock.Lock()
	defer lock.Unlock()
	if s.refuseExternalMCP(w, r, cfg, name) {
		return
	}
	store, err := openManagedStore(cfg)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	defer store.Close()
	doc, err := store.readConfig()
	if err != nil {
		writeStoreError(w, err)
		return
	}
	servers := managedServers(doc, true)
	existing := object(servers[name])
	if in.Create && existing != nil {
		http.Error(w, "같은 이름의 MCP 서버가 이미 있습니다.", http.StatusConflict)
		return
	}
	entry, err := buildMCPEntry(in.mcpInput, existing)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	servers[name] = entry
	if err := store.writeConfig(doc); err != nil {
		writeStoreError(w, err)
		return
	}
	apply := s.applyMCPRuntime(r.Context(), cfg.ID, name, entry)
	writeJSON(w, obj{"ok": true, "name": name, "definition": maskedMCPDefinition(entry), "apply": apply})
}

func (s *State) toggleMCPServer(w http.ResponseWriter, r *http.Request) {
	c, cfg, ok := s.extensionTarget(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if !validNameOr400(w, name) {
		return
	}
	var in struct {
		Enabled      bool   `json:"enabled"`
		Confirmation string `json:"confirmation,omitempty"`
	}
	if !input(w, r, &in) {
		return
	}
	// Turning a server on disturbs nothing; turning it off may.
	if !in.Enabled && !s.confirmMCPChange(w, r, c, cfg.ID, name, in.Confirmation) {
		return
	}
	lock := s.extensions.writer(cfg.ID)
	lock.Lock()
	defer lock.Unlock()
	store, err := openManagedStore(cfg)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	defer store.Close()
	doc, err := store.readConfig()
	if err != nil {
		writeStoreError(w, err)
		return
	}
	entry := object(managedServers(doc, false)[name])
	if entry == nil {
		http.Error(w, "ez-code가 관리하지 않는 서버는 켜거나 끌 수 없습니다.", http.StatusConflict)
		return
	}
	if in.Enabled && entry["disabled"] != true {
		// Already on (for example a stale tab): reconnecting would disturb it.
		writeJSON(w, obj{"ok": true, "name": name, "enabled": true, "apply": applyResult{State: "live", Message: "이미 켜져 있습니다."}})
		return
	}
	if in.Enabled {
		delete(entry, "disabled")
	} else {
		entry["disabled"] = true
	}
	if err := store.writeConfig(doc); err != nil {
		writeStoreError(w, err)
		return
	}
	apply := s.applyMCPRuntime(r.Context(), cfg.ID, name, entry)
	writeJSON(w, obj{"ok": true, "name": name, "enabled": in.Enabled, "apply": apply})
}

// The preview and the final deletion compute the same impact under the
// extension writer lock. Bind the answer to this exact managed definition:
// replacing a server under the same name requires a new review as well.
func (s *State) reviewMCPRemoval(w http.ResponseWriter, r *http.Request, c *providerControl, id, name string, definition any) bool {
	if !c.op.TryLock() {
		http.Error(w, "다른 Provider 작업이 진행 중입니다. 잠시 후 다시 시도하세요.", http.StatusConflict)
		return false
	}
	defer c.op.Unlock()
	s.mu.Lock()
	same := c == s.controls[id]
	stopped := c.lifecycle == "stopped" || c.lifecycle == "failed"
	s.mu.Unlock()
	if !same {
		http.Error(w, "Provider가 바뀌었습니다. 목록을 다시 확인하세요.", http.StatusConflict)
		return false
	}
	affected := []impact{}
	epoch := ""
	if p := s.onlineProvider(id); p != nil {
		affected = append(affected, s.impact(r.Context(), p)...)
		epoch = p.epoch
	} else if !stopped {
		http.Error(w, "진행 중인 작업을 확인할 수 없습니다.", http.StatusConflict)
		return false
	}
	preview := r.Method != http.MethodDelete
	submitted := r.URL.Query().Get("confirmation")
	action := "mcp-delete:" + handoffDigest([]any{id, name, definition})
	// A client without previews still asks when active sessions are involved.
	if !preview && (len(affected) == 0 && submitted == "" || c.confirmImpact(action, epoch, submitted, affected, time.Now())) {
		c.confirm = confirmation{}
		return true
	}
	if preview {
		c.confirmImpact(action, epoch, "", affected, time.Now())
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if !preview {
		w.WriteHeader(http.StatusConflict)
	}
	writeJSON(w, obj{"message": "삭제 대상과 영향받는 작업을 확인하세요.", "confirmation": c.confirm.token, "affected": affected})
	return false
}

func (s *State) deleteMCPServer(w http.ResponseWriter, r *http.Request) {
	c, cfg, ok := s.extensionTarget(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if !validNameOr400(w, name) {
		return
	}
	lock := s.extensions.writer(cfg.ID)
	lock.Lock()
	defer lock.Unlock()
	store, err := openManagedStore(cfg)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	defer store.Close()
	doc, err := store.readConfig()
	if err != nil {
		writeStoreError(w, err)
		return
	}
	servers := managedServers(doc, false)
	if servers[name] == nil {
		if !s.refuseExternalMCP(w, r, cfg, name) {
			http.Error(w, "관리 설정에 없는 MCP 서버입니다.", http.StatusNotFound)
		}
		return
	}
	if !s.reviewMCPRemoval(w, r, c, cfg.ID, name, servers[name]) {
		return
	}
	delete(servers, name)
	if err := store.writeConfig(doc); err != nil {
		writeStoreError(w, err)
		return
	}
	apply := s.applyMCPRuntime(r.Context(), cfg.ID, name, nil)
	writeJSON(w, obj{"ok": true, "name": name, "apply": apply})
}

func (s *State) runToolProbe(w http.ResponseWriter, r *http.Request, cfg Config, name string, entry map[string]any, refresh bool) {
	key := toolCacheKey(cfg.ID, name, entry)
	if cached := s.extensions.cached(key); cached != nil && !refresh {
		writeJSON(w, obj{"name": name, "tools": cached.Tools, "serverInfo": cached.ServerInfo, "protocolVersion": cached.ProtocolVersion, "truncated": cached.Truncated, "fetchedAt": cached.FetchedAt, "cached": true})
		return
	}
	probeKey := cfg.ID + "\x00" + name
	if busy := s.extensions.beginProbe(probeKey); busy != "" {
		http.Error(w, busy, http.StatusConflict)
		return
	}
	defer s.extensions.endProbe(probeKey)
	list, err := probeMCPTools(r.Context(), cfg, entry)
	if err != nil {
		http.Error(w, mcpErrorText(err, effectiveSecrets(cfg, entry)), http.StatusBadGateway)
		return
	}
	s.extensions.store(key, list)
	writeJSON(w, obj{"name": name, "tools": list.Tools, "serverInfo": list.ServerInfo, "protocolVersion": list.ProtocolVersion, "truncated": list.Truncated, "fetchedAt": list.FetchedAt, "cached": false})
}

// listMCPServerTools speaks MCP to a managed server on explicit user action.
func (s *State) listMCPServerTools(w http.ResponseWriter, r *http.Request) {
	c := s.control(r.PathValue("id"))
	if c == nil {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	cfg := c.config
	s.mu.Unlock()
	name := r.PathValue("name")
	if !validNameOr400(w, name) {
		return
	}
	var in struct {
		Refresh bool `json:"refresh"`
	}
	if !input(w, r, &in) {
		return
	}
	if ok, _ := extensionManagement(cfg); !ok {
		http.Error(w, "이 Provider의 서버 정의는 ez-code가 읽을 수 없어 도구 목록을 불러올 수 없습니다.", http.StatusForbidden)
		return
	}
	store, err := openManagedStore(cfg)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	doc, err := store.readConfig()
	store.Close()
	if err != nil {
		writeStoreError(w, err)
		return
	}
	entry := object(managedServers(doc, false)[name])
	if entry == nil {
		http.Error(w, "ez-code 관리 설정에 없는 서버라 정의를 읽을 수 없어 도구 목록을 불러올 수 없습니다.", http.StatusConflict)
		return
	}
	s.runToolProbe(w, r, cfg, name, entry, in.Refresh)
}

// testMCPServer probes an unsaved definition; a nil secret reuses the stored one.
func (s *State) testMCPServer(w http.ResponseWriter, r *http.Request) {
	_, cfg, ok := s.extensionTarget(w, r)
	if !ok {
		return
	}
	var in struct {
		Name       string   `json:"name"`
		Definition mcpInput `json:"definition"`
	}
	if !input(w, r, &in) {
		return
	}
	name := in.Name
	if name == "" {
		name = "connection-test"
	}
	if !validNameOr400(w, name) {
		return
	}
	var existing map[string]any
	if store, err := openManagedStore(cfg); err == nil {
		if doc, err := store.readConfig(); err == nil {
			existing = object(managedServers(doc, false)[name])
		}
		store.Close()
	}
	entry, err := buildMCPEntry(in.Definition, existing)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.runToolProbe(w, r, cfg, name, entry, true)
}

// ---- skills ----

type skillInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path,omitempty"`
	Origin      string `json:"origin"`
	Editable    bool   `json:"editable"`
	Content     string `json:"content,omitempty"`
}

// skillOrigin classifies a Native skill path.
func skillOrigin(c Config, path string) string {
	if strings.HasPrefix(path, "/builtin/") || strings.HasPrefix(path, "skill://") {
		return "builtin"
	}
	if !filepath.IsAbs(path) || !filepath.IsAbs(c.Profile) {
		return "other"
	}
	roots := []string{c.Profile}
	if real, err := filepath.EvalSymlinks(c.Profile); err == nil && real != c.Profile {
		roots = append(roots, real)
	}
	for _, root := range roots {
		if rel, err := filepath.Rel(filepath.Join(root, managedSkillDir), path); err == nil && filepath.IsLocal(rel) {
			return "managed"
		}
	}
	for _, root := range roots {
		if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
			return "profile"
		}
	}
	return "other"
}

// nativeSkills lists skills of a location; "" is the serve's default location.
func nativeSkills(ctx context.Context, p *Provider, directory string) ([]map[string]any, error) {
	callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	path := "/api/skill"
	if directory != "" {
		path += "?location%5Bdirectory%5D=" + url.QueryEscape(directory)
	}
	raw, err := p.call(callCtx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for _, item := range rows(p.unwrap(raw)) {
		if entry := object(item); entry != nil {
			out = append(out, entry)
		}
	}
	return out, nil
}

func (s *State) getSkill(w http.ResponseWriter, r *http.Request) {
	c := s.control(r.PathValue("id"))
	if c == nil {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	cfg := c.config
	s.mu.Unlock()
	name := r.PathValue("name")
	managed, _ := extensionManagement(cfg)
	directory := ""
	if wsID := r.URL.Query().Get("workspace"); wsID != "" {
		s.mu.Lock()
		for _, project := range s.projects {
			if ws, ok := project.workspace(wsID); ok {
				directory = ws.Directory
			}
		}
		s.mu.Unlock()
	}
	if p := s.onlineProvider(cfg.ID); p != nil && p.withholds(directory) {
		nativeError(w, p.withholding(directory))
		return
	}
	// A location that is rebuilding after a reload lists only some skills;
	// retry briefly, within one overall bound, and stop if Native errors.
	lookup, cancelLookup := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancelLookup()
	for attempt := 0; attempt < 4 && s.onlineProvider(cfg.ID) != nil; attempt++ {
		if attempt > 0 {
			time.Sleep(300 * time.Millisecond)
		}
		p := s.onlineProvider(cfg.ID)
		if p == nil {
			break
		}
		list, err := nativeSkills(lookup, p, directory)
		if err != nil {
			break
		}
		{
			for _, entry := range list {
				if str(entry["id"]) != name && str(entry["name"]) != name {
					continue
				}
				origin := skillOrigin(cfg, str(entry["path"]))
				writeJSON(w, skillInfo{
					ID: str(entry["id"]), Name: str(entry["name"]), Description: str(entry["description"]),
					Path: str(entry["path"]), Origin: origin, Editable: managed && origin == "managed",
					Content: str(entry["content"]),
				})
				return
			}
		}
	}
	if managed {
		if store, err := openManagedStore(cfg); err == nil {
			raw, err := store.readSkill(name)
			store.Close()
			if err == nil {
				description, body := splitSkillDocument(string(raw))
				writeJSON(w, skillInfo{ID: name, Name: name, Description: description, Path: store.path(skillFile(name)), Origin: "managed", Editable: true, Content: body})
				return
			}
		}
	}
	http.Error(w, "스킬을 찾을 수 없습니다.", http.StatusNotFound)
}

func (s *State) putSkill(w http.ResponseWriter, r *http.Request) {
	c, cfg, ok := s.extensionTarget(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	var in struct {
		Description string `json:"description"`
		Content     string `json:"content"`
		Create      bool   `json:"create,omitempty"`
	}
	if !inputLimit(w, r, &in, maxSkillBytes+maxSkillDescription+4096) {
		return
	}
	doc, err := skillDocument(name, in.Description, in.Content)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	lock := s.extensions.writer(cfg.ID)
	lock.Lock()
	store, err := openManagedStore(cfg)
	if err != nil {
		lock.Unlock()
		writeStoreError(w, err)
		return
	}
	_, readErr := store.readSkill(name)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		// Unreadable is not absent: never overwrite it as if it were new.
		store.Close()
		lock.Unlock()
		writeStoreError(w, readErr)
		return
	}
	exists := readErr == nil
	if in.Create && exists {
		store.Close()
		lock.Unlock()
		http.Error(w, "같은 이름의 스킬이 이미 있습니다.", http.StatusConflict)
		return
	}
	if !exists {
		if p := s.onlineProvider(cfg.ID); p != nil {
			if list, err := nativeSkills(r.Context(), p, ""); err == nil {
				for _, entry := range list {
					if (str(entry["id"]) == name || str(entry["name"]) == name) && skillOrigin(cfg, str(entry["path"])) != "managed" {
						store.Close()
						lock.Unlock()
						http.Error(w, "같은 이름의 기본 제공·다른 위치 스킬이 있어 추가할 수 없습니다.", http.StatusConflict)
						return
					}
				}
			}
		}
	}
	err = store.writeSkill(name, doc)
	store.Close()
	lock.Unlock()
	if err != nil {
		writeStoreError(w, err)
		return
	}
	apply := s.reloadExtensions(r.Context(), c, cfg.ID, "", skillSettled(name, true))
	writeJSON(w, obj{"ok": true, "name": name, "apply": apply})
}

func (s *State) deleteSkill(w http.ResponseWriter, r *http.Request) {
	c, cfg, ok := s.extensionTarget(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	lock := s.extensions.writer(cfg.ID)
	lock.Lock()
	store, err := openManagedStore(cfg)
	if err != nil {
		lock.Unlock()
		writeStoreError(w, err)
		return
	}
	err = store.deleteSkill(name)
	store.Close()
	lock.Unlock()
	if errors.Is(err, os.ErrNotExist) {
		http.Error(w, "ez-code가 관리하는 스킬만 삭제할 수 있습니다.", http.StatusNotFound)
		return
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	apply := s.reloadExtensions(r.Context(), c, cfg.ID, "", skillSettled(name, false))
	writeJSON(w, obj{"ok": true, "name": name, "apply": apply})
}

// skillSettled waits for Native's asynchronous skill discovery after a reload.
func skillSettled(name string, present bool) func(context.Context, *Provider) bool {
	var previous string
	return func(ctx context.Context, p *Provider) bool {
		list, err := nativeSkills(ctx, p, "")
		if err != nil {
			return false
		}
		ids := make([]string, 0, len(list))
		for _, entry := range list {
			ids = append(ids, str(entry["id"]))
		}
		slices.Sort(ids)
		current := strings.Join(ids, "\x00")
		// Right after a reload Native serves partial lists; wait for two equal reads.
		stable := current == previous
		previous = current
		return stable && slices.Contains(ids, name) == present
	}
}

// applyExtensions runs an owed reload, with the active-work confirmation.
func (s *State) applyExtensions(w http.ResponseWriter, r *http.Request) {
	c, cfg, ok := s.extensionTarget(w, r)
	if !ok {
		return
	}
	var in struct {
		Epoch        string `json:"epoch"`
		Confirmation string `json:"confirmation"`
	}
	if !input(w, r, &in) {
		return
	}
	p := s.onlineProvider(cfg.ID)
	if p == nil {
		http.Error(w, "Provider가 오프라인입니다. 시작하면 저장한 설정이 적용됩니다.", http.StatusConflict)
		return
	}
	if in.Epoch != p.epoch {
		http.Error(w, "Provider 상태가 변경되었습니다. 다시 확인하세요.", http.StatusConflict)
		return
	}
	apply := s.reloadExtensions(r.Context(), c, cfg.ID, in.Confirmation, nil)
	if apply.State == "pending" && apply.Confirmation != "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		writeJSON(w, obj{"message": "영향을 받는 작업을 확인하세요.", "confirmation": apply.Confirmation, "affected": apply.Affected, "apply": apply})
		return
	}
	writeJSON(w, obj{"ok": apply.State == "live", "apply": apply})
}
