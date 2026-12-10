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

const maxWorkspaceWriteBytes = 1 << 20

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
	if !inputLimit(w, r, &in, maxWorkspaceWriteBytes+16384) {
		return
	}
	if !validWorkspacePath(in.Path) || !utf8.ValidString(in.Content) || len(in.Content) > maxWorkspaceWriteBytes {
		http.Error(w, "파일 경로와 내용 크기(최대 1 MiB UTF-8)를 확인하세요.", http.StatusBadRequest)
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
	creating := in.ETag == ""
	if creating {
		info, statErr := workspaceLstat(root, in.Path)
		if statErr == nil && info.Mode&unix.S_IFMT != unix.S_IFLNK {
			http.Error(w, "이미 있는 파일입니다. 최신 내용을 다시 불러온 뒤 저장하세요.", http.StatusConflict)
			return
		}
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			writeWorkspaceFileError(w, statErr)
			return
		}
	} else {
		existing, _, readErr := readWorkspaceBytes(root, in.Path, maxWorkspaceWriteBytes)
		if readErr != nil {
			if errors.Is(readErr, unix.ENOENT) {
				http.Error(w, "파일이 외부에서 삭제되었습니다. 새로고침 후 다시 시도하세요.", http.StatusConflict)
				return
			}
			writeWorkspaceFileError(w, readErr)
			return
		}
		if fileContentETag(existing) != in.ETag {
			http.Error(w, "파일이 외부에서 변경되었습니다. 최신 내용을 다시 불러온 뒤 저장하세요.", http.StatusConflict)
			return
		}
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

	// A new file gets what the user's umask leaves of 0666, as an editor
	// would give it. An existing file keeps its mode exactly.
	mode := os.FileMode(0666)
	existing := false
	if info, statErr := workspaceLstat(root, in.Path); statErr == nil {
		if info.Mode&unix.S_IFMT == unix.S_IFLNK {
			http.Error(w, "심볼릭 링크는 편집할 수 없습니다.", http.StatusBadRequest)
			return
		}
		mode = os.FileMode(info.Mode & 0777)
		existing = true
	}

	// Atomic write via temp file in the pinned parent directory + renameat
	tmpName := ".ez-edit-" + token()[:12]
	tmpFD, err := unix.Openat(parentFD, tmpName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, uint32(mode))
	if err != nil {
		http.Error(w, "임시 파일을 생성할 수 없습니다.", http.StatusInternalServerError)
		return
	}
	tmpFile := os.NewFile(uintptr(tmpFD), tmpName)
	data := []byte(in.Content)
	if existing {
		// The umask applied to the temporary file. A 0664 file saved under
		// 022 must not come back as 0644.
		if err := unix.Fchmod(tmpFD, uint32(mode)); err != nil {
			_ = tmpFile.Close()
			_ = unix.Unlinkat(parentFD, tmpName, 0)
			http.Error(w, "임시 파일을 생성할 수 없습니다.", http.StatusInternalServerError)
			return
		}
	}
	_, writeErr := tmpFile.Write(data)
	syncErr := tmpFile.Sync()
	closeErr := tmpFile.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = unix.Unlinkat(parentFD, tmpName, 0)
		http.Error(w, "파일을 저장하지 못했습니다.", http.StatusInternalServerError)
		return
	}
	err = unix.ENOSYS
	if creating {
		// Never replace a file that appeared after the check above.
		err = unix.Renameat2(parentFD, tmpName, parentFD, basePart, unix.RENAME_NOREPLACE)
		if errors.Is(err, unix.EEXIST) {
			_ = unix.Unlinkat(parentFD, tmpName, 0)
			http.Error(w, "이미 있는 파일입니다. 최신 내용을 다시 불러온 뒤 저장하세요.", http.StatusConflict)
			return
		}
	}
	// A filesystem without RENAME_NOREPLACE falls back to the plain rename.
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.ENOTSUP) {
		err = unix.Renameat(parentFD, tmpName, parentFD, basePart)
	}
	if err != nil {
		_ = unix.Unlinkat(parentFD, tmpName, 0)
		http.Error(w, "파일을 교체하지 못했습니다.", http.StatusInternalServerError)
		return
	}

	var st unix.Stat_t
	var mtime int64
	if info, err := workspaceLstat(root, in.Path); err == nil {
		st = info
		mtime = st.Mtim.Sec*1000 + st.Mtim.Nsec/1e6
	}
	writeJSON(w, obj{
		"path":  in.Path,
		"size":  len(data),
		"etag":  fileContentETag(data),
		"mtime": mtime,
	})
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

	dirs := []string{""}
	entries := []workspaceEntry{}
	visited := 0
	for len(dirs) > 0 && len(entries) < limit && visited < 4096 {
		dir := dirs[0]
		dirs = dirs[1:]
		var cursor *workspaceTreeCursor
		for {
			if r.Context().Err() != nil {
				return
			}
			page, next, err := workspaceTree(root, dir, cursor)
			if err != nil {
				break
			}
			for _, e := range page {
				visited++
				if visited > 4096 || len(entries) >= limit {
					break
				}
				if e.Kind == "directory" {
					if !skipSearchDirs[e.Name] {
						dirs = append(dirs, e.Path)
					}
					continue
				}
				if e.Kind == "file" {
					entries = append(entries, e)
				}
			}
			if next == nil || len(entries) >= limit {
				break
			}
			cursor = next
		}
	}
	writeJSON(w, obj{"entries": entries})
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
	if !inputLimit(w, r, &in, maxWorkspaceWriteBytes+4096) {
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
		w.WriteHeader(http.StatusCreated)
		writeJSON(w, obj{"path": in.Path, "kind": "directory"})
		return
	}

	fd, err := unix.Openat(parentFD, basePart, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, 0o666)
	if err != nil {
		if errors.Is(err, unix.EEXIST) {
			http.Error(w, "같은 이름의 파일이 이미 존재합니다.", http.StatusConflict)
			return
		}
		writeWorkspaceFileError(w, err)
		return
	}
	f := os.NewFile(uintptr(fd), basePart)
	data := []byte(in.Content)
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = unix.Unlinkat(parentFD, basePart, 0)
		http.Error(w, "파일을 생성하지 못했습니다.", http.StatusInternalServerError)
		return
	}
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
	writeJSON(w, obj{"from": in.From, "to": in.To})
}

func (s *State) deleteWorkspaceEntry(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSpace(r.URL.Query().Get("path"))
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
	w.WriteHeader(http.StatusNoContent)
}
