package ade

import (
	"bytes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const (
	workspacePathResolution = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS
	workspaceFileLimit      = 1 << 20
	workspaceTextPreview    = 256 << 10
	workspaceTreePageSize   = 128
	workspaceTreeScanLimit  = 4096
)

var (
	errWorkspacePath    = errors.New("invalid workspace relative path")
	errWorkspaceSpecial = errors.New("unsupported workspace file type")
	errWorkspaceLarge   = errors.New("workspace file exceeds read limit")
	errWorkspaceChanged = errors.New("workspace directory changed")
)

func validWorkspacePath(path string) bool {
	if path == "" || len(path) >= unix.PathMax || !utf8.ValidString(path) || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validReviewPath(path string) bool {
	if len(path) > 1024 || !validWorkspacePath(path) {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if part == ".git" {
			return false
		}
	}
	return true
}

func openWorkspaceRoot(directory string) (*os.File, error) {
	if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory || directory == "/" {
		return nil, errWorkspacePath
	}
	host, err := unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(host)
	// The registered workspace may itself be a mount. Restrict mount
	// traversal only after pinning this explicit root descriptor.
	fd, err := unix.Openat2(host, strings.TrimPrefix(directory, "/"), &unix.OpenHow{
		Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: workspacePathResolution,
	})
	if err != nil {
		return nil, err
	}
	root := os.NewFile(uintptr(fd), "workspace root")
	if err := workspaceFilesystem(fd); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

func workspaceFilesystem(fd int) error {
	var fs unix.Statfs_t
	if err := unix.Fstatfs(fd, &fs); err != nil {
		return err
	}
	const (
		configfsMagic = 0x62656570
		mqueueMagic   = 0x19800202
	)
	switch fs.Type {
	case unix.PROC_SUPER_MAGIC, unix.SYSFS_MAGIC, unix.CGROUP_SUPER_MAGIC, unix.CGROUP2_SUPER_MAGIC,
		unix.DEBUGFS_MAGIC, unix.TRACEFS_MAGIC, unix.SECURITYFS_MAGIC, unix.DEVPTS_SUPER_MAGIC,
		unix.BPF_FS_MAGIC, unix.NSFS_MAGIC, unix.BINFMTFS_MAGIC, configfsMagic, mqueueMagic:
		return errWorkspaceSpecial
	}
	return nil
}

func workspaceOpenAt(root *os.File, path string, flags uint64) (int, error) {
	if path != "." && !validWorkspacePath(path) {
		return -1, errWorkspacePath
	}
	return unix.Openat2(int(root.Fd()), path, &unix.OpenHow{
		Flags: flags | unix.O_CLOEXEC, Resolve: workspacePathResolution | unix.RESOLVE_NO_XDEV,
	})
}

// workspaceLstat may describe a terminal symlink. Intermediate links and
// mount crossings are still rejected by the kernel.
func workspaceLstat(root *os.File, path string) (unix.Stat_t, error) {
	var info unix.Stat_t
	fd, err := workspaceOpenAt(root, path, unix.O_PATH|unix.O_NOFOLLOW)
	if err != nil {
		return info, err
	}
	defer unix.Close(fd)
	err = unix.Fstat(fd, &info)
	return info, err
}

func openWorkspaceFile(root *os.File, path string) (*os.File, error) {
	if !validWorkspacePath(path) {
		return nil, errWorkspacePath
	}
	reference, err := workspaceOpenAt(root, path, unix.O_PATH)
	if err != nil {
		return nil, err
	}
	defer unix.Close(reference)
	var info unix.Stat_t
	if err := unix.Fstat(reference, &info); err != nil {
		return nil, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, errWorkspaceSpecial
	}
	// The O_PATH descriptor pins the checked inode. Reopening this
	// kernel-generated procfs reference never resolves the user's path again.
	fd, err := unix.Open("/proc/self/fd/"+strconv.Itoa(reference), unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	var opened unix.Stat_t
	if err = unix.Fstat(fd, &opened); err != nil || info.Dev != opened.Dev || info.Ino != opened.Ino || opened.Mode&unix.S_IFMT != unix.S_IFREG {
		unix.Close(fd)
		if err != nil {
			return nil, err
		}
		return nil, errWorkspaceChanged
	}
	return os.NewFile(uintptr(fd), "workspace file"), nil
}

func readWorkspaceBytes(root *os.File, path string, max int64) ([]byte, int64, error) {
	file, err := openWorkspaceFile(root, path)
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, 0, err
	}
	if info.Size() > max {
		return nil, info.Size(), errWorkspaceLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, max+1))
	if err != nil {
		return nil, 0, err
	}
	size := int64(len(data))
	if size > max {
		if updated, err := file.Stat(); err == nil && updated.Size() > size {
			size = updated.Size()
		}
		return nil, size, errWorkspaceLarge
	}
	return data, size, nil
}

type workspaceFilePreview struct {
	Path      string  `json:"path"`
	Kind      string  `json:"kind"`
	Size      int64   `json:"size"`
	Text      *string `json:"text,omitempty"`
	Content   *string `json:"content,omitempty"`
	Binary    bool    `json:"binary,omitempty"`
	ETag      string  `json:"etag,omitempty"`
	Truncated bool    `json:"truncated,omitempty"`
}

func workspaceFile(root *os.File, path string, edit bool) (workspaceFilePreview, error) {
	data, size, err := readWorkspaceBytes(root, path, workspaceFileLimit)
	result := workspaceFilePreview{Path: path, Size: size}
	if errors.Is(err, errWorkspaceLarge) {
		result.Kind, result.Truncated = "large", true
		return result, nil
	}
	if err != nil {
		return result, err
	}
	if !utf8.Valid(data) || bytes.IndexFunc(data, func(r rune) bool {
		return r == 0x7f || r < 0x20 && r != '\t' && r != '\n' && r != '\r' && r != '\f'
	}) >= 0 {
		result.Kind = "binary"
		result.Binary = true
		return result, nil
	}
	etag := fileContentETag(data)
	if !edit && len(data) > workspaceTextPreview {
		size := workspaceTextPreview
		for !utf8.RuneStart(data[size]) {
			size--
		}
		data = data[:size]
		result.Truncated = true
	}
	text := string(data)
	result.Kind, result.Content = "text", &text
	// Normal previews retain the original response. The editor needs one
	// complete copy, not two copies of a potentially 1 MiB document.
	if !edit {
		result.Text = &text
	}
	if !result.Truncated {
		result.ETag = etag
	}
	return result, nil
}

type workspaceEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
	Size *int64 `json:"size,omitempty"`
}

type workspaceDirectoryStamp struct {
	Dev, Ino uint64
	Modified unix.Timespec
	Changed  unix.Timespec
}

type workspaceTreeCursor struct {
	Directory workspaceDirectoryStamp
	Offset    int64
	Cached    bool `json:",omitempty"`
}

func workspaceStamp(fd int) (workspaceDirectoryStamp, error) {
	var info unix.Stat_t
	err := unix.Fstat(fd, &info)
	return workspaceDirectoryStamp{Dev: info.Dev, Ino: info.Ino, Modified: info.Mtim, Changed: info.Ctim}, err
}

// Directory cookies are filesystem-defined. Return a bounded page and seek
// to the last returned entry's cookie only while the directory stamp matches.
func workspaceTree(root *os.File, path string, cursor *workspaceTreeCursor) ([]workspaceEntry, *workspaceTreeCursor, error) {
	dirPath := path
	if dirPath == "" {
		dirPath = "."
	}
	fd, err := workspaceOpenAt(root, dirPath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK)
	if err != nil {
		return nil, nil, err
	}
	defer unix.Close(fd)
	stamp, err := workspaceStamp(fd)
	if err != nil {
		return nil, nil, err
	}
	entries, next, err := workspaceTreePage(root, fd, path, stamp, cursor)
	if err != nil {
		return nil, nil, err
	}
	// Re-resolve the directory from the root. A descriptor is safe to
	// inspect, but its entries cannot be published under a now-different path.
	finalFD, err := workspaceOpenAt(root, dirPath, unix.O_PATH|unix.O_DIRECTORY)
	if err != nil {
		return nil, nil, errWorkspaceChanged
	}
	defer unix.Close(finalFD)
	final, err := workspaceStamp(finalFD)
	if err != nil || final != stamp {
		return nil, nil, errWorkspaceChanged
	}
	return entries, next, nil
}

func workspaceTreePage(root *os.File, fd int, path string, stamp workspaceDirectoryStamp, cursor *workspaceTreeCursor) ([]workspaceEntry, *workspaceTreeCursor, error) {
	offset := int64(0)
	if cursor != nil {
		if cursor.Directory != stamp || cursor.Offset <= 0 {
			return nil, nil, errWorkspaceChanged
		}
		if _, err := unix.Seek(fd, cursor.Offset, io.SeekStart); err != nil {
			return nil, nil, errWorkspaceChanged
		}
		offset = cursor.Offset
	}
	entries := make([]workspaceEntry, 0, workspaceTreePageSize)
	buffer := make([]byte, 16<<10)
	scanned := 0
	for {
		n, err := unix.ReadDirent(fd, buffer)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if n == 0 {
			return entries, nil, nil
		}
		for data := buffer[:n]; len(data) > 0; {
			name, next, consumed, err := workspaceDirent(data)
			if err != nil {
				return nil, nil, err
			}
			data = data[consumed:]
			if scanned == workspaceTreeScanLimit {
				return entries, &workspaceTreeCursor{Directory: stamp, Offset: offset}, nil
			}
			scanned++
			if name != "" && validWorkspacePath(name) && !strings.Contains(name, "/") {
				var info unix.Stat_t
				if err := unix.Fstatat(fd, name, &info, unix.AT_SYMLINK_NOFOLLOW); err == nil {
					if len(entries) == workspaceTreePageSize {
						return entries, &workspaceTreeCursor{Directory: stamp, Offset: offset}, nil
					}
					itemPath := name
					if path != "" {
						itemPath = path + "/" + name
					}
					entries = append(entries, workspaceTreeEntry(name, itemPath, info))
				}
			}
			offset = next
		}
	}
}

// Linux getdents64 encodes inode, offset, record length, type and a NUL-
// terminated name at this fixed ABI layout across our Linux architectures.
func workspaceDirent(data []byte) (name string, next int64, consumed int, err error) {
	const nameStart = 19
	if len(data) <= nameStart {
		return "", 0, 0, errors.New("invalid native directory record")
	}
	length := int(binary.NativeEndian.Uint16(data[16:18]))
	if length <= nameStart || length > len(data) {
		return "", 0, 0, errors.New("invalid native directory record length")
	}
	raw := data[nameStart:length]
	end := bytes.IndexByte(raw, 0)
	if end == -1 {
		return "", 0, 0, errors.New("invalid native directory name")
	}
	if binary.NativeEndian.Uint64(data[:8]) != 0 {
		name = string(raw[:end])
	}
	return name, int64(binary.NativeEndian.Uint64(data[8:16])), length, nil
}

func workspaceTreeEntry(name, path string, info unix.Stat_t) workspaceEntry {
	entry := workspaceEntry{Name: name, Path: path, Kind: "other"}
	switch info.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		entry.Kind, entry.Size = "file", &info.Size
	case unix.S_IFDIR:
		entry.Kind = "directory"
	case unix.S_IFLNK:
		entry.Kind = "symlink"
	}
	return entry
}

func workspaceTreeContext(project Project, workspace Workspace, path string) []byte {
	owner, _ := json.Marshal([]string{project.ID, workspace.ID, workspace.Host, workspace.Directory, path})
	return append([]byte("ez-code/workspace-tree/1\x00"), owner...)
}

func sealWorkspaceCursor(aead cipher.AEAD, scope []byte, cursor *workspaceTreeCursor) (string, error) {
	if aead == nil {
		return "", errors.New("workspace cursor encryption unavailable")
	}
	payload, err := json.Marshal(cursor)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, payload, scope)), nil
}

func readWorkspaceCursor(aead cipher.AEAD, scope []byte, value string) (*workspaceTreeCursor, error) {
	if value == "" {
		return nil, nil
	}
	if aead == nil || len(value) > 1024 {
		return nil, errWorkspaceChanged
	}
	token, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(token) <= aead.NonceSize() {
		return nil, errWorkspaceChanged
	}
	nonce := token[:aead.NonceSize()]
	data, err := aead.Open(nil, nonce, token[len(nonce):], scope)
	var cursor workspaceTreeCursor
	if err != nil || json.Unmarshal(data, &cursor) != nil || cursor.Offset <= 0 {
		return nil, errWorkspaceChanged
	}
	return &cursor, nil
}

func workspaceFileQuery(r *http.Request, tree bool) (path, cursor string, err error) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return "", "", errWorkspacePath
	}
	for key, values := range query {
		if len(values) != 1 || (key != "path" && !(tree && key == "cursor") && !(!tree && key == "view" && values[0] == "edit")) {
			return "", "", errWorkspacePath
		}
	}
	path = query.Get("path")
	if tree && path == "." {
		path = ""
	}
	if !(tree && path == "") && !validWorkspacePath(path) {
		return "", "", errWorkspacePath
	}
	return path, query.Get("cursor"), nil
}

func writeWorkspaceFileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errWorkspacePath), errors.Is(err, unix.ELOOP), errors.Is(err, unix.EXDEV):
		http.Error(w, "작업 경로 안의 링크가 아닌 상대 경로를 선택하세요.", http.StatusBadRequest)
	case errors.Is(err, errWorkspaceChanged), errors.Is(err, unix.EAGAIN):
		http.Error(w, "파일 목록이 변경되었습니다. 다시 불러오세요.", http.StatusConflict)
	case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ENOTDIR):
		http.Error(w, "폴더 또는 파일을 찾을 수 없습니다.", http.StatusNotFound)
	case errors.Is(err, errWorkspaceSpecial):
		http.Error(w, "이 파일 종류는 열 수 없습니다.", http.StatusUnprocessableEntity)
	case errors.Is(err, unix.EPERM), errors.Is(err, unix.EACCES):
		http.Error(w, "작업 경로에 접근할 수 없습니다.", http.StatusForbidden)
	default:
		http.Error(w, "작업 경로에서 파일을 읽을 수 없습니다.", http.StatusServiceUnavailable)
	}
}

func (s *State) fileRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/workspaces/{workspace}/search", s.workspaceSearch)
	mux.HandleFunc("GET /api/workspaces/{workspace}/files", s.listWorkspaceFilesFlat)
	mux.HandleFunc("PUT /api/workspaces/{workspace}/file", s.writeWorkspaceFile)
	mux.HandleFunc("POST /api/workspaces/{workspace}/file", s.createWorkspaceEntry)
	mux.HandleFunc("POST /api/workspaces/{workspace}/rename", s.renameWorkspaceEntry)
	mux.HandleFunc("DELETE /api/workspaces/{workspace}/file", s.deleteWorkspaceEntry)
	mux.HandleFunc("GET /api/workspaces/{workspace}/tree", func(w http.ResponseWriter, r *http.Request) {
		path, token, err := workspaceFileQuery(r, true)
		if err != nil {
			writeWorkspaceFileError(w, err)
			return
		}
		project, workspace, release, ok := s.acquireWorkspace(w, r)
		if !ok {
			return
		}
		defer release()
		scope := workspaceTreeContext(project, workspace, path)
		cursor, err := readWorkspaceCursor(s.imports.cursor, scope, token)
		if err != nil {
			writeWorkspaceFileError(w, err)
			return
		}
		root, err := openWorkspaceRoot(workspace.Directory)
		if err != nil {
			writeWorkspaceFileError(w, err)
			return
		}
		defer root.Close()
		entries, next, err := workspaceTreeCached(s.treeCache, workspace, root, path, cursor)
		if err != nil {
			writeWorkspaceFileError(w, err)
			return
		}
		s.watcher.observe(workspace, path)
		result := obj{"entries": entries}
		if next != nil {
			value, err := sealWorkspaceCursor(s.imports.cursor, scope, next)
			if err != nil {
				writeWorkspaceFileError(w, err)
				return
			}
			result["nextCursor"] = value
		}
		writeJSON(w, result)
	})
	mux.HandleFunc("GET /api/workspaces/{workspace}/file", func(w http.ResponseWriter, r *http.Request) {
		path, _, err := workspaceFileQuery(r, false)
		if err != nil {
			writeWorkspaceFileError(w, err)
			return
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
		preview, err := workspaceFile(root, path, r.URL.Query().Get("view") == "edit")
		if err != nil {
			writeWorkspaceFileError(w, err)
			return
		}
		s.watcher.observe(workspace, filepath.Dir(path))
		writeJSON(w, preview)
	})
}
