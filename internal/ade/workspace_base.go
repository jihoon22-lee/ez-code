package ade

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// What has changed in a Workspace since the work in it began: the commits of
// its branch and the files that are not committed, compared with the commit the
// branch came from. Nothing here writes to the repository.

// sideGit is Git in the repository of a Workspace with an index and an object
// store of its own. What it makes goes with them.
type sideGit struct {
	dir, scratch string
	env          []string
}

func openSideGit(ctx context.Context, dir string) (_ *sideGit, err error) {
	index, err := checkpointIndex(ctx, dir, true)
	if err != nil {
		return nil, err
	}
	side := &sideGit{dir: dir, scratch: filepath.Dir(index)}
	defer func() {
		if err != nil {
			side.close()
		}
	}()
	raw, err := readGit(ctx, dir, 8192, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return nil, err
	}
	own := filepath.Join(side.scratch, "objects")
	if err = os.Mkdir(own, 0o700); err != nil {
		return nil, err
	}
	// Quoted, as Git reads the list: a colon would separate two folders.
	shared := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(strings.TrimSuffix(string(raw), "\n"))
	side.env = []string{"GIT_INDEX_FILE=" + index, "GIT_OBJECT_DIRECTORY=" + own, `GIT_ALTERNATE_OBJECT_DIRECTORIES="` + shared + `"`}
	return side, nil
}

func (g *sideGit) close() { os.RemoveAll(g.scratch) }

func (g *sideGit) run(ctx context.Context, limit int, args ...string) ([]byte, error) {
	// The objects live as long as this request: packing them small is wasted.
	return gitCommand(ctx, g.dir, limit, g.env, append([]string{"-c", "core.looseCompression=0"}, args...)...)
}

// tree names the files of the Workspace as they are now, those not committed
// among them and those Git ignores not.
func (g *sideGit) tree(ctx context.Context) (string, error) {
	if err := unfilterCheckpointIndex(ctx, g.dir, g.env); err != nil {
		return "", err
	}
	if _, err := g.run(ctx, 64<<10, "add", "-A"); err != nil {
		return "", err
	}
	out, err := g.run(ctx, 256, "write-tree")
	if err != nil {
		return "", err
	}
	if id := strings.TrimSpace(string(out)); validGitOID(id) {
		return id, nil
	}
	return "", errors.New("Git wrote no tree")
}

// workspaceVersion is the commit and the files a Workspace is at. Both are ""
// outside a repository; head is "" before the first commit.
func workspaceVersion(ctx context.Context, directory string) (head, tree string, err error) {
	root, err := openWorkspaceRoot(directory)
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	g, available, err := discoverGit(ctx, root)
	if err != nil || !available {
		return "", "", err
	}
	side, err := openSideGit(ctx, workspaceFDPath(root))
	if err != nil {
		return "", "", err
	}
	defer side.close()
	tree, err = side.tree(ctx)
	return g.head, tree, err
}

// gitBase is what a Workspace is compared with.
type gitBase struct {
	Branch string // as the user calls it; "" when it is no branch
	Commit string // where the branch of the Workspace leaves it
	Ahead  int    // commits since
}

// refsOf returns the commits of the refs that exist, by their full names, and
// what each symbolic one stands for.
func (g gitWorkspace) refsOf(ctx context.Context, names ...string) (commits, targets map[string]string, err error) {
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool { return !strings.HasPrefix(name, "refs/") })
	commits, targets = map[string]string{}, map[string]string{}
	if len(names) == 0 {
		return commits, targets, nil
	}
	// A name also matches as a folder, so there can be many lines.
	out, err := g.git(ctx, 1<<20, append([]string{"for-each-ref", "--format=%(refname)%00%(objectname)%00%(symref)"}, names...)...)
	if err != nil {
		return nil, nil, err
	}
	for line := range strings.Lines(string(out)) {
		if fields := strings.Split(strings.TrimSuffix(line, "\n"), "\x00"); len(fields) == 3 && slices.Contains(names, fields[0]) && validGitOID(fields[1]) {
			commits[fields[0]] = fields[1]
			targets[fields[0]] = fields[2]
		}
	}
	return commits, targets, nil
}

const (
	localBranch  = "refs/heads/"
	originBranch = "refs/remotes/origin/"
)

// defaultBranch is the branch new work of a repository starts from and goes
// back to: what origin says, else main or master.
func (g gitWorkspace) defaultBranch(ctx context.Context) (string, error) {
	commits, targets, err := g.refsOf(ctx, originBranch+"HEAD", originBranch+"main", originBranch+"master", localBranch+"main", localBranch+"master")
	if err != nil {
		return "", err
	}
	if name, ok := strings.CutPrefix(targets[originBranch+"HEAD"], originBranch); ok && commits[originBranch+"HEAD"] != "" {
		return name, nil
	}
	for _, ref := range []string{originBranch + "main", originBranch + "master", localBranch + "main", localBranch + "master"} {
		if commits[ref] != "" {
			return ref[strings.LastIndexByte(ref, '/')+1:], nil
		}
	}
	return "", nil
}

// base finds the commit the work in a Workspace began at. branch is the one
// that is checked out, main the default branch. source and start are the
// branch a managed Worktree was made from and the commit it was made at; both
// may be "".
//
// Any of these can be where the work left: the branch may have been put on a
// newer commit of the default branch, or on the source's. The one with the
// fewest commits since is right.
func (g gitWorkspace) base(ctx context.Context, branch, main, source, start string) (gitBase, error) {
	if g.head == "" {
		return gitBase{}, nil
	}
	refs := []string{source, originBranch + main, localBranch + main}
	commits, _, err := g.refsOf(ctx, refs...)
	if err != nil {
		return gitBase{}, err
	}
	best := gitBase{Ahead: -1}
	seen := map[string]bool{}
	try := func(name, commit string) error {
		if commit == "" || seen[commit] {
			return nil
		}
		seen[commit] = true
		out, err := g.git(ctx, 64, "rev-list", "--count", "HEAD", "^"+commit)
		if gitExit(err, 128) {
			return nil // A recorded commit can be gone.
		} else if err != nil {
			return err
		}
		ahead, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			return err
		}
		if best.Ahead < 0 || ahead < best.Ahead {
			best = gitBase{Branch: name, Commit: commit, Ahead: ahead}
		}
		return nil
	}
	for _, ref := range refs {
		// The branch itself is no other place it came from.
		if ref == localBranch+branch {
			continue
		}
		name := strings.TrimPrefix(strings.TrimPrefix(ref, originBranch), localBranch)
		if err := try(name, commits[ref]); err != nil {
			return gitBase{}, err
		}
	}
	if err := try(strings.TrimPrefix(source, localBranch), start); err != nil {
		return gitBase{}, err
	}
	if best.Ahead < 0 {
		return gitBase{Commit: g.head}, nil // Only what is not committed is new.
	}
	out, err := g.git(ctx, 128, "merge-base", "HEAD", best.Commit)
	if gitExit(err, 1) {
		return gitBase{Branch: best.Branch, Commit: g.head}, nil // They have no commit in common.
	}
	if err != nil {
		return gitBase{}, err
	}
	if best.Commit = strings.TrimSpace(string(out)); !validGitOID(best.Commit) {
		return gitBase{}, errors.New("Git named no common commit")
	}
	return best, nil
}

// baseChange is one file that differs from the base.
type baseChange struct {
	Path    string `json:"path"`
	Status  string `json:"status" ts:"'added' | 'modified' | 'deleted' | 'type-changed'"`
	Added   int    `json:"added,omitempty"`
	Deleted int    `json:"deleted,omitempty"`
	Binary  bool   `json:"binary,omitempty"`
}

const baseChangesOutput = 8 << 20

// changes lists what differs between two trees below the Workspace's folder,
// by path. more says that the list is not all of it.
func (g *sideGit) changes(ctx context.Context, from, to string) (list []baseChange, more bool, err error) {
	out, err := g.run(ctx, baseChangesOutput, "diff-tree", "-r", "-z", "--raw", "--numstat", "--no-renames", "--no-ext-diff", "--no-textconv", "--relative", from, to, "--")
	if more = errors.Is(err, errGitOutputLimit); err != nil && !more {
		return nil, false, err
	}
	list = []baseChange{}
	at := map[string]int{}
	fields := bytes.Split(out, []byte{0})
	if more {
		fields = fields[:max(len(fields)-1, 0)]
	}
	for i := 0; i < len(fields); i++ {
		field := string(fields[i])
		if field == "" {
			continue
		}
		if strings.HasPrefix(field, ":") {
			// ":old-mode new-mode old new status", then the path.
			head := strings.Fields(field)
			if i++; len(head) != 5 || i >= len(fields) {
				break
			}
			status := map[byte]string{'A': "added", 'M': "modified", 'D': "deleted", 'T': "type-changed"}[head[4][0]]
			if path := string(fields[i]); status != "" && validGitPath(path) {
				at[path] = len(list)
				list = append(list, baseChange{Path: path, Status: status})
			}
			continue
		}
		// "added TAB deleted TAB path", with a dash for each number of a file
		// that is no text.
		numbers := strings.SplitN(field, "\t", 3)
		if len(numbers) != 3 {
			break
		}
		if n, ok := at[numbers[2]]; ok {
			if list[n].Binary = numbers[0] == "-"; !list[n].Binary {
				list[n].Added, _ = strconv.Atoi(numbers[0])
				list[n].Deleted, _ = strconv.Atoi(numbers[1])
			}
		}
	}
	slices.SortFunc(list, func(a, b baseChange) int { return cmp.Compare(a.Path, b.Path) })
	return list, more, nil
}

// diffSince compares a file as it is now with the one of a commit.
func (g gitWorkspace) diffSince(ctx context.Context, commit, path string) (gitDiff, error) {
	result := gitDiff{Path: path, Side: "base"}
	entry, err := g.treeEntry(ctx, commit, path)
	if err != nil {
		return result, err
	}
	before, err := g.blob(ctx, entry)
	if err != nil {
		return g.shortDiff(result, err)
	}
	fileMode, err := g.fileMode(ctx)
	if err != nil {
		return result, err
	}
	after, err := g.worktreeVersion(path, entry, fileMode)
	if err != nil {
		return g.shortDiff(result, err)
	}
	if before.binary() || after.binary() {
		result.Binary = true
		return result, nil
	}
	if before.mode == after.mode && bytes.Equal(before.data, after.data) {
		return result, nil
	}
	result.Diff, result.Truncated, err = snapshotPatch(ctx, path, before, after)
	return result, err
}

// shortDiff is the answer for a file that is too large to compare.
func (g gitWorkspace) shortDiff(result gitDiff, err error) (gitDiff, error) {
	if errors.Is(err, errGitOutputLimit) {
		result.Truncated = true
		return result, nil
	}
	return result, err
}
