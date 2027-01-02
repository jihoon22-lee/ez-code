package ade

import (
	"encoding/json"
	"net/http"
)

// errorCodeHeader names, beside the Korean sentence of a refusal, which
// refusal it is, so a client can tell them apart without reading the
// sentence. The status and the plain-text body stay what they always were:
// a client that does not read the header shows the body as before, and a
// Daemon without the error-codes-v1 feature sends no header at all.
const (
	errorCodeHeader   = "Ez-Error"
	errorParamsHeader = "Ez-Error-Params"
)

// The codes a refusal carries in Ez-Error. Each is sent only where its
// sentence says.
const (
	// A plain prompt for a session whose run is under way (errSessionRunning,
	// 409): Native would fold it into that turn.
	codeSessionRunning = "session-running"
	// A prompt for an idle session while another prompt to it is still being
	// handed to Native (errDispatchInFlight, 409).
	codePromptInFlight = "prompt-in-flight"
	// A terminal asked to start in a folder of the workspace that does not
	// exist (404).
	codeTerminalDirectoryMissing = "terminal-directory-missing"
	// A terminal asked to start in a folder that is not one inside the
	// workspace (400).
	codeTerminalDirectoryInvalid = "terminal-directory-invalid"
	// A change refused because an update holds the Daemon (503).
	codeUpdateHeld = "update-held"
	// A new run, queue addition or command refused because the Daemon is
	// draining active work before an update (503).
	codeUpdateDraining = "update-draining"
	// A change refused because the activity watermark it is counted in could
	// not be written to the store (503).
	codeStoreUnavailable = "store-unavailable"
	// A late edit still belongs to the Native store this browser left (409).
	codeSessionStoreChanged = "session-store-changed"
	// A request that would have a Provider read a Project's own OpenCode
	// config before the user accepted it (errConfigUntrusted, 409).
	codeProjectUntrusted = "project-untrusted"
	// A registration of a home folder, a folder above it or a system folder
	// that the user has not confirmed (errWideProjectDirectory, 409).
	codeProjectPathWide = "project-path-wide"
	// A removal of a Project that found something the user was not shown, or
	// something that has to end first (409); the list comes with it.
	codeRemovalChanged = "removal-changed"
	// A turn refused because the session's Project boundary rules could not
	// be written or read back (errProjectScopeUnverified, 409).
	codeProjectScopeUnverified = "project-scope-unverified"
	// A prompt whose reference to another Project's file or session result
	// waits for the user's approval (errProjectBoundary, 409); Ez-Approval
	// names it.
	codeProjectBoundary = "project-boundary"
	// What the user allowed could not be kept: the answer to this request was
	// given (errAccessUnsaved, 409), a message was not sent (errSendUnsaved, 409).
	codeAccessUnsaved = "access-unsaved"
	// An edit of a task or a note made from a state that is no longer the
	// current one (tasks.Conflict, 409).
	codeTaskChanged = "task-changed"
	// The same for the commands of a Project (commands.ErrConflict, 409).
	codeCommandsChanged = "commands-changed"
	// A plain prompt for a session whose Worktree is not prepared yet (409).
	// The queue takes it, and sends it then.
	codeWorkspacePreparing = "workspace-preparing"
	// The selected Provider is offline and must be started before accepting requests.
	codeProviderOffline = "provider-offline"
	// A file or workspace changed concurrently during Git conflict resolution (409).
	codeGitConflict = "git-conflict"
	// A Git action was refused because uncommitted or unmerged changes exist (409).
	codeGitDirty = "git-dirty"
	// A change of a working tree where a commit or a push runs the Git hooks
	// of its repository (409).
	codeGitBusy = "git-busy"
	// A push that has a hook ez-code may not run, and that the user has not
	// decided to go without (409).
	codePushHook = "push-hook"
	// A commit or a push with hooks that Git or a hook ended, or that the user
	// stopped (409); how it went comes with it.
	codeHookFailed  = "hook-failed"
	codeHookStopped = "hook-stopped"
	// A single-use browser open token was missing, expired, or invalid (401).
	codeInvalidOpenToken = "invalid-open-token"
	// A browser pairing code was expired or invalid (401).
	codeInvalidPairCode = "invalid-pair-code"
)

// refuseWithCode answers a refusal with its code and then, unchanged, its
// sentence and status.
func refuseWithCode(w http.ResponseWriter, code, message string, status int) {
	w.Header().Set(errorCodeHeader, code)
	http.Error(w, message, status)
}

// refuseWithCodeParams answers a refusal with its code, optional structured
// parameters for client-side localization (Ez-Error-Params), and its unchanged
// plain-text sentence and status.
func refuseWithCodeParams(w http.ResponseWriter, code, message string, status int, params map[string]string) {
	w.Header().Set(errorCodeHeader, code)
	if len(params) > 0 {
		if raw, err := json.Marshal(params); err == nil {
			w.Header().Set(errorParamsHeader, string(raw))
		}
	}
	http.Error(w, message, status)
}
