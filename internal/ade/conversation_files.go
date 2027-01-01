package ade

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// changedFile is one file a finished call changed, as its Provider tells it.
// The web names and counts files by this list: the text of a long diff is cut.
type changedFile struct {
	Path string `json:"path"`
	What string `json:"what" ts:"'add' | 'change' | 'delete'"`
	// How many lines came and went. Both are nil when the Provider did not say.
	Added   *int `json:"added,omitempty"`
	Deleted *int `json:"deleted,omitempty"`
}

const (
	fileAdded   = "add"
	fileChanged = "change"
	fileDeleted = "delete"
)

const (
	// A call that changed more files than this has no list: a part of one would
	// be counted as the whole.
	changedFileLimit = 200
	// What a call shows of its diff, and all calls of one message together. A
	// call beyond that still has its files.
	partDiffLimit    = 32 << 10
	messageDiffLimit = 512 << 10
)

func (f *changedFile) count(added, deleted int) { f.Added, f.Deleted = &added, &deleted }

// How OpenCode names what was done to a file.
var nativeFileStatus = map[string]string{fileAdded: "added", fileChanged: "modified", fileDeleted: "deleted"}

// native is the file as OpenCode lists it. Adapters that know the files of a
// call put such a list beside its diff.
func (f changedFile) native() obj {
	out := obj{"file": f.Path, "status": nativeFileStatus[f.What]}
	if f.Added != nil && f.Deleted != nil {
		out["additions"], out["deletions"] = float64(*f.Added), float64(*f.Deleted)
	}
	return out
}

// setChanges reads what a finished call changed: from the list OpenCode and the
// adapters keep with it, else from a whole diff, which is all that the tool of
// a plugin may have.
func (p *conversationPart) setChanges(args, meta obj) {
	files, diff := nativeFiles(rows(meta["files"])), str(meta["diff"])
	if diff == "" {
		diff = nativePatches(rows(meta["files"]))
	}
	if files == nil {
		if files = diffFiles(diff); len(files) == 1 && p.Path != "" {
			files[0].Path = p.Path // a diff can shorten it
		}
	}
	if files == nil && diff == "" && p.Name == "write" {
		files, diff = writtenFile(str(args["content"]), p.Output)
	}
	p.Diff = clippedText(diff, partDiffLimit)
	if p.Status == "completed" && len(files) <= changedFileLimit {
		p.Files = files
	}
}

// nativeFiles reads the list OpenCode keeps with edit and patch:
// {file, patch, status: added|modified|deleted, additions, deletions}. A list of
// another kind, which a plugin may have, is none.
func nativeFiles(list []any) []changedFile {
	var out []changedFile
	for _, v := range list {
		f := object(v)
		next := changedFile{Path: clippedText(str(f["file"]), 2048)}
		for what, status := range nativeFileStatus {
			if status == str(f["status"]) {
				next.What = what
			}
		}
		if next.Path == "" || next.What == "" {
			return nil
		}
		added, ok := f["additions"].(float64)
		deleted, both := f["deletions"].(float64)
		if ok && both {
			next.count(int(added), int(deleted))
		}
		out = append(out, next)
	}
	return out
}

// nativePatches are the patches of the list as one diff. OpenCode heads each
// with an "Index:" line and names an added file on both sides.
func nativePatches(list []any) string {
	var out strings.Builder
	for _, v := range list {
		f := object(v)
		before, after := str(f["file"]), str(f["file"])
		head, hunks, ok := strings.Cut(str(f["patch"]), "\n@@ ")
		if !ok || after == "" {
			continue
		}
		if _, old, ok := strings.Cut(head, "--- "); ok {
			// Of a file that moved only this is the old name.
			old, _, _ = strings.Cut(old, "\n")
			if old = diffName(old); !strings.HasSuffix(old, before) {
				before = old
			}
		}
		switch str(f["status"]) {
		case nativeFileStatus[fileAdded]:
			before = "/dev/null"
		case nativeFileStatus[fileDeleted]:
			after = "/dev/null"
		}
		fmt.Fprintf(&out, "--- %s\n+++ %s\n@@ %s\n", before, after, strings.TrimSuffix(hunks, "\n"))
	}
	return out.String()
}

// writtenFile is what OpenCode's write did, which it says in words alone. The
// text of a new file is the input of the call.
func writtenFile(content, said string) ([]changedFile, string) {
	if path, ok := strings.CutPrefix(said, "Wrote file successfully: "); ok && path != "" {
		return []changedFile{{Path: path, What: fileChanged}}, ""
	}
	path, ok := strings.CutPrefix(said, "Created file successfully: ")
	if !ok || path == "" {
		return nil, ""
	}
	file := changedFile{Path: path, What: fileAdded}
	lines := textLines(content)
	file.count(len(lines), 0)
	if len(lines) == 0 {
		return []changedFile{file}, ""
	}
	return []changedFile{file}, fmt.Sprintf("--- /dev/null\n+++ %s\n@@ -0,0 +1,%d @@\n+%s\n", path, len(lines), strings.Join(lines, "\n+"))
}

func textLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

var diffHunk = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// diffFiles reads the files out of a whole diff. It returns nil when there is
// none, or when a hunk ends before its time: the rest is missing then.
func diffFiles(diff string) []changedFile {
	var out []changedFile
	oldLeft, newLeft := 0, 0 // of the hunk
	lines := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if oldLeft <= 0 && newLeft <= 0 {
			if m := diffHunk.FindStringSubmatch(line); m != nil && len(out) > 0 {
				oldLeft, newLeft = hunkLines(m[2]), hunkLines(m[4])
				if file := &out[len(out)-1]; file.Added == nil {
					file.count(0, 0)
				}
			} else if strings.HasPrefix(line, "--- ") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "+++ ") {
				i++
				out = append(out, diffHead(diffName(line[4:]), diffName(lines[i][4:])))
			}
			continue
		}
		file := &out[len(out)-1]
		switch {
		case strings.HasPrefix(line, "+"):
			*file.Added++
			newLeft--
		case strings.HasPrefix(line, "-"):
			*file.Deleted++
			oldLeft--
		case strings.HasPrefix(line, "\\"): // "No newline at end of file"
		default:
			oldLeft--
			newLeft--
		}
	}
	if oldLeft > 0 || newLeft > 0 {
		return nil
	}
	return out
}

func hunkLines(n string) int {
	if n == "" {
		return 1
	}
	count, _ := strconv.Atoi(n)
	return count
}

// diffName is the name on a head line of a diff, without the time of the file.
func diffName(s string) string {
	s, _, _ = strings.Cut(s, "\t")
	return s
}

// diffHead is the file that the two names at the head of a diff mean.
func diffHead(before, after string) changedFile {
	switch {
	case before == "/dev/null":
		return changedFile{Path: strings.TrimPrefix(after, "b/"), What: fileAdded}
	case after == "/dev/null":
		return changedFile{Path: strings.TrimPrefix(before, "a/"), What: fileDeleted}
	case strings.HasPrefix(before, "a/") && strings.HasPrefix(after, "b/"):
		after = after[2:]
	}
	return changedFile{Path: after, What: fileChanged}
}
