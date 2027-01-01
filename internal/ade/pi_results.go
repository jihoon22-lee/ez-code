package ade

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// piResultFacts is what the result of a call says beside its text, under the
// names OpenCode has for it: the files it changed, with a diff, and the code a
// command ended with. Pi writes that code only at the end of the text.
func piResultFacts(tool, text string, details obj) obj {
	out := obj{}
	if code, ok := details["exitCode"].(float64); ok {
		out["exit"] = code
	} else if m := piExit.FindStringSubmatch(text); m != nil && tool == "bash" {
		code, _ := strconv.Atoi(m[1])
		out["exit"] = float64(code)
	}
	if patch := str(details["patch"]); patch != "" {
		out["diff"] = patch // Pi: a unified diff of its one file
		return out
	}
	changed := rows(details["perFileResults"])
	if len(changed) == 0 {
		changed = []any{details} // OMP with one file
	}
	var files []any
	var diffs strings.Builder
	for _, v := range changed {
		r := object(v)
		path, lines := str(r["path"]), str(r["diff"])
		op, edited := map[string]string{"create": fileAdded, "update": fileChanged, "delete": fileDeleted}[str(r["op"])], lines != ""
		if path == "" || r["isError"] == true || !edited && (op == "" || op == fileChanged) {
			continue // not about a change, or none was made
		}
		file := changedFile{Path: path, What: op}
		if op == "" {
			file.What = fileChanged
		}
		if body, added, deleted, ok := ompDiff(lines); ok {
			before, after := path, path
			switch file.What {
			case fileAdded:
				before = "/dev/null"
			case fileDeleted:
				after = "/dev/null"
			default:
				if from := str(r["sourcePath"]); from != "" {
					before = from
				}
			}
			file.count(added, deleted)
			fmt.Fprintf(&diffs, "--- %s\n+++ %s\n%s", before, after, body)
		}
		files = append(files, file.native())
	}
	if len(files) > 0 {
		out["files"], out["diff"] = files, diffs.String()
	}
	return out
}

var (
	piExit  = regexp.MustCompile(`(?:^|\n)Command exited with code (\d+)\s*$`)
	ompLine = regexp.MustCompile(`^([ +-])(\d+)\|(.*)$`)
)

// ompDiff turns OMP's numbered lines into the hunks of a unified diff and counts
// them. " " and "-" are numbered as in the old file, "+" as in the new one; where
// the numbers jump, another hunk begins. ok is false for lines of another form.
func ompDiff(numbered string) (hunks string, added, deleted int, ok bool) {
	var out, body strings.Builder
	oldStart, oldLines, newLines := 0, 0, 0 // of the hunk
	ahead, before := 0, 0                   // how far the new file is, now and where the hunk began
	flush := func() {
		if body.Len() == 0 {
			return
		}
		from, to := oldStart, oldStart+before
		if oldLines == 0 {
			from--
		}
		if newLines == 0 {
			to--
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n%s", from, oldLines, to, newLines, body.String())
		body.Reset()
	}
	for line := range strings.SplitSeq(numbered, "\n") {
		m := ompLine.FindStringSubmatch(line)
		if m == nil {
			return "", 0, 0, false
		}
		at, _ := strconv.Atoi(m[2])
		if m[1] == "+" {
			at -= ahead
		}
		if body.Len() == 0 || at != oldStart+oldLines {
			flush()
			oldStart, oldLines, newLines, before = at, 0, 0, ahead
		}
		switch m[1] {
		case "+":
			newLines, added, ahead = newLines+1, added+1, ahead+1
		case "-":
			oldLines, deleted, ahead = oldLines+1, deleted+1, ahead-1
		default:
			oldLines, newLines = oldLines+1, newLines+1
		}
		body.WriteString(m[1] + m[3] + "\n")
	}
	flush()
	return out.String(), added, deleted, true
}
