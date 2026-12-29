package ade

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const referenceFileLimit = 256 << 10

type referenceProblem struct {
	status  int
	message string
}

func (e *referenceProblem) Error() string { return e.message }
func (e *referenceProblem) Unwrap() error { return errNativeInput }

func referenceFailure(path string, cause error) error {
	if !validReviewPath(path) {
		return errNativeInput
	}
	status, why := http.StatusUnprocessableEntity, "파일을 읽을 수 없습니다. 권한을 확인하고 다시 선택하세요."
	switch {
	case errors.Is(cause, unix.ENOENT), errors.Is(cause, unix.ENOTDIR):
		status, why = http.StatusNotFound, "파일이 이동했거나 삭제됐습니다. 경로를 다시 선택하고 필요한 승인을 받으세요."
	case errors.Is(cause, unix.ELOOP), errors.Is(cause, unix.EXDEV), errors.Is(cause, errWorkspaceSpecial):
		why = "링크와 특수 파일은 참조할 수 없습니다. 일반 텍스트 파일을 선택하세요."
	case errors.Is(cause, errWorkspaceLarge):
		status, why = http.StatusRequestEntityTooLarge, "참조 한도 256 KiB를 초과합니다. 파일을 줄이거나 다른 파일을 선택하세요."
	case errors.Is(cause, errWorkspaceChanged):
		status, why = http.StatusConflict, "파일이 바뀌었습니다. 다시 선택하고 필요한 승인을 받으세요."
	case cause == nil:
		why = "바이너리이거나 UTF-8 텍스트가 아닙니다. 다른 파일을 선택하세요."
	}
	return &referenceProblem{status, fmt.Sprintf("‘%s’ %s", path, why)}
}

// Reading a file is deferred until the entire batch has been approved.
// O_PATH pins the directory entry for metadata and access checks only.
// ctime detects rewrites even if the size and modification time are restored.
func referenceStamp(st unix.Stat_t) string {
	return handoffDigest([]any{st.Dev, st.Ino, st.Mode, st.Size, st.Mtim, st.Ctim})
}

func inspectReference(directory, path string) (size int64, stamp string, err error) {
	if !validReviewPath(path) {
		return 0, "", errNativeInput
	}
	root, err := openWorkspaceRoot(directory)
	if err != nil {
		return 0, "", referenceFailure(path, err)
	}
	defer root.Close()
	fd, err := workspaceOpenAt(root, path, unix.O_PATH|unix.O_NOFOLLOW)
	if err != nil {
		return 0, "", referenceFailure(path, err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, "", referenceFailure(path, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return 0, "", referenceFailure(path, errWorkspaceSpecial)
	}
	if st.Size > referenceFileLimit {
		return 0, "", referenceFailure(path, errWorkspaceLarge)
	}
	if err := unix.Faccessat(fd, "", unix.R_OK, unix.AT_EMPTY_PATH|unix.AT_EACCESS); err != nil {
		return 0, "", referenceFailure(path, err)
	}
	return st.Size, referenceStamp(st), nil
}

// Reopen through the same restricted Workspace reader used by the editor.
// Check the descriptor before and after the read, plus the path afterwards.
// Native receives immutable bytes and cannot reopen a different file.
func nativeFileReference(directory, path, expected string) (obj, error) {
	if !validReviewPath(path) {
		return nil, errNativeInput
	}
	root, err := openWorkspaceRoot(directory)
	if err != nil {
		return nil, referenceFailure(path, err)
	}
	defer root.Close()
	file, err := openWorkspaceFile(root, path)
	if err != nil {
		return nil, referenceFailure(path, err)
	}
	defer file.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &st); err != nil {
		return nil, referenceFailure(path, err)
	}
	stamp := referenceStamp(st)
	if expected != "" && expected != stamp {
		return nil, referenceFailure(path, errWorkspaceChanged)
	}
	if st.Size > referenceFileLimit {
		return nil, referenceFailure(path, errWorkspaceLarge)
	}
	data, err := io.ReadAll(io.LimitReader(file, referenceFileLimit+1))
	if err != nil {
		return nil, referenceFailure(path, err)
	}
	if len(data) > referenceFileLimit {
		return nil, referenceFailure(path, errWorkspaceLarge)
	}
	if err := unix.Fstat(int(file.Fd()), &st); err != nil || stamp != referenceStamp(st) || int64(len(data)) != st.Size {
		return nil, referenceFailure(path, errWorkspaceChanged)
	}
	current, err := workspaceLstat(root, path)
	if err != nil || referenceStamp(current) != stamp {
		return nil, referenceFailure(path, errWorkspaceChanged)
	}
	if !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
		return nil, referenceFailure(path, nil)
	}
	uri := url.URL{Scheme: "file", Path: filepath.Join(directory, path)}
	return obj{"name": path, "uri": "data:text/plain;base64," + base64.StdEncoding.EncodeToString(data), "source": obj{"type": "uri", "uri": uri.String()}}, nil
}

type deferredReference struct {
	index     int
	part      transferPart
	directory string
}

func (s *State) fillApprovedFiles(ctx context.Context, row Session, pending []deferredReference, files []any) error {
	for _, held := range pending {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		part := held.part
		from, ok := s.resolveCrossRefTarget(row, part.selection)
		if !ok || from.workspace.ID != part.SourceWorkspace || from.workspace.Directory != held.directory ||
			from.project.ID != part.Target || from.value != part.Value {
			return referenceFailure(part.Value, errWorkspaceChanged)
		}
		file, err := nativeFileReference(held.directory, part.Value, part.stamp)
		if err != nil {
			return err
		}
		files[held.index] = file
	}
	return nil
}
