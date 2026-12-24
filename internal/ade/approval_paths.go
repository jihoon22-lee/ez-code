package ade

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// linkEnd follows the links in a path to where it ends, also when there is
// nothing yet: what is written to such a link is made there. A link below
// /proc leads elsewhere for every process.
func linkEnd(path string) (string, bool) {
	at, rest := "/", strings.Split(path, "/")
	for links := 0; len(rest) > 0; {
		name := rest[0]
		rest = rest[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			at = filepath.Dir(at)
			continue
		}
		next := filepath.Join(at, name)
		info, err := os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode()&fs.ModeSymlink == 0 {
			at = next
			continue
		}
		to, err := os.Readlink(next)
		if links++; err != nil || links > 40 || strings.HasPrefix(next, "/proc/") {
			return "", false
		}
		if filepath.IsAbs(to) {
			at = "/"
		}
		rest = append(strings.Split(to, "/"), rest...)
	}
	return at, true
}

// pathEnds is where an absolute path ends, or nothing when that cannot be
// known. Behind a link ".." has two meanings: some programs take the name
// before it away without a look, for others it is the folder above the one the
// link leads to.
func pathEnds(path string) (ends []string) {
	for _, form := range []string{path, filepath.Clean(path)} {
		end, ok := linkEnd(form)
		if !ok {
			return nil
		}
		if !slices.Contains(ends, end) {
			ends = append(ends, end)
		}
	}
	return ends
}
