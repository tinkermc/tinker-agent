package mc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/tinkermc/tinker-agent/gen/tinker/v1"
	"github.com/tinkermc/tinker-agent/gen/tinker/v1/tinkerv1connect"
)

// FileService implements the tinker.v1.FileService Connect RPC service.
type FileService struct {
	tinkerv1connect.UnimplementedFileServiceHandler
	serverRoot string
}

// NewFileService creates a new file service rooted at serverRoot.
func NewFileService(serverRoot string) *FileService {
	absRoot, err := filepath.Abs(serverRoot)
	if err != nil {
		absRoot = filepath.Clean(serverRoot)
	}
	return &FileService{serverRoot: absRoot}
}

// resolvePath resolves p relative to serverRoot (or accepts an absolute path
// already inside serverRoot) and rejects any path that escapes serverRoot.
func (s *FileService) resolvePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" || p == "." {
		return s.serverRoot, nil
	}

	var target string
	cleanInput := filepath.Clean(p)

	if cleanInput == s.serverRoot || strings.HasPrefix(cleanInput, s.serverRoot+string(filepath.Separator)) {
		target = cleanInput
	} else if filepath.VolumeName(p) != "" || (filepath.IsAbs(p) && hostPathOutsideRoot(p)) {
		// Windows drive-letter path, or a real host path outside serverRoot.
		return "", connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("%s: %s is outside server root", ErrBadPath, p))
	} else {
		// Leading-slash paths like "/survival/server.properties" are
		// web-style paths relative to serverRoot.
		relInput := strings.TrimLeft(p, "/\\")
		target = filepath.Join(s.serverRoot, relInput)
	}

	target = filepath.Clean(target)
	rel, err := filepath.Rel(s.serverRoot, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("%s: %s is outside server root", ErrBadPath, p))
	}

	return target, nil
}

// hostPathOutsideRoot reports whether an absolute path looks like a real host
// path (for example "/tmp/...") instead of a leading-slash path relative to
// the servers folder (for example "/survival/...").
func hostPathOutsideRoot(p string) bool {
	trimmed := strings.TrimLeft(filepath.ToSlash(filepath.Clean(p)), "/")
	if trimmed == "" {
		return false
	}
	first := strings.SplitN(trimmed, "/", 2)[0]
	_, err := os.Stat(string(filepath.Separator) + first)
	return err == nil
}

func fileErrToConnect(err error) error {
	if err == nil {
		return nil
	}
	var connectErr *connect.Error
	if errors.As(err, &connectErr) {
		return err
	}
	switch {
	case errors.Is(err, os.ErrNotExist):
		return connect.NewError(connect.CodeNotFound, err.Error())
	case errors.Is(err, os.ErrPermission):
		return connect.NewError(connect.CodePermissionDenied, err.Error())
	case errors.Is(err, ErrBadPath):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	default:
		return connect.NewError(connect.CodeInternal, err.Error())
	}
}

// ListFiles implements the ListFiles RPC method.
func (s *FileService) ListFiles(ctx context.Context, req *v1.ListFilesRequest) (*v1.ListFilesResponse, error) {
	absPath, err := s.resolvePath(req.Path)
	if err != nil {
		return nil, err
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return nil, fileErrToConnect(err)
	}
	if !info.IsDir() {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("%s is not a directory", req.Path))
	}

	files, err := os.ReadDir(absPath)
	if err != nil {
		return nil, fileErrToConnect(err)
	}

	entries := make([]*v1.FileEntry, 0, len(files))
	for _, file := range files {
		entry := &v1.FileEntry{
			Name:        file.Name(),
			IsDirectory: file.IsDir(),
		}

		if stat, err := file.Info(); err == nil {
			if !entry.IsDirectory {
				entry.Size = stat.Size()
			}
			entry.ModifiedTime = timestamppb.New(stat.ModTime())
		}

		entries = append(entries, entry)
	}

	return &v1.ListFilesResponse{Entries: entries}, nil
}

// ReadFile implements the ReadFile RPC method.
func (s *FileService) ReadFile(ctx context.Context, req *v1.ReadFileRequest) (*v1.ReadFileResponse, error) {
	absPath, err := s.resolvePath(req.Path)
	if err != nil {
		return nil, err
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return nil, fileErrToConnect(err)
	}
	if info.IsDir() {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("%s is a directory", req.Path))
	}

	content, err := os.ReadFile(absPath)
	if err != nil {
		return nil, fileErrToConnect(err)
	}

	return &v1.ReadFileResponse{Content: string(content)}, nil
}

// WriteFile implements the WriteFile RPC method.
func (s *FileService) WriteFile(ctx context.Context, req *v1.WriteFileRequest) (*v1.WriteFileResponse, error) {
	absPath, err := s.resolvePath(req.Path)
	if err != nil {
		return nil, err
	}
	if absPath == s.serverRoot {
		return nil, connect.NewError(connect.CodeInvalidArgument, "cannot overwrite server root")
	}

	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, fileErrToConnect(err)
	}

	if err := os.WriteFile(absPath, []byte(req.Content), 0o644); err != nil {
		return nil, fileErrToConnect(err)
	}

	return &v1.WriteFileResponse{Success: true}, nil
}

// CreateFile implements the CreateFile RPC method.
func (s *FileService) CreateFile(ctx context.Context, req *v1.CreateFileRequest) (*v1.CreateFileResponse, error) {
	absPath, err := s.resolvePath(req.Path)
	if err != nil {
		return nil, err
	}
	if absPath == s.serverRoot {
		return &v1.CreateFileResponse{Success: true}, nil
	}

	if req.IsDirectory {
		if err := os.MkdirAll(absPath, 0o755); err != nil {
			return nil, fileErrToConnect(err)
		}
		return &v1.CreateFileResponse{Success: true}, nil
	}

	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, fileErrToConnect(err)
	}

	if _, err := os.Stat(absPath); err == nil {
		return &v1.CreateFileResponse{Success: true}, nil
	}

	file, err := os.Create(absPath)
	if err != nil {
		return nil, fileErrToConnect(err)
	}
	if err := file.Close(); err != nil {
		return nil, fileErrToConnect(err)
	}

	return &v1.CreateFileResponse{Success: true}, nil
}

// DeleteFile implements the DeleteFile RPC method.
func (s *FileService) DeleteFile(ctx context.Context, req *v1.DeleteFileRequest) (*v1.DeleteFileResponse, error) {
	absPath, err := s.resolvePath(req.Path)
	if err != nil {
		return nil, err
	}
	if absPath == s.serverRoot {
		return nil, connect.NewError(connect.CodeInvalidArgument, "cannot delete server root")
	}

	if _, err := os.Stat(absPath); err != nil {
		return nil, fileErrToConnect(err)
	}

	if err := os.RemoveAll(absPath); err != nil {
		return nil, fileErrToConnect(err)
	}

	return &v1.DeleteFileResponse{Success: true}, nil
}

// RenameFile implements the RenameFile RPC method.
func (s *FileService) RenameFile(ctx context.Context, req *v1.RenameFileRequest) (*v1.RenameFileResponse, error) {
	oldAbs, err := s.resolvePath(req.OldPath)
	if err != nil {
		return nil, err
	}
	newAbs, err := s.resolvePath(req.NewPath)
	if err != nil {
		return nil, err
	}
	if oldAbs == s.serverRoot || newAbs == s.serverRoot {
		return nil, connect.NewError(connect.CodeInvalidArgument, "cannot rename server root")
	}

	if _, err := os.Stat(oldAbs); err != nil {
		return nil, fileErrToConnect(err)
	}

	if err := os.MkdirAll(filepath.Dir(newAbs), 0o755); err != nil {
		return nil, fileErrToConnect(err)
	}

	if err := os.Rename(oldAbs, newAbs); err != nil {
		return nil, fileErrToConnect(err)
	}

	return &v1.RenameFileResponse{Success: true}, nil
}
