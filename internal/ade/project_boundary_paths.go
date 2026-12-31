package ade

import (
	"maps"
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
	// programs and sentences, in which registered folders are looked for by
	// name, and named the files and folders that are written in them with
	// their whole path.
	paths, texts, named []string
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
		out.named = namedIn(out.texts)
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

// namedIn finds the absolute paths in texts. An option or a sign can stand in
// front of one, as in "-I/work/b" and "@/work/b/x", and a mark behind it. Links
// are followed for the first ones only, the others count as they are written.
func namedIn(texts []string) (named []string) {
	const followed = 256
	seen := map[string]bool{}
	add := func(path string) {
		if !seen[path] {
			seen[path] = true
			named = append(named, path)
		}
	}
	looked := map[string]bool{}
	for _, text := range texts {
		text = strings.ReplaceAll(text, `\/`, "/") // as JSON and patterns have it
		for _, token := range shellpaths.Tokens(text, len(text)) {
			token, _, _ = strings.Cut(token, `\`) // "\n" in a string of a program
			at := strings.IndexByte(token, '/')
			if at < 0 || at > 0 && token[0] != '-' && isNameByte(token[at-1]) {
				continue
			}
			for _, path := range []string{token[at:], strings.TrimRight(token[at:], ".!?")} {
				if path == "" || looked[path] {
					continue
				}
				looked[path] = true
				add(filepath.Clean(path))
				if len(looked) <= followed && len(path) <= 4096 && strings.IndexByte(path, 0) < 0 {
					for _, end := range pathEnds(path) {
						add(end)
					}
				}
			}
		}
	}
	return named
}

func isNameByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("._~$*", c) >= 0
}

// foreignUse is a file or folder of another Project that a request uses.
type foreignUse struct {
	owner scopeOwner
	path  string
}

// foreignUsesLocked finds those of a request of project, in a fixed order. Only
// the deepest registered workspace containing a path owns it. This also keeps a
// nested third project outside a grant of its parent.
func (st *projectScopeState) foreignUsesLocked(project string, paths scopePaths) (uses []foreignUse) {
	seen := map[foreignUse]bool{}
	add := func(path string) {
		owner, found := st.ownerOfLocked(path)
		if use := (foreignUse{owner, path}); found && owner.id != project && !seen[use] {
			seen[use] = true
			uses = append(uses, use)
		}
	}
	for _, path := range paths.paths {
		add(path)
	}
	for _, path := range paths.named {
		add(path)
	}
	if len(paths.texts) == 0 {
		return uses
	}
	for _, dir := range slices.Sorted(maps.Keys(st.owners)) {
		// A name with a space in it is more than one token.
		if len(shellpaths.Tokens(dir, 2)) > 1 && slices.ContainsFunc(paths.texts, func(text string) bool { return strings.Contains(text, dir) }) {
			add(dir)
		}
	}
	return uses
}

// scopeTargets are the other Projects that a request uses.
func (st *projectScopeState) scopeTargets(project string, paths scopePaths) (owners []scopeOwner) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, use := range st.foreignUsesLocked(project, paths) {
		if !slices.Contains(owners, use.owner) {
			owners = append(owners, use.owner)
		}
	}
	return owners
}
