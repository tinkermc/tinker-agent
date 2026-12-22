package mc

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	timestamppb "google.golang.org/protobuf/types/known/timestamppb"
	tinkerv1 "github.com/tinkermc/tinker-agent/gen/tinker/v1"
)

// FileService implements the file operations service
type FileService struct {
	serverRoot string
}

// NewFileService creates a new file service with the specified server root
func NewFileService(serverRoot string) *FileService {
	return &FileService{serverRoot: serverRoot}
}

// ListFiles implements the ListFiles RPC method
func (s *FileService) ListFiles(ctx context.Context, req *tinkerv1.ListFilesRequest) (*tinkerv1.ListFilesResponse, error) {
	// Validate path is within server root
	p := req.Path
	if !strings.HasPrefix(p, s.serverRoot) {
		return nil, fmt.Errorf("path %s is outside server root %s", p, s.serverRoot)
	}

	// Resolve absolute path
	absPath := path.Join(s.serverRoot, p)

	// Read directory
	files, err := os.ReadDir(absPath)
	if err != nil {
		return nil, err
	}

	entries := make([]*tinkerv1.FileEntry, 0, len(files))
	for _, file := range files {
		entry := &tinkerv1.FileEntry{
			Name: file.Name(),
			IsDirectory: file.IsDir(),
		}

		// Get file size
		if !entry.IsDirectory {
			stat, err := file.Info()
			if err == nil {
				entry.Size = stat.Size()
			}
		}

		// Get modification time
		if stat, err := file.Info(); err == nil {
			entry.ModifiedTime = timestamppb.New(stat.ModTime())
		}

		entries = append(entries, entry)
	}

	return &tinkerv1.ListFilesResponse{Entries: entries}, nil
}

// ReadFile implements the ReadFile RPC method
func (s *FileService) ReadFile(ctx context.Context, req *tinkerv1.ReadFileRequest) (*tinkerv1.ReadFileResponse, error) {
	// Validate path is within server root
	p := req.Path
	if !strings.HasPrefix(p, s.serverRoot) {
		return nil, fmt.Errorf("path %s is outside server root %s", p, s.serverRoot)
	}

	// Resolve absolute path
	absPath := path.Join(s.serverRoot, p)

	// Read file
	file, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	// Read content
	content, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}

	return &tinkerv1.ReadFileResponse{Content: string(content)}, nil
}

// WriteFile implements the WriteFile RPC method
func (s *FileService) WriteFile(ctx context.Context, req *tinkerv1.WriteFileRequest) (*tinkerv1.WriteFileResponse, error) {
	// Validate path is within server root
	p := req.Path
	if !strings.HasPrefix(p, s.serverRoot) {
		return nil, fmt.Errorf("path %s is outside server root %s", p, s.serverRoot)
	}

	// Resolve absolute path
	absPath := path.Join(s.serverRoot, p)

	// Create directory if needed
	dir := path.Dir(absPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}

	// Write file
	file, err := os.Create(absPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	if _, err := file.Write([]byte(req.Content)); err != nil {
		return nil, err
	}

	return &tinkerv1.WriteFileResponse{Success: true}, nil
}

// CreateFile implements the CreateFile RPC method
func (s *FileService) CreateFile(ctx context.Context, req *tinkerv1.CreateFileRequest) (*tinkerv1.CreateFileResponse, error) {
	// Validate path is within server root
	p := req.Path
	if !strings.HasPrefix(p, s.serverRoot) {
		return nil, fmt.Errorf("path %s is outside server root %s", p, s.serverRoot)
	}

	// Resolve absolute path
	absPath := path.Join(s.serverRoot, p)

	// Create directory or file
	dir := path.Dir(absPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}

	if req.IsDirectory {
		if err := os.Mkdir(absPath, 0755); err != nil {
			return nil, err
		}
	} else {
		// If file already exists, return success
		if _, err := os.Stat(absPath); err == nil {
			return &tinkerv1.CreateFileResponse{Success: true}, nil
		}

		// Create new file
		file, err := os.Create(absPath)
		if err != nil {
			return nil, err
		}
		defer file.Close()
	}

	return &tinkerv1.CreateFileResponse{Success: true}, nil
}

// DeleteFile implements the DeleteFile RPC method
func (s *FileService) DeleteFile(ctx context.Context, req *tinkerv1.DeleteFileRequest) (*tinkerv1.DeleteFileResponse, error) {
	// Validate path is within server root
	p := req.Path
	if !strings.HasPrefix(p, s.serverRoot) {
		return nil, fmt.Errorf("path %s is outside server root %s", p, s.serverRoot)
	}

	// Resolve absolute path
	absPath := path.Join(s.serverRoot, p)

	// Delete file or directory
	if err := os.Remove(absPath); err != nil {
		return nil, err
	}

	return &tinkerv1.DeleteFileResponse{Success: true}, nil
}

// RenameFile implements the RenameFile RPC method
func (s *FileService) RenameFile(ctx context.Context, req *tinkerv1.RenameFileRequest) (*tinkerv1.RenameFileResponse, error) {
	// Validate both paths are within server root
	oldPath := req.OldPath
	newPath := req.NewPath

	if !strings.HasPrefix(oldPath, s.serverRoot) || !strings.HasPrefix(newPath, s.serverRoot) {
		return nil, fmt.Errorf("paths %s and %s are outside server root %s", oldPath, newPath, s.serverRoot)
	}

	// Resolve absolute paths
	oldAbs := path.Join(s.serverRoot, oldPath)
	newAbs := path.Join(s.serverRoot, newPath)

	// Rename file or directory
	if err := os.Rename(oldAbs, newAbs); err != nil {
		return nil, err
	}

	return &tinkerv1.RenameFileResponse{Success: true}, nil
}





