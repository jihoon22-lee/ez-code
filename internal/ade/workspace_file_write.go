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
	// Reject writes into .git metadata
	firstSeg, _, _ := strings.Cut(in.Path, "/")
	if firstSeg == ".git" {
		http.Error(w, ".git 내부 파일은 직접 수정할 수 없습니다.", http.StatusForbidden)
		return
	}
	_, workspace, release, ok := s.acquireWorkspace(w, r)
	if !ok {
		return
	}
	defer release()

	if s.registry != nil {
		unlock, err := s.workflows.admitWorkspaceWrite(r.Context(), workspace)
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		defer unlock()
	}

	root, err := openWorkspaceRoot(workspace.Directory)
	if err != nil {
		writeWorkspaceFileError(w, err)
		return
	}
	defer root.Close()

	// Optimistic concurrency check if ETag was supplied
	if in.ETag != "" {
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

	// Preserve existing mode if file exists, otherwise 0644
	mode := os.FileMode(0644)
	if info, statErr := workspaceLstat(root, in.Path); statErr == nil {
		if info.Mode&unix.S_IFMT == unix.S_IFLNK {
			http.Error(w, "심볼릭 링크는 편집할 수 없습니다.", http.StatusBadRequest)
			return
		}
		mode = os.FileMode(info.Mode & 0777)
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
	_, writeErr := tmpFile.Write(data)
	syncErr := tmpFile.Sync()
	closeErr := tmpFile.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		_ = unix.Unlinkat(parentFD, tmpName, 0)
		http.Error(w, "파일을 저장하지 못했습니다.", http.StatusInternalServerError)
		return
	}
	if err := unix.Renameat(parentFD, tmpName, parentFD, basePart); err != nil {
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
