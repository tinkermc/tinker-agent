package mc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect/v2"

	v1 "github.com/tinkermc/tinker-agent/gen/tinker/v1"
)

func TestFileServiceCRUD(t *testing.T) {
	root := t.TempDir()
	svc := NewFileService(root)
	ctx := context.Background()

	// Create directory and file (relative and leading-slash paths).
	if _, err := svc.CreateFile(ctx, &v1.CreateFileRequest{Path: "srv1/mods", IsDirectory: true}); err != nil {
		t.Fatalf("CreateFile dir: %v", err)
	}
	if _, err := svc.CreateFile(ctx, &v1.CreateFileRequest{Path: "/srv1/empty.txt"}); err != nil {
		t.Fatalf("CreateFile file: %v", err)
	}

	// Write and read back using relative path.
	if _, err := svc.WriteFile(ctx, &v1.WriteFileRequest{Path: "srv1/server.properties", Content: "motd=Hello"}); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	readRes, err := svc.ReadFile(ctx, &v1.ReadFileRequest{Path: "srv1/server.properties"})
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if readRes.Content != "motd=Hello" {
		t.Fatalf("ReadFile got %q, want %q", readRes.Content, "motd=Hello")
	}

	// Also support absolute path already inside serverRoot.
	absProps := filepath.Join(root, "srv1", "server.properties")
	readAbsRes, err := svc.ReadFile(ctx, &v1.ReadFileRequest{Path: absProps})
	if err != nil {
		t.Fatalf("ReadFile abs: %v", err)
	}
	if readAbsRes.Content != "motd=Hello" {
		t.Fatalf("ReadFile abs got %q, want %q", readAbsRes.Content, "motd=Hello")
	}

	// ListFiles on root and subdirectory.
	rootList, err := svc.ListFiles(ctx, &v1.ListFilesRequest{Path: ""})
	if err != nil {
		t.Fatalf("ListFiles root: %v", err)
	}
	if len(rootList.Entries) != 1 || rootList.Entries[0].Name != "srv1" || !rootList.Entries[0].IsDirectory {
		t.Fatalf("unexpected root entries: %+v", rootList.Entries)
	}

	srvList, err := svc.ListFiles(ctx, &v1.ListFilesRequest{Path: "/srv1"})
	if err != nil {
		t.Fatalf("ListFiles srv1: %v", err)
	}
	if len(srvList.Entries) != 3 {
		t.Fatalf("expected 3 entries in srv1, got %d", len(srvList.Entries))
	}

	// RenameFile across directories.
	if _, err := svc.RenameFile(ctx, &v1.RenameFileRequest{
		OldPath: "srv1/empty.txt",
		NewPath: "srv1/mods/renamed.txt",
	}); err != nil {
		t.Fatalf("RenameFile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "srv1", "mods", "renamed.txt")); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}

	// DeleteFile on non-empty directory.
	if _, err := svc.DeleteFile(ctx, &v1.DeleteFileRequest{Path: "srv1/mods"}); err != nil {
		t.Fatalf("DeleteFile dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "srv1", "mods")); !os.IsNotExist(err) {
		t.Fatalf("expected srv1/mods to be deleted, err=%v", err)
	}
}

func TestFileServiceSecurityAndErrors(t *testing.T) {
	root := t.TempDir()
	svc := NewFileService(root)
	ctx := context.Background()

	// Path traversal should be rejected with InvalidArgument.
	traversalPaths := []string{
		"../outside.txt",
		"srv1/../../outside.txt",
		filepath.Join(filepath.Dir(root), "outside.txt"),
	}
	for _, p := range traversalPaths {
		_, err := svc.ReadFile(ctx, &v1.ReadFileRequest{Path: p})
		if err == nil {
			t.Fatalf("expected traversal error for %q", p)
		}
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != connect.CodeInvalidArgument {
			t.Fatalf("expected CodeInvalidArgument for %q, got %v", p, err)
		}
	}

	// Cannot delete server root itself.
	if _, err := svc.DeleteFile(ctx, &v1.DeleteFileRequest{Path: "/"}); err == nil {
		t.Fatal("expected error deleting server root")
	}

	// Missing file returns CodeNotFound.
	_, err := svc.ReadFile(ctx, &v1.ReadFileRequest{Path: "does-not-exist.txt"})
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeNotFound {
		t.Fatalf("expected CodeNotFound, got %v", err)
	}
}
