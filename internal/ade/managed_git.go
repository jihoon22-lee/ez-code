package ade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const managedPatchLimit = 2 << 20
const managedSnapshotBytes = 16 << 20
const managedSnapshotPaths = 1024

var errManagedConflict = errors.New("원본 또는 Worktree 상태가 변경되었습니다. 변경 사항을 다시 검토하세요.")

type managedWorkspace struct {
	VerifiedSource bool   `json:"-"`
	ID             string `json:"id"`
	Project        string `json:"project"`
	Source         string `json:"source"`
	Workspace      string `json:"workspace,omitempty"`
	Base           string `json:"base"`
	Branch         string `json:"branch"`
	Status         string `json:"status"`
	Directory      string `json:"directory"`
	Commit         string `json:"commit,omitempty"`
	Common         string `json:"-"`
	// CreatedBranch is the branch (refs/heads/...) the create makes, recorded
	// before Git runs; "" for a detached worktree and for a row an earlier
	// release wrote.
	CreatedBranch string `json:"-"`
}
type managedReview struct {
	SourceCandidate string `json:"sourceCandidate,omitempty"`
	Revision        string `json:"revision"`
	Patch           string `json:"patch"`
	Applicable      bool   `json:"applicable"`
	Reason          string `json:"reason,omitempty"`
	Tree            string `json:"-"`
}

func managedGit(ctx context.Context, dir, index string, limit int, args ...string) ([]byte, error) {
	root, err := openWorkspaceRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return managedGitAt(ctx, root, index, limit, args...)
}
func managedGitAt(ctx context.Context, root *os.File, index string, limit int, args ...string) ([]byte, error) {
	dir := fmt.Sprintf("/proc/%d/fd/%d", os.Getpid(), root.Fd())
	env := []string{"GIT_AUTHOR_NAME=ez-code", "GIT_COMMITTER_NAME=ez-code", "GIT_AUTHOR_EMAIL=ez-code@localhost", "GIT_COMMITTER_EMAIL=ez-code@localhost"}
	if index != "" {
		env = append(env, "GIT_INDEX_FILE="+index)
	}
	flags := []string{"-c", "core.splitIndex=false", "-c", "core.sparseCheckout=false", "-c", "submodule.recurse=false", "-c", "core.untrackedCache=false", "-c", "commit.gpgSign=false", "-c", "merge.autoStash=false", "-c", "merge.verifySignatures=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false"}
	return gitCommand(ctx, dir, limit, env, append(flags, args...)...)
}

// Managed mutations use a full worktree root, preserve all source indexes and
// reject configurations that could spawn repository-specified programs.
func checkManagedRepo(ctx context.Context, dir, common string) error {
	// The stored key may carry the device number of an earlier mount.
	if actual := commonGitDirectory(dir); actual == "" || common != "" && !sameGitCommon(actual, common) {
		return errManagedConflict
	}
	out, err := readGit(ctx, dir, 16<<10, "config", "--name-only", "--get-regexp", `^(filter\.|diff\..*\.(command|textconv)$|merge\..*\.driver$|core\.(worktree|sparsecheckout)$|extensions\.partialclone$|remote\..*\.promisor$)`)
	if err == nil && len(out) > 0 {
		return errors.New("외부 Git 필터 또는 별도 체크아웃 설정이 있어 자동 Worktree 쓰기를 사용할 수 없습니다.")
	}
	if err != nil && !gitExit(err, 1) {
		return err
	}
	// A filter of the user's own configuration (Git LFS installed for the
	// account) is not in the repository's file, and does not run here either.
	reason, err := gitBlocked(ctx, dir, gitGuard{whole: true})
	if err == nil && reason != "" {
		err = errors.New(reason)
	}
	return err
}

// Read the back-reference of an actual linked Worktree in this repository.
// Merely reaching the same common repository does not identify its checkout.
func managedWorktreeBacklink(ctx context.Context, dir string) (string, error) {
	raw, err := managedGit(ctx, dir, "", 8192, "rev-parse", "--path-format=absolute", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != 2 || !filepath.IsAbs(lines[0]) || !filepath.IsAbs(lines[1]) || filepath.Dir(lines[0]) != filepath.Join(lines[1], "worktrees") {
		return "", errManagedConflict
	}
	adminDir, err := openWorkspaceRoot(lines[0])
	if err != nil {
		return "", err
	}
	defer adminDir.Close()
	contents, _, err := readWorkspaceBytes(adminDir, "gitdir", 8192)
	if err != nil {
		return "", err
	}
	link := strings.TrimSuffix(string(contents), "\n")
	if !filepath.IsAbs(link) {
		link = filepath.Join(lines[0], link)
	}
	return filepath.Clean(link), nil
}

func managedOID(ctx context.Context, dir string, args ...string) (string, error) {
	raw, err := managedGit(ctx, dir, "", 256, args...)
	id := strings.TrimSpace(string(raw))
	if err != nil || !validGitOID(id) {
		return "", errors.New("Git 커밋을 확인할 수 없습니다.")
	}
	return id, nil
}

func managedCommonMatches(ctx context.Context, root *os.File, common string) bool {
	if common == "" {
		return false
	}
	raw, err := managedGitAt(ctx, root, "", 8192, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return false
	}
	path, err := filepath.EvalSymlinks(strings.TrimSuffix(string(raw), "\n"))
	if err != nil {
		return false
	}
	var info unix.Stat_t
	if err := unix.Stat(path, &info); err != nil || info.Mode&unix.S_IFMT != unix.S_IFDIR {
		return false
	}
	return sameGitCommon(fmt.Sprintf("%s:%d:%d", path, info.Dev, info.Ino), common)
}

func managedOIDAt(ctx context.Context, root *os.File, args ...string) (string, error) {
	raw, err := managedGitAt(ctx, root, "", 256, args...)
	id := strings.TrimSpace(string(raw))
	if err != nil || !validGitOID(id) {
		return "", errManagedConflict
	}
	return id, nil
}

func managedSnapshotPathsFor(ctx context.Context, root *os.File) ([]byte, error) {
	tracked, err := managedGitAt(ctx, root, "", 256<<10, "diff", "--name-only", "--no-renames", "--no-ext-diff", "--no-textconv", "-z", "HEAD", "--")
	if err != nil {
		return nil, err
	}
	untracked, err := managedGitAt(ctx, root, "", 256<<10, "ls-files", "--others", "--exclude-standard", "-z", "--")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var paths []byte
	var size int64
	for _, list := range [][]byte{tracked, untracked} {
		for len(list) > 0 {
			raw, rest, found := bytes.Cut(list, []byte{0})
			if !found {
				return nil, errManagedConflict
			}
			list = rest
			path := string(raw)
			if seen[path] {
				continue
			}
			seen[path] = true
			if len(seen) > managedSnapshotPaths {
				return nil, errManagedConflict
			}
			st, err := workspaceLstat(root, path)
			if err == nil {
				mode := st.Mode & unix.S_IFMT
				if mode != unix.S_IFREG && mode != unix.S_IFLNK {
					return nil, errManagedConflict
				}
				if st.Size > managedSnapshotBytes-size {
					return nil, errManagedConflict
				}
				size += st.Size
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			paths = append(append(paths, raw...), 0)
		}
	}
	return paths, nil
}

func archiveOnlyReview(child, source *os.File, work managedWorkspace) managedReview {
	var childInfo, sourceInfo unix.Stat_t
	if unix.Fstat(int(child.Fd()), &childInfo) != nil || unix.Fstat(int(source.Fd()), &sourceInfo) != nil {
		return managedReview{}
	}
	folder := fmt.Sprintf("archive-only:%s:%s:%d:%d", work.ID, work.Base, childInfo.Dev, childInfo.Ino)
	return managedReview{Revision: reviewRevision(folder, fmt.Sprintf("%d:%d", sourceInfo.Dev, sourceInfo.Ino)), Reason: "미리보기 한도를 초과했거나 조회할 수 없습니다. Worktree 전체를 보관할 수 있습니다."}
}

// reviewRevision names what a review saw: with its first half what is in the
// folder of the Worktree, with the second what the source looked like.
func reviewRevision(folder string, source ...string) string {
	a, b := sha256.Sum256([]byte(folder)), sha256.Sum256([]byte(strings.Join(source, "\x00")))
	return fmt.Sprintf("%x%x", a[:16], b[:16])
}

// sameFolder reports whether two revisions saw the same in the folder of the
// Worktree, whatever became of the source.
func sameFolder(a, b string) bool { return len(a) == 64 && len(b) == 64 && a[:32] == b[:32] }

func reviewManaged(ctx context.Context, parent string, work managedWorkspace) (managedReview, error) {
	var review managedReview
	if err := checkManagedRepo(ctx, work.Directory, work.Common); err != nil {
		return review, err
	}
	if backlink, err := managedWorktreeBacklink(ctx, work.Directory); err != nil || backlink != filepath.Join(work.Directory, ".git") {
		return review, errManagedConflict
	}

	if err := checkManagedRepo(ctx, parent, work.Common); err != nil {
		return review, err
	}
	child, err := openWorkspaceRoot(work.Directory)
	if err != nil {
		return review, err
	}
	defer child.Close()
	source, err := openWorkspaceRoot(parent)
	if err != nil {
		return review, err
	}
	defer source.Close()
	if !managedCommonMatches(ctx, child, work.Common) || !managedCommonMatches(ctx, source, work.Common) {
		return review, errManagedConflict
	}
	manifest, err := managedSnapshotPathsFor(ctx, child)
	if err != nil {
		return archiveOnlyReview(child, source, work), nil
	}
	scratch, err := os.MkdirTemp("", "ez-code-index-")
	if err != nil {
		return review, err
	}
	defer os.RemoveAll(scratch)
	index := filepath.Join(scratch, "index")
	// A temporary Git index includes tracked and new, nonignored files without
	// staging user changes. Commit objects produced by agents are preserved too.
	if _, err = managedGitAt(ctx, child, index, 1024, "read-tree", "HEAD"); err != nil {
		return review, err
	}
	if len(manifest) > 0 {
		paths := filepath.Join(scratch, "paths")
		if err = os.WriteFile(paths, manifest, 0600); err != nil {
			return review, err
		}
		if _, err = managedGitAt(ctx, child, index, 1024, "add", "--all", "--pathspec-from-file="+paths, "--pathspec-file-nul"); err != nil {
			return review, err
		}
	}
	tree, err := managedGitAt(ctx, child, index, 256, "write-tree")
	if err != nil {
		return review, err
	}
	review.Tree = strings.TrimSpace(string(tree))
	if !validGitOID(review.Tree) {
		return review, errManagedConflict
	}
	patch, err := managedGitAt(ctx, child, "", managedPatchLimit, "diff", "--binary", "--no-color", "--no-ext-diff", "--no-textconv", "--full-index", work.Base, review.Tree, "--")
	if err != nil {
		return archiveOnlyReview(child, source, work), nil
	}
	review.Patch = string(bytes.ToValidUTF8(patch, []byte("�")))
	head, err := managedOIDAt(ctx, source, "rev-parse", "HEAD")
	if err != nil {
		return review, err
	}
	branch, branchErr := managedGitAt(ctx, source, "", 1024, "symbolic-ref", "--quiet", "HEAD")
	status, err := managedGitAt(ctx, source, "", 1<<20, "status", "--porcelain=v1", "-z", "--untracked-files=normal")
	// Only whether the source has changes matters, and a cut list has some.
	if err != nil && !errors.Is(err, errGitOutputLimit) {
		return review, err
	}
	sourceRef := strings.TrimSpace(string(branch))
	if !work.VerifiedSource && work.Status == "ready" && head == work.Base && branchErr == nil &&
		strings.HasPrefix(sourceRef, "refs/heads/") && work.Branch != sourceRef && work.Directory != parent {
		childRef, err := managedGitAt(ctx, child, "", 1024, "symbolic-ref", "--quiet", "HEAD")
		if err == nil && strings.TrimSpace(string(childRef)) == work.Branch {
			review.SourceCandidate = sourceRef
		}
	}
	review.Revision = reviewRevision(strings.Join([]string{work.ID, work.Base, review.Tree}, "\x00"), work.Branch, review.SourceCandidate, head, string(branch), string(status))
	switch {
	case work.Status == "applied":
		review.Reason = "이미 원본에 반영했습니다."
	case len(patch) == 0:
		review.Reason = "반영할 변경 사항이 없습니다."
	case head != work.Base || branchErr != nil || strings.TrimSpace(string(branch)) != work.Branch:
		review.Reason = "원본 브랜치 또는 기준 커밋이 변경되었습니다. Worktree에 수정 내용을 보존합니다."
	case len(status) != 0:
		review.Reason = "원본 작업 경로에 변경 사항이 있습니다. 원본을 정리한 후 다시 검토하세요."
	default:
		review.Applicable = true
	}
	return review, nil
}

func createManagedCommit(ctx context.Context, work managedWorkspace, tree string) (string, error) {
	return managedOID(ctx, work.Directory, "commit-tree", tree, "-p", work.Base, "-m", "Apply reviewed ez-code worktree "+work.ID)
}

func mergeManaged(ctx context.Context, parent string, work managedWorkspace) error {
	if !validGitOID(work.Commit) {
		return errManagedConflict
	}
	root, err := openWorkspaceRoot(parent)
	if err != nil {
		return err
	}
	defer root.Close()
	if !managedCommonMatches(ctx, root, work.Common) {
		return errManagedConflict
	}
	ref, err := managedGitAt(ctx, root, "", 1024, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || strings.TrimSpace(string(ref)) != work.Branch {
		return errManagedConflict
	}
	head, err := managedOIDAt(ctx, root, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head == work.Commit {
		return nil
	}
	if head != work.Base {
		return errManagedConflict
	}
	_, err = managedGitAt(ctx, root, "", 32<<10, "merge", "--ff-only", "--no-overwrite-ignore", "--no-edit", "--no-stat", work.Commit)
	return err
}

func managedTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 30*time.Second)
}
