package mc

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func modrinthVersionForTest(id, projectID, filename string, content []byte, deps ...modrinthDependency) modrinthVersionResponse {
	sum := sha512.Sum512(content)
	version := modrinthVersionResponse{
		ID:            id,
		ProjectID:     projectID,
		VersionNumber: "1.0." + id,
		GameVersions:  []string{"1.21.1"},
		Loaders:       []string{"neoforge", "fabric"},
		DatePublished: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		Files: []modrinthFileInfo{{
			Filename: filename,
			URL:      "https://cdn.modrinth.com/download/" + filename,
			Primary:  true,
		}},
		Dependencies: deps,
	}
	version.Files[0].Hashes.SHA512 = hex.EncodeToString(sum[:])
	return version
}

func setupMockModrinth(t *testing.T, handler http.Handler) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	oldClient := httpClient
	httpClient = &http.Client{
		Timeout:   5 * time.Second,
		Transport: rewriteModrinthHost{baseURL: server.URL},
	}
	t.Cleanup(func() { httpClient = oldClient })
}

func writeTestServer(t *testing.T, root, id, kind, version string) string {
	t.Helper()
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(filepath.Join(dir, "mods"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := saveSettings(dir, Settings{
		Name: id, Type: kind, Version: version, LoaderVersion: "21.1.219", Jar: "server.jar", MemoryMB: 1024,
	}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestInstallModInstallsRequiredDependencies(t *testing.T) {
	rootJar := []byte("root mod jar")
	depJar := []byte("dependency jar")
	files := map[string][]byte{"root.jar": rootJar, "dep.jar": depJar}
	versions := map[string]modrinthVersionResponse{
		"rootv": modrinthVersionForTest("rootv", "rootp", "root.jar", rootJar, modrinthDependency{
			ProjectID: "depp", VersionID: "depv", DependencyType: "required",
		}),
		"depv": modrinthVersionForTest("depv", "depp", "dep.jar", depJar),
	}
	projects := map[string]string{
		"rootp": `{"id":"rootp","slug":"root","project_type":"mod","title":"Root Mod","description":"d","icon_url":""}`,
		"depp":  `{"id":"depp","slug":"dep","project_type":"mod","title":"Dependency","description":"d","icon_url":""}`,
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/v2/version/"):
			id := strings.TrimPrefix(r.URL.Path, "/v2/version/")
			version, ok := versions[id]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(version)
		case strings.HasPrefix(r.URL.Path, "/v2/project/") && strings.HasSuffix(r.URL.Path, "/version"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v2/project/"), "/version")
			list := []modrinthVersionResponse{}
			for _, version := range versions {
				if version.ProjectID == id {
					list = append(list, version)
				}
			}
			_ = json.NewEncoder(w).Encode(list)
		case strings.HasPrefix(r.URL.Path, "/v2/project/"):
			id := strings.TrimPrefix(r.URL.Path, "/v2/project/")
			project, ok := projects[id]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprint(w, project)
		case strings.HasPrefix(r.URL.Path, "/download/"):
			filename := strings.TrimPrefix(r.URL.Path, "/download/")
			data, ok := files[filename]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mock.Close)
	oldClient := httpClient
	httpClient = &http.Client{
		Timeout:   5 * time.Second,
		Transport: rewriteModrinthHost{baseURL: mock.URL},
	}
	t.Cleanup(func() { httpClient = oldClient })

	root := t.TempDir()
	serverDir := writeTestServer(t, root, "neo", "neoforge", "1.21.1")
	manager := NewManager(root, "")

	if _, err := manager.InstallMod(context.Background(), "neo", "rootp", "rootv"); err != nil {
		t.Fatalf("InstallMod: %v", err)
	}
	for filename, want := range map[string][]byte{"root.jar": rootJar, "dep.jar": depJar} {
		data, err := os.ReadFile(filepath.Join(serverDir, "mods", filename))
		if err != nil {
			t.Fatalf("read %s: %v", filename, err)
		}
		if !bytes.Equal(data, want) {
			t.Fatalf("%s contents = %q, want %q", filename, data, want)
		}
	}
	for _, projectID := range []string{"rootp", "depp"} {
		if _, err := os.Stat(filepath.Join(serverDir, "tinker", "mods", projectID, "metadata.json")); err != nil {
			t.Fatalf("missing metadata for %s: %v", projectID, err)
		}
	}
}

func TestExportAndImportModpack(t *testing.T) {
	rootJar := []byte("root mod jar")
	depJar := []byte("dependency jar")
	overrideJar := []byte("local override jar")
	files := map[string][]byte{"root.jar": rootJar, "dep.jar": depJar}
	versions := map[string]modrinthVersionResponse{
		"rootv": modrinthVersionForTest("rootv", "rootp", "root.jar", rootJar, modrinthDependency{
			ProjectID: "depp", VersionID: "depv", DependencyType: "required",
		}),
		"depv": modrinthVersionForTest("depv", "depp", "dep.jar", depJar),
	}
	projects := map[string]string{
		"rootp": `{"id":"rootp","slug":"root","project_type":"mod","title":"Root Mod","description":"d","icon_url":""}`,
		"depp":  `{"id":"depp","slug":"dep","project_type":"mod","title":"Dependency","description":"d","icon_url":""}`,
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/v2/version/"):
			id := strings.TrimPrefix(r.URL.Path, "/v2/version/")
			version, ok := versions[id]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(version)
		case strings.HasPrefix(r.URL.Path, "/v2/project/") && strings.HasSuffix(r.URL.Path, "/version"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v2/project/"), "/version")
			list := []modrinthVersionResponse{}
			for _, version := range versions {
				if version.ProjectID == id {
					list = append(list, version)
				}
			}
			_ = json.NewEncoder(w).Encode(list)
		case strings.HasPrefix(r.URL.Path, "/v2/project/"):
			id := strings.TrimPrefix(r.URL.Path, "/v2/project/")
			project, ok := projects[id]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprint(w, project)
		case strings.HasPrefix(r.URL.Path, "/download/"):
			filename := strings.TrimPrefix(r.URL.Path, "/download/")
			data, ok := files[filename]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(data)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mock.Close)
	oldClient := httpClient
	httpClient = &http.Client{
		Timeout:   5 * time.Second,
		Transport: rewriteModrinthHost{baseURL: mock.URL},
	}
	t.Cleanup(func() { httpClient = oldClient })

	root := t.TempDir()
	sourceDir := writeTestServer(t, root, "source", "neoforge", "1.21.1")
	manager := NewManager(root, "")
	if _, err := manager.InstallMod(context.Background(), "source", "rootp", "rootv"); err != nil {
		t.Fatalf("InstallMod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "mods", "local.jar"), overrideJar, 0o644); err != nil {
		t.Fatal(err)
	}

	filename, data, err := manager.ExportModpack(context.Background(), "source")
	if err != nil {
		t.Fatalf("ExportModpack: %v", err)
	}
	if !strings.HasSuffix(filename, ".mrpack") || len(data) == 0 {
		t.Fatalf("unexpected export result: filename=%q len=%d", filename, len(data))
	}

	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("exported mrpack is not a zip: %v", err)
	}
	entries := map[string][]byte{}
	for _, file := range zr.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries[file.Name] = body
	}
	if _, ok := entries["modrinth.index.json"]; !ok {
		t.Fatalf("mrpack has no modrinth.index.json: %v", len(entries))
	}
	if !bytes.Equal(entries["overrides/mods/local.jar"], overrideJar) {
		t.Fatal("unmanaged mod was not bundled under overrides/mods/")
	}
	var index mrpackIndex
	if err := json.Unmarshal(entries["modrinth.index.json"], &index); err != nil {
		t.Fatal(err)
	}
	if index.Dependencies["minecraft"] != "1.21.1" || index.Dependencies["neoforge"] == "" {
		t.Fatalf("unexpected modpack dependencies: %+v", index.Dependencies)
	}
	if len(index.Files) != 2 {
		t.Fatalf("expected two Modrinth files, got %+v", index.Files)
	}

	// Import needs Modrinth hash lookup to resolve the managed jars.
	hashMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v2/version_file/") {
			hash := strings.TrimPrefix(r.URL.Path, "/v2/version_file/")
			sum := sha512.Sum512(rootJar)
			depSum := sha512.Sum512(depJar)
			switch hash {
			case hex.EncodeToString(sum[:]):
				_ = json.NewEncoder(w).Encode(versions["rootv"])
			case hex.EncodeToString(depSum[:]):
				_ = json.NewEncoder(w).Encode(versions["depv"])
			default:
				http.NotFound(w, r)
			}
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(hashMock.Close)
	// Serve hash lookups from hashMock while metadata/downloads still come from mock.
	httpClient = &http.Client{
		Timeout: 5 * time.Second,
		Transport: rewriteByPath{
			api:   mock.URL,
			extra: hashMock.URL,
		},
	}

	destDir := writeTestServer(t, root, "dest", "neoforge", "1.21.1")
	name, versionID, installed, err := manager.ImportModpack(context.Background(), "dest", data)
	if err != nil {
		t.Fatalf("ImportModpack: %v", err)
	}
	if name != "source" || versionID == "" || installed == 0 {
		t.Fatalf("unexpected import result: name=%q version=%q installed=%d", name, versionID, installed)
	}
	for filename, want := range map[string][]byte{"root.jar": rootJar, "dep.jar": depJar, "local.jar": overrideJar} {
		body, err := os.ReadFile(filepath.Join(destDir, "mods", filename))
		if err != nil {
			t.Fatalf("read imported %s: %v", filename, err)
		}
		if !bytes.Equal(body, want) {
			t.Fatalf("imported %s contents = %q, want %q", filename, body, want)
		}
	}
}

type rewriteByPath struct {
	api   string
	extra string
}

func (t rewriteByPath) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.api
	if strings.HasPrefix(req.URL.Path, "/v2/version_file/") {
		base = t.extra
	}
	dest, err := urlParse(base)
	if err != nil {
		return nil, err
	}
	target := *req.URL
	target.Scheme = dest.Scheme
	target.Host = dest.Host
	rewritten := req.Clone(req.Context())
	rewritten.URL = &target
	rewritten.Host = dest.Host
	return http.DefaultTransport.RoundTrip(rewritten)
}

func urlParse(raw string) (*url.URL, error) {
	return url.Parse(raw)
}
