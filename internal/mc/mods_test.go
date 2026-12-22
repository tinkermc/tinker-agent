package mc

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestModLifecycleCachesMetadataAndIcon(t *testing.T) {
	jarContents := map[string][]byte{
		"example-1.0.jar": []byte("version one"),
		"example-2.0.jar": []byte("version two"),
	}
	makeVersion := func(id, number, filename string, published time.Time) modrinthVersionResponse {
		sum := sha512.Sum512(jarContents[filename])
		version := modrinthVersionResponse{
			ID:            id,
			ProjectID:     "project01",
			VersionNumber: number,
			GameVersions:  []string{"1.21.1"},
			Loaders:       []string{"fabric"},
			DatePublished: published,
			Files: []modrinthFileInfo{{
				Filename: filename,
				URL:      "https://cdn.modrinth.com/download/" + filename,
				Primary:  true,
			}},
		}
		version.Files[0].Hashes.SHA512 = hex.EncodeToString(sum[:])
		return version
	}
	versions := map[string]modrinthVersionResponse{
		"version01": makeVersion("version01", "1.0", "example-1.0.jar", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)),
		"version02": makeVersion("version02", "2.0", "example-2.0.jar", time.Date(2025, 2, 1, 0, 0, 0, 0, time.UTC)),
	}

	var apiRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiRequests.Add(1)
		switch {
		case r.URL.Path == "/v2/version/version01":
			_ = json.NewEncoder(w).Encode(versions["version01"])
		case r.URL.Path == "/v2/version/version02":
			_ = json.NewEncoder(w).Encode(versions["version02"])
		case r.URL.Path == "/v2/project/project01":
			_, _ = fmt.Fprint(w, `{"id":"project01","slug":"example","project_type":"mod","title":"Example Mod","description":"A test mod","icon_url":"https://cdn.modrinth.com/icon.png","team":"team0001","updated":"2025-02-01T00:00:00Z"}`)
		case r.URL.Path == "/v2/team/team0001/members":
			_, _ = fmt.Fprint(w, `[{"role":"Owner","user":{"id":"owner0001","username":"example-owner"}}]`)
		case r.URL.Path == "/v2/user/owner0001":
			_, _ = fmt.Fprint(w, `{"username":"example-owner","name":"Example Owner"}`)
		case r.URL.Path == "/v2/project/project01/version":
			_ = json.NewEncoder(w).Encode([]modrinthVersionResponse{versions["version01"], versions["version02"]})
		case strings.HasPrefix(r.URL.Path, "/download/"):
			filename := filepath.Base(r.URL.Path)
			body, ok := jarContents[filename]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(body)
		case r.URL.Path == "/icon.png":
			_, _ = w.Write([]byte("cached icon bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	oldClient := httpClient
	httpClient = &http.Client{
		Timeout:   5 * time.Second,
		Transport: rewriteModrinthHost{baseURL: server.URL},
	}
	t.Cleanup(func() { httpClient = oldClient })

	root := t.TempDir()
	serverID := "test-server"
	serverDir := filepath.Join(root, serverID)
	modsDir := filepath.Join(serverDir, "mods")
	if err := os.MkdirAll(modsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := saveSettings(serverDir, Settings{
		Name: "Test", Type: "fabric", Version: "1.21.1", Jar: "server.jar", MemoryMB: 1024,
	}); err != nil {
		t.Fatal(err)
	}
	manager := NewManager(root, "")

	installed, err := manager.InstallMod(context.Background(), serverID, "project01", "version01")
	if err != nil {
		t.Fatalf("InstallMod: %v", err)
	}
	if installed.Name != "Example Mod" || installed.Author != "Example Owner" || installed.IsLatest {
		t.Fatalf("unexpected installed mod info: %+v", installed)
	}
	if data, err := os.ReadFile(filepath.Join(modsDir, "example-1.0.jar")); err != nil || string(data) != "version one" {
		t.Fatalf("installed jar contents = %q, err = %v", data, err)
	}

	cacheDir := filepath.Join(serverDir, "tinker", "mods", "project01")
	cacheEntries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cacheEntries) != 2 {
		t.Fatalf("cache should contain metadata and icon only; got %v", cacheEntries)
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "metadata.json")); err != nil {
		t.Fatalf("metadata was not cached: %v", err)
	}
	iconEntries := 0
	for _, entry := range cacheEntries {
		if strings.HasPrefix(entry.Name(), "icon-") {
			iconEntries++
		}
	}
	if iconEntries != 1 {
		t.Fatalf("expected one cached icon, got %d", iconEntries)
	}

	requestsBeforeList := apiRequests.Load()
	listed, err := manager.ListMods(context.Background(), serverID)
	if err != nil {
		t.Fatalf("ListMods: %v", err)
	}
	if len(listed) != 1 || listed[0].VersionID != "version01" {
		t.Fatalf("unexpected listed mods: %+v", listed)
	}
	if apiRequests.Load() != requestsBeforeList {
		t.Fatal("fresh cached metadata should not trigger another Modrinth request")
	}

	changed, err := manager.ChangeVersion(context.Background(), installed.Path, "version02")
	if err != nil {
		t.Fatalf("ChangeVersion: %v", err)
	}
	if changed.Version != "2.0" || !changed.IsLatest {
		t.Fatalf("unexpected changed mod info: %+v", changed)
	}
	if _, err := os.Stat(filepath.Join(modsDir, "example-1.0.jar")); !os.IsNotExist(err) {
		t.Fatalf("old jar should be removed, stat err = %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(modsDir, "example-2.0.jar")); err != nil || string(data) != "version two" {
		t.Fatalf("new jar contents = %q, err = %v", data, err)
	}

	if err := manager.RemoveMod(context.Background(), changed.Path); err != nil {
		t.Fatalf("RemoveMod: %v", err)
	}
	if _, err := os.Stat(filepath.Join(modsDir, "example-2.0.jar")); !os.IsNotExist(err) {
		t.Fatalf("jar should be removed, stat err = %v", err)
	}
	if _, err := os.Stat(cacheDir); !os.IsNotExist(err) {
		t.Fatalf("Tinker mod cache should be removed, stat err = %v", err)
	}
}

type rewriteModrinthHost struct {
	baseURL string
}

func (t rewriteModrinthHost) RoundTrip(req *http.Request) (*http.Response, error) {
	base, err := url.Parse(t.baseURL)
	if err != nil {
		return nil, err
	}
	target := *req.URL
	target.Scheme = base.Scheme
	target.Host = base.Host
	rewritten := req.Clone(req.Context())
	rewritten.URL = &target
	rewritten.Host = base.Host
	return http.DefaultTransport.RoundTrip(rewritten)
}

func TestModsDirectoryAutoCreated(t *testing.T) {
	root := t.TempDir()
	serverDir := filepath.Join(root, "survival")
	if err := os.MkdirAll(serverDir, 0o755); err != nil {
		t.Fatal(err)
	}

	m := NewManager(root, "java")
	modsDir, err := m.modsDirectory("survival")
	if err != nil {
		t.Fatalf("modsDirectory: %v", err)
	}
	info, err := os.Stat(modsDir)
	if err != nil {
		t.Fatalf("expected mods directory to exist: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("expected %s to be a directory", modsDir)
	}
}
