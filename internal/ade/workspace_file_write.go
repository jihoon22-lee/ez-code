package ade

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const maxWorkspaceWriteBytes = workspaceFileLimit

// In JSON one byte can take six bytes (e.g. form feed or an escaped
// ampersand). Bound the envelope separately from the decoded UTF-8 file.
const maxWorkspaceWriteRequest = 6*maxWorkspaceWriteBytes + 32<<10

var skipSearchDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"dist":         true,
	"build":        true,
	"vendor":       true,
	".venv":        true,
	"venv":         true,
	"__pycache__":  true,
	".next":        true,
	"target":       true,
	".cache":       true,
}

func fileContentETag(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *State) writeWorkspaceFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		ETag    string `json:"etag"`
	}
	if !inputLimit(w, r, &in, maxWorkspaceWriteRequest) {
		return
	}
	if len(in.Content) > maxWorkspaceWriteBytes {
		http.Error(w, "파일 내용은 UTF-8 기준 1 MiB까지 저장할 수 있습니다.", http.StatusBadRequest)
		return
	}
	if !validWorkspacePath(in.Path) || !utf8.ValidString(in.Content) {
		http.Error(w, "파일 경로와 UTF-8 내용을 확인하세요.", http.StatusBadRequest)
		return
	}
	// Reject writes into Git metadata at any depth, as create, rename and
	// delete do: a nested repository's config and hooks are executable too.
	if isGitMetadataPath(in.Path) {
		http.Error(w, ".git 내부 파일은 직접 수정할 수 없습니다.", http.StatusForbidden)
		return
	}
	_, workspace, release, ok := s.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()

	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	defer root.Close()

	// The ETag names the content this save replaces. A save without one has
	// not read the file (a preview over the read limit carries no ETag), so
	// it may only create a file that is not there yet.
	var previous *unix.Stat_t
	info, statErr := workspaceLstat(root, in.Path)
	switch {
	case statErr == nil && info.Mode&unix.S_IFMT == unix.S_IFLNK:
		http.Error(w, "심볼릭 링크는 편집할 수 없습니다.", http.StatusBadRequest)
		return
	case statErr != nil && !errors.Is(statErr, os.ErrNotExist):
		writeWorkspaceFileError(w, statErr)
		return
	case in.ETag == "" && statErr == nil:
		http.Error(w, "이미 있는 파일입니다. 최신 내용을 다시 불러온 뒤 저장하세요.", http.StatusConflict)
		return
	case in.ETag != "" && statErr != nil:
		http.Error(w, "파일이 외부에서 삭제되었습니다. 새로고침 후 다시 시도하세요.", http.StatusConflict)
		return
	case in.ETag != "":
		existing, _, readErr := readWorkspaceBytes(root, in.Path, maxWorkspaceWriteBytes)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) && !errors.Is(readErr, errWorkspaceLarge) {
			writeWorkspaceFileError(w, readErr)
			return
		}
		if readErr != nil || fileContentETag(existing) != in.ETag {
			http.Error(w, "파일이 외부에서 변경되었습니다. 최신 내용을 다시 불러온 뒤 저장하세요.", http.StatusConflict)
			return
		}
		previous = &info
	}

	// Open parent directory safely via openat2 (no symlink escape)
	dirPart := filepath.Dir(in.Path)
	basePart := filepath.Base(in.Path)
	if dirPart == "" {
		dirPart = "."
	}
	parentFD, err := workspaceOpenAt(root, dirPart, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	parentFile := os.NewFile(uintptr(parentFD), "workspace parent")
	defer parentFile.Close()

	data := []byte(in.Content)
	if err := publishWorkspaceFile(parentFD, basePart, data, previous); err != nil {
		switch {
		case errors.Is(err, unix.EEXIST):
			http.Error(w, "이미 있는 파일입니다. 최신 내용을 다시 불러온 뒤 저장하세요.", http.StatusConflict)
		case errors.Is(err, errWorkspaceChanged):
			http.Error(w, "파일이 외부에서 변경되었습니다. 최신 내용을 다시 불러온 뒤 저장하세요.", http.StatusConflict)
		default:
			http.Error(w, "파일을 저장하지 못했습니다.", http.StatusInternalServerError)
		}
		return
	}

	var mtime int64
	if st, err := workspaceLstat(root, in.Path); err == nil {
		mtime = st.Mtim.Sec*1000 + st.Mtim.Nsec/1e6
	}
	s.treeCache.invalidatePaths(workspace.ID, []string{in.Path})
	writeJSON(w, obj{
		"path":  in.Path,
		"size":  len(data),
		"etag":  fileContentETag(data),
		"mtime": mtime,
	})
}

// publishWorkspaceFile exposes only a complete file, both for New file
// and for Save. The parent stays pinned until the name is installed.
func publishWorkspaceFile(parent int, name string, data []byte, previous *unix.Stat_t) error {
	mode := uint32(0666) // a new file follows the user's umask
	if previous != nil {
		mode = previous.Mode & 0777
	}
	tmp := ".ez-edit-" + token()[:12]
	fd, err := unix.Openat(parent, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, mode)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), tmp)
	if previous != nil {
		// The umask on the temporary file must not change an existing mode.
		err = unix.Fchmod(fd, mode)
	}
	if err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = installWorkspaceFile(parent, tmp, name, previous)
	}
	if err != nil {
		_ = unix.Unlinkat(parent, tmp, 0)
	}
	return err
}

func installWorkspaceFile(parent int, tmp, name string, previous *unix.Stat_t) error {
	if previous == nil {
		err := unix.Renameat2(parent, tmp, parent, name, unix.RENAME_NOREPLACE)
		if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) {
			// Link creates a new name exclusively too. A plain rename here
			// could silently replace a file created while we wrote the data.
			err = unix.Linkat(parent, tmp, parent, name, 0)
			if err == nil {
				_ = unix.Unlinkat(parent, tmp, 0)
			}
		}
		return err
	}
	// The project lock serializes editors in this Daemon. Check again for
	// outside changes made since the ETag check, including during fsync.
	var current unix.Stat_t
	if err := unix.Fstatat(parent, name, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil ||
		current.Dev != previous.Dev || current.Ino != previous.Ino || current.Size != previous.Size ||
		current.Mtim != previous.Mtim || current.Ctim != previous.Ctim {
		return errWorkspaceChanged
	}
	return unix.Renameat(parent, tmp, parent, name)
}

func (s *State) listWorkspaceFilesFlat(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 500 {
			limit = n
		}
	}
	_, workspace, release, ok := s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()
	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	defer root.Close()

	files, partial, err := workspaceFlatFilesCached(r.Context(), s.treeCache, workspace, root)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	entries := files
	if len(entries) > limit {
		entries = entries[:limit]
	}
	if entries == nil {
		entries = []workspaceEntry{}
	}
	writeJSON(w, obj{"entries": entries, "truncated": partial || len(files) > limit})
}

func isGitMetadataPath(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".git" {
			return true
		}
	}
	return false
}

func (s *State) createWorkspaceEntry(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path    string `json:"path"`
		Kind    string `json:"kind"` // "file" or "directory"
		Content string `json:"content"`
	}
	if !inputLimit(w, r, &in, maxWorkspaceWriteRequest) {
		return
	}
	if in.Kind == "" {
		in.Kind = "file"
	}
	if (in.Kind != "file" && in.Kind != "directory") || !validWorkspacePath(in.Path) || isGitMetadataPath(in.Path) {
		http.Error(w, "올바른 경로와 항목 유형(file/directory)을 입력하세요.", http.StatusBadRequest)
		return
	}
	if in.Kind == "file" && (!utf8.ValidString(in.Content) || len(in.Content) > maxWorkspaceWriteBytes) {
		http.Error(w, "파일 크기(최대 1 MiB UTF-8)를 확인하세요.", http.StatusBadRequest)
		return
	}
	_, workspace, release, ok := s.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()

	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	defer root.Close()

	dirPart := filepath.Dir(in.Path)
	basePart := filepath.Base(in.Path)
	if dirPart == "" {
		dirPart = "."
	}
	// Ensure intermediate directories exist safely inside workspace root
	if dirPart != "." {
		cur := ""
		for _, seg := range strings.Split(dirPart, "/") {
			parentFD, openErr := workspaceOpenAt(root, func() string {
				if cur == "" {
					return "."
				}
				return cur
			}(), unix.O_RDONLY|unix.O_DIRECTORY)
			if openErr != nil {
				writeWorkspaceFileError(w, openErr)
				return
			}
			errMk := unix.Mkdirat(parentFD, seg, 0o777)
			_ = unix.Close(parentFD)
			if errMk != nil && !errors.Is(errMk, unix.EEXIST) {
				writeWorkspaceFileError(w, errMk)
				return
			}
			if cur == "" {
				cur = seg
			} else {
				cur = cur + "/" + seg
			}
		}
	}

	parentFD, err := workspaceOpenAt(root, dirPart, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	parentFile := os.NewFile(uintptr(parentFD), "workspace parent")
	defer parentFile.Close()

	if in.Kind == "directory" {
		if err := unix.Mkdirat(parentFD, basePart, 0o777); err != nil {
			if errors.Is(err, unix.EEXIST) {
				http.Error(w, "같은 이름의 폴더 또는 파일이 이미 존재합니다.", http.StatusConflict)
				return
			}
			writeWorkspaceFileError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		s.treeCache.invalidatePaths(workspace.ID, []string{in.Path})
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, obj{"path": in.Path, "kind": "directory"})
		return
	}

	data := []byte(in.Content)
	if err := publishWorkspaceFile(parentFD, basePart, data, nil); err != nil {
		if errors.Is(err, unix.EEXIST) {
			http.Error(w, "같은 이름의 파일이 이미 존재합니다.", http.StatusConflict)
		} else {
			http.Error(w, "파일을 생성하지 못했습니다.", http.StatusInternalServerError)
		}
		return
	}
	s.treeCache.invalidatePaths(workspace.ID, []string{in.Path})
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, obj{"path": in.Path, "kind": "file", "size": len(data), "etag": fileContentETag(data)})
}

func (s *State) renameWorkspaceEntry(w http.ResponseWriter, r *http.Request) {
	var in struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if !input(w, r, &in) {
		return
	}
	if !validWorkspacePath(in.From) || !validWorkspacePath(in.To) || isGitMetadataPath(in.From) || isGitMetadataPath(in.To) {
		http.Error(w, "올바른 원본 및 대상 경로를 입력하세요.", http.StatusBadRequest)
		return
	}
	if in.From == in.To {
		writeJSON(w, obj{"from": in.From, "to": in.To})
		return
	}
	_, workspace, release, ok := s.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()

	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	defer root.Close()

	// Refuse renaming symlinks
	info, err := workspaceLstat(root, in.From)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	if info.Mode&unix.S_IFMT == unix.S_IFLNK {
		http.Error(w, "심볼릭 링크는 이름을 변경할 수 없습니다.", http.StatusBadRequest)
		return
	}
	if _, err := workspaceLstat(root, in.To); err == nil {
		http.Error(w, "대상 경로에 파일 또는 폴더가 이미 존재합니다.", http.StatusConflict)
		return
	}

	fromDir := filepath.Dir(in.From)
	if fromDir == "" {
		fromDir = "."
	}
	toDir := filepath.Dir(in.To)
	if toDir == "" {
		toDir = "."
	}
	fromParentFD, err := workspaceOpenAt(root, fromDir, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	defer unix.Close(fromParentFD)

	toParentFD, err := workspaceOpenAt(root, toDir, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	defer unix.Close(toParentFD)

	if err := unix.Renameat2(fromParentFD, filepath.Base(in.From), toParentFD, filepath.Base(in.To), unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.EEXIST) {
			http.Error(w, "대상 경로에 파일 또는 폴더가 이미 존재합니다.", http.StatusConflict)
			return
		}
		writeWorkspaceFileError(w, err)
		return
	}
	s.treeCache.invalidatePaths(workspace.ID, []string{in.From, in.To})
	writeJSON(w, obj{"from": in.From, "to": in.To})
}

func (s *State) deleteWorkspaceEntry(w http.ResponseWriter, r *http.Request) {
	// Spaces, including leading and trailing ones, are part of the filename.
	path := r.URL.Query().Get("path")
	if !validWorkspacePath(path) || isGitMetadataPath(path) {
		http.Error(w, "올바른 삭제 경로를 입력하세요.", http.StatusBadRequest)
		return
	}
	_, workspace, release, ok := s.lockWorkspace(w, r, true)
	if !ok {
		return
	}
	defer release()

	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	defer root.Close()

	info, err := workspaceLstat(root, path)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	if info.Mode&unix.S_IFMT == unix.S_IFLNK {
		http.Error(w, "심볼릭 링크는 삭제할 수 없습니다.", http.StatusBadRequest)
		return
	}

	dirPart := filepath.Dir(path)
	if dirPart == "" {
		dirPart = "."
	}
	parentFD, err := workspaceOpenAt(root, dirPart, unix.O_RDONLY|unix.O_DIRECTORY)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	defer unix.Close(parentFD)

	flags := 0
	if info.Mode&unix.S_IFMT == unix.S_IFDIR {
		flags = unix.AT_REMOVEDIR
	}
	if err := unix.Unlinkat(parentFD, filepath.Base(path), flags); err != nil {
		if errors.Is(err, unix.ENOTEMPTY) {
			http.Error(w, "비어 있지 않은 폴더는 삭제할 수 없습니다. 내부 파일을 먼저 삭제하세요.", http.StatusConflict)
			return
		}
		writeWorkspaceFileError(w, err)
		return
	}
	s.treeCache.invalidatePaths(workspace.ID, []string{path})
	w.WriteHeader(http.StatusNoContent)
}
