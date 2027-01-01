package ade

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"ez-code/internal/shellpaths"
)

// scopePaths holds filesystem facts, collected before taking State.mu. The
// permission hook and the approval card must identify exactly the same owners.
type scopePaths struct {
	// paths are where the files and folders that are used are. texts are
	// programs and sentences, in which registered folders are looked for by
	// name, and named where the paths that are written in them lead to.
	paths, texts, named []string
	// uncertain is set when only running the command would tell all of them,
	// and expression is the part that makes it so.
	uncertain  bool
	expression string
	// elsewhere is set when some are on another machine, where no Project is.
	elsewhere bool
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

// given takes the folders of Projects from what a tool is given: files are paths
// that it uses, and a text can be one as well or have one written in it. beside
// is what else it is given, which only tells where it can start.
func (paths *scopePaths) given(place shellpaths.Place, files, texts, beside []string) {
	const most = 1024
	files = slices.Clip(files)
	for _, text := range texts {
		if path := wholePath(text); path != "" {
			files = append(files, path)
		}
	}
	if len(files) > most {
		files, paths.uncertain = files[:most], true
	}
	from, left := startsOf(place, files, slices.Concat(texts, beside)), most
	for _, file := range files {
		places := from.leads(file)
		if left -= len(places); left < 0 {
			paths.uncertain = true
			break
		}
		for _, path := range places {
			paths.add(path)
		}
	}
	named, all := namedIn(from, texts)
	paths.texts, paths.named, paths.uncertain = slices.Concat(paths.texts, texts), slices.Concat(paths.named, named), paths.uncertain || !all
}

// startPlaces are where a relative path can begin, and home is for "~". From
// others, which are no folders now, only a ".." leads anywhere.
type startPlaces struct {
	home            string
	folders, others []string
}

// startsOf are those of a tool: the folder it works in, and all that it is given.
// It can have any name for the one it starts in, so which of them counts only the
// tool knows. A text is one of them when there is a folder of that name.
func startsOf(place shellpaths.Place, files, texts []string) startPlaces {
	from, seen := startPlaces{home: place.Home, folders: []string{place.Dir}}, map[string]bool{place.Dir: true}
	for i, file := range slices.Concat(files, texts) {
		at := inPlace(place, file)
		if seen[at] {
			continue
		}
		seen[at] = true
		if folderThere(at) {
			from.folders = append(from.folders, at)
		} else if i < len(files) {
			from.others = append(from.others, at)
		}
	}
	return from
}

func folderThere(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// leads are the places a path can stand for, "" for one that nobody can tell.
func (from startPlaces) leads(path string) (places []string) {
	if at := inPlace(shellpaths.Place{Home: from.home}, path); at != "" {
		return []string{at} // from all of them the same
	}
	dirs := from.folders
	if strings.Contains(path, "..") {
		dirs = slices.Concat(dirs, from.others)
	}
	for _, dir := range dirs {
		places = append(places, inPlace(shellpaths.Place{Dir: dir, Home: from.home}, path))
	}
	return places
}

// wholePath gives a text that is a path and nothing else, also as the address of
// a file or as what an option is set to, and "" for any other. A tool can use all
// that is below such a folder, as a command can. In a sentence a "/" often stands
// for no folder at all.
func wholePath(text string) string {
	if option, value, found := strings.Cut(text, "="); found && strings.HasPrefix(option, "-") && !strings.ContainsAny(option, " /") {
		text = value
	}
	text = strings.TrimSpace(text)
	if address, found := strings.CutPrefix(text, "file://"); found {
		text = strings.TrimPrefix(address, "localhost")
	}
	for _, home := range []string{"${HOME}", "$HOME"} {
		if rest, found := strings.CutPrefix(text, home); found && (rest == "" || rest[0] == '/') {
			text = "~" + rest
		}
	}
	if len(text) > 4096 || strings.ContainsAny(text, "\r\n") {
		return ""
	}
	first, _, below := strings.Cut(text, "/")
	switch {
	case first == "" && below, first == ".", first == "..", first == "~":
		return text
	case strings.Contains(text, "/..") && !strings.ContainsAny(text, " :"):
		return text
	}
	return ""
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
		named, all := namedIn(startPlaces{home: place.Home, folders: read.Folders}, out.texts)
		out.named, out.uncertain = named, out.uncertain || !all
		return out
	}
	for _, resource := range resources {
		switch action {
		case "external_directory":
			path, here := onThisMachine(resource)
			// It names no pattern when it does not know what the place is.
			path = inPlace(place, strings.TrimSuffix(path, "/*"))
			switch {
			case !literalScopeDirectory(path):
				out.uncertain = true
			case here:
				out.add(path)
			default:
				out.elsewhere = true
			}
		case "read", "edit":
			if strings.HasPrefix(resource, "skill://") {
				continue
			}
			if path, here := onThisMachine(resource); !here {
				out.elsewhere = true
			} else if path != resource {
				out.add(inPlace(place, path))
			}
			// A folder of the Workspace can have the name of a machine as well, or
			// of the home folder: what does not begin with "/" is written from there.
			if !filepath.IsAbs(resource) {
				resource = place.Dir + "/" + resource
			}
			out.add(resource)
		default:
			out.uncertain = true
		}
	}
	return out
}

// onThisMachine takes the machine from the front of a path. OpenCode names the
// one that a path is on, "local" for this server; no Project is registered on
// another.
func onThisMachine(path string) (rest string, here bool) {
	machine, rest, found := strings.Cut(path, ":")
	if !found || machine == "" || strings.Contains(machine, "/") || !strings.HasPrefix(rest, "/") && !strings.HasPrefix(rest, "~") {
		return path, true
	}
	return rest, machine == "local"
}

// inPlace is where a tool that works in place finds a path, and "" when nobody
// can tell. It keeps a ".." behind a symlink: pathEnds checks both spellings.
func inPlace(place shellpaths.Place, path string) string {
	rest, home := strings.CutPrefix(path, "~")
	switch {
	case path == "" || filepath.IsAbs(path):
		return path
	case home && place.Home != "" && (rest == "" || rest[0] == '/'):
		return place.Home + rest
	case filepath.IsAbs(place.Dir):
		return place.Dir + "/" + path
	}
	return ""
}

// namedIn finds the paths in texts and gives where they lead to, since one can
// go through a link. An option or a sign can stand in front of a path, as in
// "-I/work/b" and "@/work/b/x", and a mark behind it. all is false when there are
// too many to look at. A path that leads nowhere is left out: nobody can use it.
//
// Those that begin in the home folder count when that is known, and so do those
// that are relative to one of the others: "~/b/x", "../b/x", "b/x".
func namedIn(from startPlaces, texts []string) (named []string, all bool) {
	const most = 4096
	looked, seen := map[string]bool{}, map[string]bool{}
	for _, text := range texts {
		text = unescapedPaths(text)
		if from.home != "" {
			text = strings.NewReplacer("${HOME}", "~", "$HOME/", "~/").Replace(text)
		}
		for _, token := range shellpaths.Tokens(text, len(text)) {
			for _, path := range pathsIn(from, token) {
				if path == "" || looked[path] || len(path) > 4096 {
					continue
				}
				if looked[path] = true; len(looked) > most {
					return named, false
				}
				for _, end := range pathEnds(path) {
					if !seen[end] {
						seen[end] = true
						named = append(named, end)
					}
				}
			}
		}
	}
	return named, true
}

// pathsIn are the paths that one word of a text can stand for.
func pathsIn(from startPlaces, word string) (paths []string) {
	at := strings.IndexByte(word, '/')
	if at < 0 {
		return nil
	}
	if at == 0 || word[0] == '-' || !isNameByte(word[at-1]) {
		paths = append(paths, word[at:])
	}
	if at > 0 {
		path := strings.TrimLeftFunc(word, func(r rune) bool { return r < utf8.RuneSelf && !isNameByte(byte(r)) })
		paths = append(paths, from.leads(path)...)
	}
	for _, path := range paths {
		paths = append(paths, strings.TrimRight(path, ".!?"))
	}
	return paths
}

func isWordByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_'
}

func isNameByte(c byte) bool { return isWordByte(c) || strings.IndexByte(".~$*", c) >= 0 }

// unescapedPaths is a text without its backslashes. JSON and patterns have one in
// front of a "/", and behind any other nothing goes on that began before it:
// "/work/b\n".
func unescapedPaths(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, `\/`, "/"), `\`, " ")
}

// writtenIn gives the paths in a text that begin with a folder, whatever stands
// in front of it: "s/a/b/w/work/b/x" has one as well.
func writtenIn(text, folder string) (paths []string) {
	for from := 0; ; {
		at := strings.Index(text[from:], folder)
		if at < 0 {
			return paths
		}
		from += at + len(folder)
		rest := text[from:min(len(text), from+4096)]
		if tokens := shellpaths.Tokens(rest, 1); len(tokens) > 0 && strings.HasPrefix(rest, tokens[0]) {
			rest = strings.TrimRight(tokens[0], ".!?")
		} else {
			rest = ""
		}
		// "/work/bc" and "/work/b.old" are others. A sign behind the name can
		// stand for nothing, and a letter of another script for a word.
		after := strings.TrimPrefix(rest, ".")
		goesOn := after != "" && (isWordByte(after[0]) || after[0] == '-') || strings.HasPrefix(rest, "/")
		if !goesOn && !slices.Contains(paths, folder) {
			paths = append(paths, folder)
		}
		if path := folder + rest; !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}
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
	for _, text := range paths.texts {
		text = unescapedPaths(text)
		for _, dir := range slices.Sorted(maps.Keys(st.owners)) {
			for _, path := range writtenIn(text, dir) {
				add(path)
			}
		}
	}
	return uses
}

// scopeTargets are the other Projects that a request uses and the user has not
// allowed.
func (st *projectScopeState) scopeTargets(project string, paths scopePaths) (owners []scopeOwner) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, use := range st.foreignUsesLocked(project, paths) {
		if !slices.Contains(owners, use.owner) && !st.allowedLocked(project, use.owner.id, accessUse) {
			owners = append(owners, use.owner)
		}
	}
	return owners
}
