package ade

import (
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// gitProgramSetting matches the names of Git settings that look able to make
// Git run something: a program or a hook, a filter or a driver, a helper, an
// editor or a pager, a remote command or a transport, a signing step, an
// included file, a submodule's update, an address to download from. It is
// meant to match too much: a setting a later Git adds is named by the test
// below until someone has looked at it. `git help --config` lists what
// git-config(1) documents, so a setting documented elsewhere, such as
// filter.<driver>.process, is not checked here: the code takes those away by
// their form (gitDriverKey, gitHookKey).
var gitProgramSetting = regexp.MustCompile(`(?i)command|cmd|program|exec|helper|hook|editor|pager|viewer|browser|tool|driver|textconv|clean|smudge|process|filter|external|askpass|ssh|proxy|uploadpack|receivepack|vcs|fsmonitor|gpg|sign|alias|sendmail|smtp|server|daemon|shell|script|url|uri$|insteadof|protocol|submodule|include|credential|strategy|twohead|octopus`)

var gitSettingPlaceholder = regexp.MustCompile(`<[^>]*>|\*`)

// gitSettingShape is a setting's name as compared here: in lower case, with
// every placeholder or wildcard of the documentation the same, since a later
// Git may rename one (trailer.<keyAlias> became trailer.<key-alias>).
func gitSettingShape(key string) string {
	return gitSettingPlaceholder.ReplaceAllString(strings.ToLower(key), "<>")
}

func onlyBy(commands string) string {
	return "read only by " + commands + ", which nothing here runs"
}

const (
	reviewNoProgram = "names no program"
	reviewMessage   = "switches a message on or off"
	reviewRefused   = "refused for fetch, pull, push and gh when the repository's own files set it (remoteSettingRefused)"
	reviewHook      = "every hook name the configuration lists is switched off and loses its events (gitProgramPairs), and a push the configuration gives a pre-push hook is refused (hasPrePushHook); where the user has switched hooks on for the Project, a commit and a push run them (hookRun)"
	reviewHookRuns  = "how hooks run; none runs (gitProgramPairs) but those the user has switched on (hookRun)"
	reviewFilter    = "emptied for the drivers of the repository and of its checked-out submodules (gitDriverKey, gitProgramPairs, submoduleConfig); an operation that would have needed one is refused (gitBlocked); a commit and a push with the hooks the user has switched on have them, as the user is told there (hookRun)"
	reviewInclude   = "the listing reads included files (--includes), and what one sets is taken away or refused like what the file including it sets, in that file's scope"
	reviewPager     = "Git starts a pager only when its output is a terminal: every command here writes into a pipe, and the local ones also get --no-pager"
	reviewServing   = "read by git upload-pack or receive-pack serving a remote, and nothing here serves one: file:// is never allowed (GIT_ALLOW_PROTOCOL)"
	reviewSigning   = "runs the signing program, which is pinned to the user's or Git's default (gitPrograms)"
	reviewSignKey   = "names no program; the signing programs are pinned (gitPrograms)"
	reviewFsck      = "the severity of an fsck message"
	reviewMonitor   = "a setting of the filesystem monitor, which is off (gitPins)"
	reviewTool      = "read only by git difftool, git mergetool or git gui, which nothing here runs"
	reviewHelp      = "read only by git help, git web--browse or git instaweb, which nothing here runs"
	reviewSendEmail = "read only by git send-email, which nothing here runs"
	reviewTrailer   = "run by git interpret-trailers and by git commit --trailer only; no commit here is given a trailer"
	reviewTransport = "the remote's address is the repository's; one that asks for a remote helper (<helper>::, ext::) or for file:// or git:// is refused (GIT_ALLOW_PROTOCOL: https:ssh for network commands and gh, https for the clone, nothing for local commands)"
	reviewSubmodule = "names no program, and no command here enters a submodule to update or fetch it (submodule.recurse and fetch.recurseSubmodules are pinned off in gitPins)"
)

// reviewedGitSettings are the settings gitProgramSetting matches, as some
// Git's `git help --config` spells them, each with what keeps it from making
// a command of ez-code run something the repository chose: the local
// commands (gitCommand), the network ones (remoteGitEnv), the git that gh
// starts (workspaceGitHubCommand) and the clone.
var reviewedGitSettings = map[string]string{
	// Pinned for every command (gitPins) or for the local ones (gitLocalPins).
	"core.fsmonitor":          "pinned to false (gitPins)",
	"core.hooksPath":          "pinned to /dev/null (gitPins; also an option of every local command and of the clone)",
	"submodule.recurse":       "pinned to false (gitPins)",
	"fetch.recurseSubmodules": "pinned to false (gitPins)",
	"push.recurseSubmodules":  "git push follows the later of this and submodule.recurse, and the pin of submodule.recurse is read last (gitPins): no push enters a submodule (TestPushDoesNotEnterASubmoduleWhateverTheRepositoryAsks)",
	"log.showSignature":       "pinned to false (gitPins)",
	"diff.ignoreSubmodules":   "pinned to dirty (gitPins); diffs and statuses also get --ignore-submodules=dirty (withoutPrograms)",
	"diff.submodule":          "pinned to short (gitPins)",
	"status.submoduleSummary": "pinned to false (gitPins)",
	"commit.gpgSign":          "pinned to false for local commands (gitLocalPins), and a commit the configuration wants signed is refused (gitSigningReason); fetch, pull --ff-only, push and gh make no commit",
	"tag.gpgSign":             "pinned to false for local commands (gitLocalPins); " + onlyBy("git tag"),

	// Pinned to the user's value or Git's default (gitPrograms).
	"core.sshCommand":           "pinned to the user's value or ssh (gitPrograms)",
	"core.askPass":              "pinned to the user's value or none (gitPrograms)",
	"core.alternateRefsCommand": "pinned to the user's value or true (gitPrograms)",
	"gpg.program":               "pinned to the user's value or gpg (gitPrograms)",
	"gpg.<format>.program":      "pinned to the user's value or Git's default for openpgp, ssh and x509, the formats Git has (gitPrograms)",
	"gpg.ssh.defaultKeyCommand": "pinned to the user's value or none (gitPrograms)",
	"fetch.bundleURI":           "an address to download from, pinned to the user's value or none (gitPrograms)",

	// Taken away by their form, whatever name the configuration chooses.
	"filter.<driver>.clean":         reviewFilter,
	"filter.<driver>.smudge":        reviewFilter,
	"diff.<driver>.command":         "emptied for the repository's drivers (gitDriverKey, gitProgramPairs), and diffs get --no-ext-diff (withoutPrograms)",
	"diff.<driver>.textconv":        "emptied for the repository's drivers (gitDriverKey, gitProgramPairs), and diffs get --no-textconv (withoutPrograms)",
	"diff.external":                 "emptied unless it is the user's (gitDriverKey, gitProgramPairs), and diffs get --no-ext-diff (withoutPrograms)",
	"merge.<driver>.driver":         "emptied for the repository's drivers (gitDriverKey, gitProgramPairs); local commands get merge.default=text (gitLocalPins), and stash apply is refused on a path with a driver (gitBlocked)",
	"hook.<friendly-name>.command":  reviewHook,
	"hook.<friendly-name>.event":    reviewHook,
	"hook.<friendly-name>.enabled":  reviewHook,
	"hook.<friendly-name>.parallel": reviewHookRuns,
	"hook.<event>.jobs":             reviewHookRuns,
	"hook.jobs":                     reviewHookRuns,
	"credential.helper":             "reset to none and rebuilt from the user's own scopes (gitProgramPairs); the clone is given its own",
	"credential.<url>.*":            "a helper among them is cleared with credential.helper and rebuilt from the user's own scopes (gitProgramPairs); the other variables name no program",

	// What decides where a network command connects, or what an ssh
	// remote runs.
	"url.<base>.insteadOf":               reviewRefused,
	"url.<base>.pushInsteadOf":           reviewRefused,
	"http.<url>.*":                       reviewRefused + ", unless it only tunes a transfer (gitTransferTuning)",
	"http.proxy":                         reviewRefused,
	"http.proxyAuthMethod":               reviewRefused,
	"http.proxySSLCAInfo":                reviewRefused,
	"http.proxySSLCert":                  reviewRefused,
	"http.proxySSLCertPasswordProtected": reviewRefused,
	"http.proxySSLKey":                   reviewRefused,
	"http.curloptResolve":                reviewRefused,
	"remote.<name>.proxy":                reviewRefused,
	"remote.<name>.proxyAuthMethod":      reviewRefused,
	"remote.<name>.uploadpack":           "the command an ssh remote runs; " + reviewRefused,
	"remote.<name>.receivepack":          "the command an ssh remote runs; " + reviewRefused,
	"remote.<name>.url":                  reviewTransport,
	"remote.<name>.pushurl":              reviewTransport,
	"remote.<name>.vcs":                  "names the remote helper git-remote-<vcs>, a transport GIT_ALLOW_PROTOCOL refuses",
	"core.gitProxy":                      "used for git:// only, which GIT_ALLOW_PROTOCOL refuses",
	"protocol.allow":                     "GIT_ALLOW_PROTOCOL takes its place for every command",
	"protocol.<name>.allow":              "GIT_ALLOW_PROTOCOL takes its place for every command",
	"protocol.version":                   reviewNoProgram,
	"ssh.variant":                        "chooses the options given to the ssh program, which is pinned (gitPrograms), not the program",
	"transfer.bundleURI":                 "read by git clone only, and the clone here reads no configuration but its own options",
	"bundle.<id>.uri":                    "a fetch reads it from the bundle list fetch.bundleURI names (pinned in gitPrograms); from a repository's own files only git upload-pack reads it, to advertise, and nothing here serves a fetch",
	"transfer.credentialsInUrl":          reviewNoProgram,
	"promisor.acceptFromServer":          "names no program: which remotes a server may add for lazy fetches, which go through GIT_ALLOW_PROTOCOL as any fetch does and do not happen in local commands (GIT_NO_LAZY_FETCH=1)",
	"promisor.acceptFromServerUrl":       "names no program: which remotes a server may add for lazy fetches, which go through GIT_ALLOW_PROTOCOL as any fetch does and do not happen in local commands (GIT_NO_LAZY_FETCH=1)",
	"remote.<name>.negotiationInclude":   reviewNoProgram,
	"remote.<name>.partialclonefilter":   reviewNoProgram,
	"remote.<name>.serverOption":         reviewNoProgram,
	"sideband.<url>.*":                   "how the remote's messages are shown; names no program",

	// Configuration files the listing reads as well.
	"include.path":               reviewInclude,
	"includeIf.<condition>.path": reviewInclude,
	"hasconfig:remote.*.url":     "a condition of includeIf; " + reviewInclude,

	// Editors and pagers.
	"core.editor":             "local commands run with GIT_EDITOR=false, which Git prefers to it; fetch, pull --ff-only, push and the git gh starts edit no message (pull.rebase gives way to --ff-only: TestPullOpensNoEditorTheRepositoryNames)",
	"sequence.editor":         "read by an interactive rebase only, which nothing here starts (pull.rebase gives way to --ff-only: TestPullOpensNoEditorTheRepositoryNames)",
	"core.pager":              reviewPager,
	"pager.<cmd>":             reviewPager,
	"color.pager":             reviewNoProgram,
	"advice.waitingForEditor": reviewMessage,

	// Signing: the programs are pinned (gitPrograms).
	"merge.verifySignatures":     reviewSigning,
	"push.gpgSign":               reviewSigning,
	"tag.forceSignAnnotated":     onlyBy("git tag"),
	"user.signingKey":            "a key, not a program; the signing programs are pinned (gitPrograms)",
	"gpg.format":                 reviewSignKey,
	"gpg.minTrustLevel":          reviewSignKey,
	"gpg.ssh.allowedSignersFile": reviewSignKey,
	"gpg.ssh.revocationFile":     reviewSignKey,
	"fsck.badGpgsig":             reviewFsck,
	"receive.fsck.badGpgsig":     reviewFsck,
	"fsck.gitmodulesUrl":         reviewFsck,
	"receive.fsck.gitmodulesUrl": reviewFsck,

	// Read by commands nothing here runs.
	"alias.*":                             "an alias never replaces one of Git's own commands, and ez-code and gh run only those",
	"alias.*.command":                     "an alias never replaces one of Git's own commands, and ez-code and gh run only those",
	"interactive.diffFilter":              "read by the interactive --patch modes only; a hunk here is applied with git apply",
	"trailer.<key-alias>.cmd":             reviewTrailer,
	"trailer.<key-alias>.command":         reviewTrailer,
	"trailer.<key-alias>.ifexists":        reviewNoProgram,
	"trailer.<key-alias>.ifmissing":       reviewNoProgram,
	"trailer.<key-alias>.key":             reviewNoProgram,
	"trailer.<key-alias>.where":           reviewNoProgram,
	"submodule.<name>.update":             "a !command runs from git submodule update only, which nothing here starts (submodule.recurse and fetch.recurseSubmodules are pinned off in gitPins, and gh pr checkout is not asked to recurse)",
	"gc.recentObjectsHook":                "run by git prune and by a repack that keeps unreachable objects; nothing here runs either, and automatic collection is off (gc.auto=0, maintenance.auto=false in gitPins)",
	"gc.repackFilter":                     onlyBy("git gc") + " (automatic collection is off in gitPins)",
	"gc.repackFilterTo":                   onlyBy("git gc") + " (automatic collection is off in gitPins)",
	"maintenance.strategy":                onlyBy("git maintenance") + " (maintenance.auto=false in gitPins)",
	"uploadpack.packObjectsHook":          "Git reads it from the user's own files and the command line only; " + reviewServing,
	"uploadpack.allowAnySHA1InWant":       reviewServing,
	"uploadpack.allowFilter":              reviewServing,
	"uploadpack.allowReachableSHA1InWant": reviewServing,
	"uploadpack.allowRefInWant":           reviewServing,
	"uploadpack.allowTipSHA1InWant":       reviewServing,
	"uploadpack.hideRefs":                 reviewServing,
	"uploadpack.keepAlive":                reviewServing,
	"uploadpackfilter.<filter>.allow":     reviewServing,
	"uploadpackfilter.allow":              reviewServing,
	"uploadpackfilter.tree.maxDepth":      reviewServing,
	"receive.updateServerInfo":            reviewServing,
	"repack.updateServerInfo":             onlyBy("git repack"),
	"diff.tool":                           reviewTool,
	"diff.guitool":                        reviewTool,
	"difftool.<tool>.cmd":                 reviewTool,
	"difftool.<tool>.path":                reviewTool,
	"difftool.guiDefault":                 reviewTool,
	"difftool.prompt":                     reviewTool,
	"difftool.trustExitCode":              reviewTool,
	"merge.tool":                          reviewTool,
	"merge.guitool":                       reviewTool,
	"mergetool.<tool>.cmd":                reviewTool,
	"mergetool.<tool>.hideResolved":       reviewTool,
	"mergetool.<tool>.path":               reviewTool,
	"mergetool.<tool>.trustExitCode":      reviewTool,
	"mergetool.<variant>.layout":          reviewTool,
	"mergetool.guiDefault":                reviewTool,
	"mergetool.hideResolved":              reviewTool,
	"mergetool.keepBackup":                reviewTool,
	"mergetool.keepTemporaries":           reviewTool,
	"mergetool.meld.hasOutput":            reviewTool,
	"mergetool.meld.useAutoMerge":         reviewTool,
	"mergetool.prompt":                    reviewTool,
	"mergetool.writeToTemp":               reviewTool,
	"guitool.<name>.argPrompt":            reviewTool,
	"guitool.<name>.cmd":                  reviewTool,
	"guitool.<name>.confirm":              reviewTool,
	"guitool.<name>.needsFile":            reviewTool,
	"guitool.<name>.noConsole":            reviewTool,
	"guitool.<name>.noRescan":             reviewTool,
	"guitool.<name>.prompt":               reviewTool,
	"guitool.<name>.revPrompt":            reviewTool,
	"guitool.<name>.revUnmerged":          reviewTool,
	"guitool.<name>.title":                reviewTool,
	"browser.<tool>.cmd":                  reviewHelp,
	"browser.<tool>.path":                 reviewHelp,
	"help.browser":                        reviewHelp,
	"web.browser":                         reviewHelp,
	"instaweb.browser":                    reviewHelp,
	"man.<tool>.cmd":                      reviewHelp,
	"man.<tool>.path":                     reviewHelp,
	"man.viewer":                          reviewHelp,
	"sendemail.aliasesFile":               reviewSendEmail,
	"sendemail.aliasFileType":             reviewSendEmail,
	"sendemail.ccCmd":                     reviewSendEmail,
	"sendemail.forbidSendmailVariables":   reviewSendEmail,
	"sendemail.headerCmd":                 reviewSendEmail,
	"sendemail.signedOffByCc":             reviewSendEmail,
	"sendemail.smtpBatchSize":             reviewSendEmail,
	"sendemail.smtpDomain":                reviewSendEmail,
	"sendemail.smtpEncryption":            reviewSendEmail,
	"sendemail.smtpPass":                  reviewSendEmail,
	"sendemail.smtpReloginDelay":          reviewSendEmail,
	"sendemail.smtpServer":                reviewSendEmail,
	"sendemail.smtpServerOption":          reviewSendEmail,
	"sendemail.smtpServerPort":            reviewSendEmail,
	"sendemail.smtpSSLCertPath":           reviewSendEmail,
	"sendemail.smtpSSLClientCert":         reviewSendEmail,
	"sendemail.smtpSSLClientKey":          reviewSendEmail,
	"sendemail.smtpUser":                  reviewSendEmail,
	"sendemail.toCmd":                     reviewSendEmail,
	"format.coverFromDescription":         onlyBy("git format-patch"),
	"format.signature":                    onlyBy("git format-patch"),
	"format.signatureFile":                onlyBy("git format-patch"),
	"format.signOff":                      onlyBy("git format-patch"),
	"gitcvs.dbDriver":                     onlyBy("git cvsserver"),
	"gitweb.description":                  onlyBy("gitweb"),
	"gitweb.url":                          onlyBy("gitweb"),
	"notes.mergeStrategy":                 onlyBy("git notes merge") + "; its strategies are Git's own",
	"notes.<name>.mergeStrategy":          onlyBy("git notes merge") + "; its strategies are Git's own",
	"notes.rewrite.<command>":             "a boolean for a command that rewrites commits; names no program",
	"rebase.abbreviateCommands":           onlyBy("git rebase") + " (pull.rebase gives way to --ff-only)",
	"rebase.rescheduleFailedExec":         onlyBy("git rebase") + " (pull.rebase gives way to --ff-only)",
	"pull.twohead":                        "a merge strategy is a git-merge-<name> program Git looks up itself, never a path; pull --ff-only merges with none",
	"pull.octopus":                        "a merge strategy is a git-merge-<name> program Git looks up itself, never a path; pull --ff-only merges with none",
	"completion.commands":                 "the command list of shell completion",
	"clone.filterSubmodules":              "an option of a clone given --filter and --recurse-submodules, which the clone here is not",
	"init.defaultSubmodulePathConfig":     "a boolean of git init and git clone; names no program",

	// The other settings of a kind above, which name no program.
	"credential.interactive":                    reviewNoProgram,
	"credential.protectProtocol":                reviewNoProgram,
	"credential.sanitizePrompt":                 reviewNoProgram,
	"credential.useHttpPath":                    reviewNoProgram,
	"credential.username":                       reviewNoProgram,
	"credentialCache.ignoreSIGHUP":              "a setting of git credential-cache, which runs only as a helper of the user's",
	"credentialStore.lockTimeoutMS":             "a setting of git credential-store, which runs only as a helper of the user's",
	"diff.<driver>.binary":                      reviewNoProgram,
	"diff.<driver>.cachetextconv":               reviewNoProgram,
	"diff.<driver>.trustExitCode":               reviewNoProgram,
	"diff.<driver>.wordRegex":                   reviewNoProgram,
	"diff.<driver>.xfuncname":                   reviewNoProgram,
	"merge.<driver>.name":                       reviewNoProgram,
	"merge.<driver>.recursive":                  "names another driver, whose program is taken away as well",
	"core.fsmonitorHookVersion":                 reviewMonitor,
	"fsmonitor.allowRemote":                     reviewMonitor,
	"fsmonitor.socketDir":                       reviewMonitor,
	"submodule.<name>.active":                   reviewSubmodule,
	"submodule.<name>.branch":                   reviewSubmodule,
	"submodule.<name>.gitdir":                   reviewSubmodule,
	"submodule.<name>.url":                      reviewSubmodule,
	"submodule.<name>.fetchRecurseSubmodules":   "a fetch asks it only when it recurses, which the pins switch off (gitPins)",
	"submodule.<name>.ignore":                   "how far a status looks into a submodule: diffs and statuses here are told by an option, which wins (withoutPrograms), and the commands that cannot be told get the submodules' drivers taken away (submoduleConfig)",
	"submodule.active":                          reviewSubmodule,
	"submodule.alternateErrorStrategy":          reviewSubmodule,
	"submodule.alternateLocation":               reviewSubmodule,
	"submodule.fetchJobs":                       reviewSubmodule,
	"submodule.propagateBranches":               reviewSubmodule,
	"stash.showIncludeUntracked":                reviewNoProgram,
	"push.useForceIfIncludes":                   reviewNoProgram,
	"clean.requireForce":                        reviewNoProgram,
	"column.clean":                              reviewNoProgram,
	"commit.cleanup":                            reviewNoProgram,
	"commitGraph.maxNewFilters":                 reviewNoProgram,
	"branch.<name>.description":                 reviewNoProgram,
	"advice.ignoredHook":                        reviewMessage,
	"advice.submoduleAlternateErrorStrategyDie": reviewMessage,
	"advice.submoduleMergeConflict":             reviewMessage,
	"advice.submodulesNotUpdated":               reviewMessage,
}

// Every setting the installed Git documents and that looks able to run
// something has been reviewed against the commands of ez-code. A later Git
// that adds one fails here, naming it, until it is reviewed; settings only a
// later Git has do not count against an older one.
func TestEveryGitSettingThatMayRunSomethingIsReviewed(t *testing.T) {
	cmd := exec.Command("/usr/bin/git", "help", "--config")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "LANG=C"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git help --config: %v", err)
	}
	reviewed := map[string]bool{}
	for key := range reviewedGitSettings {
		reviewed[gitSettingShape(key)] = true
	}
	listed := map[string]bool{}
	for line := range strings.SplitSeq(string(out), "\n") {
		// The list ends with a blank line and a pointer to `git help config`.
		if line == "" || strings.ContainsAny(line, " \t") || !strings.Contains(line, ".") {
			continue
		}
		listed[gitSettingShape(line)] = true
		if gitProgramSetting.MatchString(line) && !reviewed[gitSettingShape(line)] {
			t.Errorf("%s has not been reviewed: find which Git command of ez-code can reach it and take it away (gitPins, gitPrograms, gitProgramPairs, remoteSettingRefused), or write in reviewedGitSettings why none can", line)
		}
	}
	// A listing whose form changed would leave nothing to check.
	for _, key := range []string{"core.sshCommand", "credential.helper", "filter.<driver>.clean", "remote.<name>.uploadpack"} {
		if !listed[gitSettingShape(key)] {
			t.Fatalf("git help --config does not list %s: the listing is not read as it should be (%d settings read)", key, len(listed))
		}
	}
}

// The reviewed list holds only what the pattern matches, and the pattern
// matches the settings the code takes away, also those `git help --config`
// does not list.
func TestTheReviewedGitSettingsAreThoseThePatternMatches(t *testing.T) {
	for key := range reviewedGitSettings {
		if !gitProgramSetting.MatchString(key) {
			t.Errorf("%s does not match gitProgramSetting: drop it from reviewedGitSettings, or widen the pattern", key)
		}
	}
	taken := []string{
		"filter.x.clean", "filter.x.smudge", "filter.x.process", "diff.x.command", "diff.x.textconv", "diff.external",
		"merge.x.driver", "hook.x.command", "hook.x.event", "core.hooksPath", "core.fsmonitor", "credential.helper",
		"credential.https://example.com.helper", "remote.x.uploadpack", "remote.x.receivepack", "url.x.insteadOf",
		"url.x.pushInsteadOf", "http.proxy", "remote.x.proxy", "submodule.x.update", "core.editor", "sequence.editor",
		"core.pager", "pager.log", "alias.x", "gc.recentObjectsHook", "uploadpack.packObjectsHook", "core.gitProxy",
		"remote.x.vcs", "interactive.diffFilter", "trailer.x.cmd",
	}
	for _, program := range gitPrograms {
		taken = append(append(taken, program.key), program.synonyms...)
	}
	for _, key := range taken {
		if !gitProgramSetting.MatchString(key) {
			t.Errorf("gitProgramSetting does not match %s, a setting the code takes away or reviewed as unreachable", key)
		}
	}
}
