package ade

import "ez-code/internal/compat"

// The Provider rows of the state snapshot and of its "providers" event. Older
// browsers read them: a key must not vanish or change its type. The web's types
// are generated from these structs (TestWebTypes).

// providerView is one Provider as the screens see it.
type providerView struct {
	StorageScope string            `json:"storageScope" ts:"?"`
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Version      string            `json:"version"`
	Protocol     string            `json:"protocol"`
	Management   string            `json:"management"`
	Executable   string            `json:"executable"`
	Profile      string            `json:"profile"`
	NativeConfig string            `json:"nativeConfig"`
	Env          map[string]string `json:"env" ts:"?Record<string, string> | null"`
	SessionPath  string            `json:"sessionPath" ts:"?"`
	AllowEnv     []string          `json:"allowEnv" ts:"string[] | null"`
	// The user's arguments for the executable of an "acp" registration.
	Args           []string `json:"args,omitempty"`
	StartupPolicy  string   `json:"startupPolicy"`
	PluginPolicy   string   `json:"pluginPolicy"`
	BoundaryPlugin bool     `json:"boundaryPlugin,omitempty" ts:"?"`
	// What the Daemon applies, its default included.
	InheritPath bool `json:"inheritPath"`
	// What the Daemon applies, its default included. The web reads a missing
	// value as on.
	EnableProjectConfig bool `json:"enableProjectConfig" ts:"?"`
	// The stored choice to turn OpenCode's to-do tool on. Whether the running
	// process has one is in the capabilities.
	TodoTool bool `json:"todoTool"`
	// The stored choice to trust security boundaries (read-only Git review and
	// Project scope verification) on an unpinned OpenCode V2 binary.
	TrustSecurityBoundaries bool `json:"trustSecurityBoundaries,omitempty" ts:"?"`
	// The Provider read the config of Projects whose trust came over from
	// before the question ("project-trust-carry-v1").
	ConfigTrustCarrier bool `json:"configTrustCarrier" ts:"?"`
	// No config file of the user's: an isolated demo Provider.
	DemoProfile  bool     `json:"demoProfile"`
	DefaultModel string   `json:"defaultModel"`
	Models       []string `json:"models"`
	Agents       []string `json:"agents"`
	// Agents by the names their CLI gives them, where those are not the IDs.
	AgentTexts map[string]agentText `json:"agentTexts,omitempty"`
	// AskingAgents are those of them in which the user is asked as before
	// although their Project goes on without asking (project_auto.go).
	AskingAgents  []string                    `json:"askingAgents,omitempty"`
	Variants      map[string][]string         `json:"variants" ts:"Record<string, string[]> | null"`
	AgentFiles    map[string]agentMedia       `json:"agentFiles" ts:"?Record<string, AgentFileSupport> | null"`
	ModelSpeeds   map[string]nativeModelSpeed `json:"modelSpeeds" ts:"Record<string, ModelSpeed> | null"`
	Health        Health                      `json:"health"`
	Capabilities  providerCapabilities        `json:"capabilities"`
	Distribution  providerDistribution        `json:"distribution" ts:"?"`
	Compatibility *compat.Report              `json:"compatibility,omitempty" ts:"?"`
	PID           int                         `json:"pid"`
	Epoch         string                      `json:"epoch"`
	// Only for a Provider with a profile directory.
	ConfigDirectory  string `json:"configDirectory,omitempty"`
	ConfigRegistry   string `json:"configRegistry,omitempty"`
	NativeConfigFile string `json:"nativeConfigFile,omitempty"`
	*providerManagement
	// Automatic restarts in the Daemon's current window, and when the next one
	// starts (unix ms) while it waits. Absent from Daemons before v0.8.0.
	Restarts      int   `json:"restarts,omitempty"`
	NextRestartAt int64 `json:"nextRestartAt,omitempty"`
	// The last start failed because the CLI is not signed in, which only the
	// user can change, in a terminal.
	SignInRequired bool `json:"signInRequired,omitempty"`
}

// providerManagement is what the Daemon knows from managing the process.
type providerManagement struct {
	CatalogState string `json:"catalogState"`
	Lifecycle    string `json:"lifecycle" ts:"'running' | 'starting' | 'restarting' | 'stopping' | 'stopped' | 'failed'"`
	Error        string `json:"error"`
	LastSeen     int64  `json:"lastSeen"`
}

// providerCapabilities is what a Provider can do. Reasons says why a feature is
// off, under the feature's key; for the to-do tool also why it is on when the
// stored choice is off.
type providerCapabilities struct {
	NativeInputs         bool `json:"nativeInputs"`
	Jobs                 bool `json:"jobs"`
	JobCancellation      bool `json:"jobCancellation"`
	NativeFirstToken     bool `json:"nativeFirstToken"`
	ModelSpeed           bool `json:"modelSpeed"`
	ManageSessions       bool `json:"manageSessions"`
	VerifiedDistribution bool `json:"verifiedDistribution"`
	ReadOnlyGitReview    bool `json:"readOnlyGitReview" ts:"?"`
	// Native conversation compaction on request (`POST …/compact`).
	Compaction bool `json:"compaction" ts:"?"`
	// Moving a run's blocking tool to the background (`POST …/background`).
	BackgroundTools bool `json:"backgroundTools" ts:"?"`
	// A session's context window usage (`GET …/context-usage`); true once
	// Native served it or its OpenAPI schema declared it.
	ContextUsage bool `json:"contextUsage" ts:"?"`
	// Native automations (`GET/POST/PATCH …/automation`), session media assets
	// (`GET …/asset`), and audio generation (`POST …/generate/{speech,transcription}`).
	Automations     bool `json:"automations" ts:"?"`
	SessionAssets   bool `json:"sessionAssets" ts:"?"`
	AudioGeneration bool `json:"audioGeneration" ts:"?"`
	// A prompt can be sent into a running turn. The web reads a missing value
	// of this and the next five as true.
	Steering bool `json:"steering" ts:"?"`
	// False where the agent offers no such choice or request.
	ModelSelection    bool `json:"modelSelection" ts:"?"`
	ModeSelection     bool `json:"modeSelection" ts:"?"`
	ThinkingSelection bool `json:"thinkingSelection" ts:"?"`
	SessionFork       bool `json:"sessionFork" ts:"?"`
	SessionDelete     bool `json:"sessionDelete" ts:"?"`
	// The agents have a tool to keep a to-do list with: without one, a session
	// never says how far it is.
	TodoTool bool `json:"todoTool"`
	// OpenCode's own config files turned it on, where the app's switch has no
	// say.
	TodoToolFixed bool `json:"todoToolFixed" ts:"?"`
	// Whether the Project boundary rules hold: "applied", "unverified" or
	// "open" (a saved grant opens another Project). Set by the Daemon, not by
	// nativeCapabilities.
	ProjectScope string            `json:"projectScope" ts:"?'applied' | 'unverified' | 'open'"`
	Reasons      map[string]string `json:"reasons"`
}

// providerDistribution is what the Daemon settled about a Provider's binary.
// Absent from Daemons before v0.9.0.
type providerDistribution struct {
	// The executable is the official file of its (pinned) version.
	Verified bool `json:"verified"`
	// The reported version is one ez-code pins.
	Pinned bool `json:"pinned"`
	// The pinned versions, oldest first.
	Pins []string `json:"pins"`
	// The stored choice: a pinned version to treat the binary as, or "".
	TreatAs string `json:"treatAs"`
	// The pinned version whose verified features are on for the running
	// process, or "".
	Applied string `json:"applied"`
	*distributionComparison
}

type distributionComparison struct {
	// The pin compared with. This and the next two are present once a binary
	// that is not a pinned file was compared at start.
	Compared string   `json:"compared"`
	Missing  []string `json:"missing"`
	Problem  string   `json:"problem"`
}
