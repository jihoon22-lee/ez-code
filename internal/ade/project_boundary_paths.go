package ade

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"ez-code/internal/shellpaths"
)

// scopePaths holds filesystem facts, collected before taking State.mu. The
// permission hook and the approval card must identify exactly the same owners.
type scopePaths struct {
	// paths are where the files and folders that are used are. texts are
	// programs and sentences, in which registered folders are looked for by name.
	paths, texts []string
	// uncertain is set when only running the command would tell all of them,
	// and expression is the part that makes it so.
	uncertain  bool
	expression string
	// pattern is set when some are the names that a pattern matched just now.
	pattern bool
}

// scopePlace is where the tools of p work when nothing else is known.
func (p *Provider) scopePlace() shellpaths.Place {
	return shellpaths.Place{Dir: p.workspace, Home: p.toolHome()}
}

// toolHome is the home folder that the tools of p see: the one the Daemon gives
// them, or for a server that the user started, the user's own.
func (p *Provider) toolHome() string {
	if p.Management == "external" {
		home, _ := os.UserHomeDir()
		return home
	}
	return providerPaths(p.Config)["HOME"]
}

func (paths *scopePaths) add(path string) {
	if path == "" || strings.IndexByte(path, 0) >= 0 || len(path) > 4096 || len(paths.paths) >= 1024 {
		paths.uncertain = true
		return
	}
	ends := pathEnds(path)
	if len(ends) == 0 {
		paths.uncertain = true
	}
	for _, end := range ends {
		if !slices.Contains(paths.paths, end) {
			paths.paths = append(paths.paths, end)
		}
	}
}

func resolveScopePaths(place shellpaths.Place, action string, resources []string) scopePaths {
	var out scopePaths
	if !filepath.IsAbs(place.Dir) || len(resources) == 0 {
		return scopePaths{uncertain: true}
	}
	if action == "shell" {
		read := shellpaths.Read(place, resources)
		out = scopePaths{texts: read.Texts, uncertain: read.Unknown, expression: read.Expression, pattern: read.Pattern}
		for _, path := range read.Paths {
			out.add(path)
		}
		return out
	}
	for _, resource := range resources {
		switch action {
		case "external_directory":
			path, ok := strings.CutSuffix(resource, "/*")
			if !ok || !literalScopeDirectory(path) {
				out.uncertain = true
				continue
			}
			out.add(path)
		case "read", "edit":
			if strings.HasPrefix(resource, "skill://") {
				continue
			}
			if !filepath.IsAbs(resource) {
				// Keep ".." after a symlink until pathEnds has checked both spellings.
				resource = place.Dir + "/" + resource
			}
			out.add(resource)
		default:
			out.uncertain = true
		}
	}
	return out
}

// Only the deepest registered workspace containing each resolved path owns
// it. This also keeps a nested third project outside a grant of its parent.
func (st *projectScopeState) scopeTargets(project string, paths scopePaths) []scopeOwner {
	st.mu.Lock()
	defer st.mu.Unlock()
	var owners []scopeOwner
	add := func(path string) {
		if owner, found := st.ownerOfLocked(path); found && owner.id != project && !slices.Contains(owners, owner) {
			owners = append(owners, owner)
		}
	}
	for _, path := range paths.paths {
		add(path)
	}
	for _, text := range paths.texts {
		for _, token := range shellpaths.Tokens(text, len(text)) {
			if filepath.IsAbs(token) && !strings.HasPrefix(token, "//") {
				add(token)
			}
		}
		// A name with a space in it is more than one token.
		for dir := range st.owners {
			if len(shellpaths.Tokens(dir, 2)) > 1 && strings.Contains(text, dir) {
				add(dir)
			}
		}
	}
	return owners
}
