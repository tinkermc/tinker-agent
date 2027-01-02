package mc

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	maxMrpackIndexBytes   = 8 << 20
	maxMrpackOverrideFile = 64 << 20
)

type mrpackIndex struct {
	FormatVersion int               `json:"formatVersion"`
	Game          string            `json:"game"`
	VersionID     string            `json:"versionId"`
	Name          string            `json:"name"`
	Files         []mrpackFile      `json:"files"`
	Dependencies  map[string]string `json:"dependencies"`
}

type mrpackFile struct {
	Path      string            `json:"path"`
	Hashes    map[string]string `json:"hashes"`
	Env       map[string]string `json:"env,omitempty"`
	Downloads []string          `json:"downloads"`
	FileSize  int64             `json:"fileSize,omitempty"`
}

func (m *Manager) ExportModpack(ctx context.Context, serverID string) (string, []byte, error) {
	server, err := m.Info(serverID)
	if err != nil {
		return "", nil, err
	}
	mods, err := m.ListMods(ctx, serverID)
	if err != nil {
		return "", nil, err
	}

	index := mrpackIndex{
		FormatVersion: 1,
		Game:          "minecraft",
		VersionID:     "1.0.0",
		Name:          server.Name,
		Files:         []mrpackFile{},
		Dependencies:  map[string]string{},
	}
	if server.Version != "" {
		index.Dependencies["minecraft"] = server.Version
	}
	switch server.Type {
	case "fabric":
		if server.LoaderVersion != "" {
			index.Dependencies["fabric-loader"] = server.LoaderVersion
		}
	case "neoforge":
		if server.LoaderVersion != "" {
			index.Dependencies["neoforge"] = server.LoaderVersion
		}
	}

	overrides := map[string][]byte{}
	for _, mod := range mods {
		jarPath := mod.Path
		info, err := os.Stat(jarPath)
		if err != nil {
			return "", nil, fmt.Errorf("read installed mod %s: %w", mod.Name, err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		filename, err := validJarFilename(filepath.Base(jarPath))
		if err != nil {
			return "", nil, fmt.Errorf("installed mod %s has an invalid filename: %w", mod.Name, err)
		}

		downloadURL := ""
		if mod.ProjectID != "" && mod.VersionID != "" {
			downloadURL, err = m.modDownloadURL(ctx, serverID, mod.ProjectID, mod.VersionID, filename)
			if err != nil {
				// Fall back to bundling the local jar as an override.
				downloadURL = ""
			}
		}
		if downloadURL != "" {
			sha1sum, sha512sum, err := hashFile(jarPath)
			if err != nil {
				return "", nil, err
			}
			index.Files = append(index.Files, mrpackFile{
				Path: "mods/" + filename,
				Hashes: map[string]string{
					"sha1":   sha1sum,
					"sha512": sha512sum,
				},
				Env: map[string]string{
					"client": "required",
					"server": "required",
				},
				Downloads: []string{downloadURL},
				FileSize:  info.Size(),
			})
			continue
		}

		data, err := os.ReadFile(jarPath)
		if err != nil {
			return "", nil, err
		}
		overrides["overrides/mods/"+filename] = data
	}

	var buffer bytes.Buffer
	zw := zip.NewWriter(&buffer)
	indexJSON, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return "", nil, err
	}
	if err := writeZipBytes(zw, "modrinth.index.json", indexJSON); err != nil {
		return "", nil, err
	}
	overridePaths := make([]string, 0, len(overrides))
	for path := range overrides {
		overridePaths = append(overridePaths, path)
	}
	sort.Strings(overridePaths)
	for _, path := range overridePaths {
		if err := writeZipBytes(zw, path, overrides[path]); err != nil {
			return "", nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return "", nil, err
	}

	filename := slugify(server.Name) + ".mrpack"
	return filename, buffer.Bytes(), nil
}

func (m *Manager) modDownloadURL(ctx context.Context, serverID, projectID, versionID, filename string) (string, error) {
	cacheMetadata := filepath.Join(m.Root, serverID, "tinker", "mods", projectID, "metadata.json")
	if metadata, err := readModMetadata(cacheMetadata); err == nil && metadata.DownloadURL != "" && metadata.JarFilename == filename {
		file, err := validateModrinthFile(modrinthFileInfo{
			Filename: filename,
			URL:      metadata.DownloadURL,
		})
		if err == nil {
			return file.URL, nil
		}
	}
	version, err := fetchModrinthVersion(ctx, projectID, versionID)
	if err != nil {
		return "", err
	}
	file, err := selectedModrinthFile(version)
	if err != nil {
		return "", err
	}
	if file.Filename != filename {
		return "", fmt.Errorf("cached jar does not match Modrinth version")
	}
	return file.URL, nil
}

func hashFile(path string) (sha1sum, sha512sum string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	s1 := sha1.Sum(data)
	s512 := sha512.Sum512(data)
	return hex.EncodeToString(s1[:]), hex.EncodeToString(s512[:]), nil
}

func writeZipBytes(zw *zip.Writer, name string, data []byte) error {
	writer, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = writer.Write(data)
	return err
}

func (m *Manager) ImportModpack(ctx context.Context, serverID string, data []byte) (string, string, uint32, error) {
	m.modsMu.Lock()
	defer m.modsMu.Unlock()

	server, err := m.modServerInfo(serverID)
	if err != nil {
		return "", "", 0, err
	}
	if err := m.requireStopped(serverID); err != nil {
		return "", "", 0, err
	}
	modsDir, err := m.modsDirectory(serverID)
	if err != nil {
		return "", "", 0, err
	}
	serverDir := filepath.Join(m.Root, serverID)

	index, overrides, err := parseMrpack(data)
	if err != nil {
		return "", "", 0, err
	}
	if err := validateMrpackForServer(index, server); err != nil {
		return "", "", 0, err
	}

	var installed uint32
	for _, file := range index.Files {
		if !mrpackFileSupportsServer(file) {
			continue
		}
		rel, err := validateMrpackPath(file.Path)
		if err != nil {
			return "", "", 0, err
		}
		if isMrpackModPath(rel) {
			added, err := m.importMrpackModLocked(ctx, server, serverDir, modsDir, file)
			if err != nil {
				return "", "", 0, fmt.Errorf("import %s: %w", file.Path, err)
			}
			if added {
				installed++
			}
			continue
		}
		if err := m.importMrpackFileLocked(ctx, serverDir, file); err != nil {
			return "", "", 0, fmt.Errorf("import %s: %w", file.Path, err)
		}
		installed++
	}

	if err := applyMrpackOverrides(serverDir, overrides); err != nil {
		return "", "", 0, err
	}
	return index.Name, index.VersionID, installed, nil
}

func parseMrpack(data []byte) (mrpackIndex, map[string][]byte, error) {
	var index mrpackIndex
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return index, nil, fmt.Errorf("%w: not a valid .mrpack archive", ErrBadType)
	}
	foundIndex := false
	overrides := map[string][]byte{}
	serverOverrides := map[string][]byte{}
	for _, entry := range zr.File {
		name := strings.ReplaceAll(entry.Name, "\\", "/")
		if name == "modrinth.index.json" {
			content, err := readZipEntry(entry, maxMrpackIndexBytes)
			if err != nil {
				return index, nil, err
			}
			if err := json.Unmarshal(content, &index); err != nil {
				return index, nil, fmt.Errorf("read modrinth.index.json: %w", err)
			}
			foundIndex = true
			continue
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		var rest string
		target := overrides
		switch {
		case strings.HasPrefix(name, "overrides/"):
			rest = strings.TrimPrefix(name, "overrides/")
		case strings.HasPrefix(name, "server-overrides/"):
			rest = strings.TrimPrefix(name, "server-overrides/")
			target = serverOverrides
		default:
			continue
		}
		rel, err := validateMrpackPath(rest)
		if err != nil {
			return index, nil, err
		}
		content, err := readZipEntry(entry, maxMrpackOverrideFile)
		if err != nil {
			return index, nil, err
		}
		target[rel] = content
	}
	if !foundIndex {
		return index, nil, fmt.Errorf("%w: the .mrpack has no modrinth.index.json", ErrBadType)
	}
	for path, content := range serverOverrides {
		overrides[path] = content
	}
	return index, overrides, nil
}

func readZipEntry(entry *zip.File, limit int64) ([]byte, error) {
	reader, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is too large", entry.Name)
	}
	return data, nil
}

func validateMrpackForServer(index mrpackIndex, server ServerInfo) error {
	if index.FormatVersion != 1 {
		return fmt.Errorf("%w: unsupported .mrpack format version %d", ErrBadType, index.FormatVersion)
	}
	if index.Game != "minecraft" {
		return fmt.Errorf("%w: only Minecraft modpacks are supported", ErrBadType)
	}
	if mc := index.Dependencies["minecraft"]; mc != "" && server.Version != "" && mc != server.Version {
		return fmt.Errorf("%w: modpack is for Minecraft %s, but this server is %s", ErrBadVersion, mc, server.Version)
	}
	if loader := index.Dependencies["fabric-loader"]; loader != "" && server.Type != "fabric" {
		return fmt.Errorf("%w: this modpack is for Fabric servers, but this server is %s", ErrBadType, server.Type)
	}
	if loader := index.Dependencies["neoforge"]; loader != "" && server.Type != "neoforge" {
		return fmt.Errorf("%w: this modpack is for NeoForge servers, but this server is %s", ErrBadType, server.Type)
	}
	if forge := index.Dependencies["forge"]; forge != "" {
		return fmt.Errorf("%w: Forge modpacks are not supported", ErrBadType)
	}
	if quilt := index.Dependencies["quilt-loader"]; quilt != "" {
		return fmt.Errorf("%w: Quilt modpacks are not supported", ErrBadType)
	}
	return nil
}

func validateMrpackPath(path string) (string, error) {
	if path == "" || strings.Contains(path, "\\") {
		return "", fmt.Errorf("%w: invalid modpack path %q", ErrBadPath, path)
	}
	if strings.HasPrefix(path, "/") {
		return "", fmt.Errorf("%w: invalid modpack path %q", ErrBadPath, path)
	}
	parts := strings.Split(path, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("%w: invalid modpack path %q", ErrBadPath, path)
		}
	}
	return path, nil
}

func isMrpackModPath(rel string) bool {
	if !strings.HasPrefix(rel, "mods/") {
		return false
	}
	filename := strings.TrimPrefix(rel, "mods/")
	if strings.Contains(filename, "/") {
		return false
	}
	_, err := validJarFilename(filename)
	return err == nil
}

func mrpackFileSupportsServer(file mrpackFile) bool {
	return !strings.EqualFold(file.Env["server"], "unsupported")
}

func (m *Manager) importMrpackModLocked(ctx context.Context, server ServerInfo, serverDir, modsDir string, file mrpackFile) (bool, error) {
	projectID, versionID, found := resolveModrinthFileHash(ctx, file.Hashes)
	if found {
		if modProjectInstalled(serverDir, modsDir, projectID) {
			return false, nil
		}
		_, err := m.installModForServerLocked(ctx, server, projectID, versionID)
		if err != nil {
			if errors.Is(err, ErrModAlreadyAdded) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	}

	filename := strings.TrimPrefix(file.Path, "mods/")
	filename, err := validJarFilename(filename)
	if err != nil {
		return false, err
	}
	target := filepath.Join(modsDir, filename)
	if info, err := os.Stat(target); err == nil && info.Mode().IsRegular() {
		if err := verifyMrpackFile(target, file.Hashes, file.FileSize); err == nil {
			return false, nil
		}
		return false, fmt.Errorf("%w: mod file %s already exists", ErrModAlreadyAdded, filename)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := m.downloadMrpackFile(ctx, target, file); err != nil {
		return false, err
	}
	return true, nil
}

func resolveModrinthFileHash(ctx context.Context, hashes map[string]string) (string, string, bool) {
	for _, alg := range []string{"sha512", "sha1"} {
		hash := strings.ToLower(strings.TrimSpace(hashes[alg]))
		if hash == "" {
			continue
		}
		validLen := 40
		if alg == "sha512" {
			validLen = 128
		}
		if len(hash) != validLen || !isHexString(hash) {
			continue
		}
		query := url.Values{}
		query.Set("algorithm", alg)
		endpoint := modrinthAPI + "/version_file/" + url.PathEscape(hash) + "?" + query.Encode()
		var version modrinthVersionResponse
		if err := getJSON(ctx, endpoint, &version); err != nil {
			continue
		}
		if validIDRegex.MatchString(version.ProjectID) && validIDRegex.MatchString(version.ID) {
			return version.ProjectID, version.ID, true
		}
	}
	return "", "", false
}

func isHexString(value string) bool {
	for _, r := range value {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return value != ""
}

func (m *Manager) importMrpackFileLocked(ctx context.Context, serverDir string, file mrpackFile) error {
	rel, err := validateMrpackPath(file.Path)
	if err != nil {
		return err
	}
	if err := protectMrpackTarget(rel); err != nil {
		return err
	}
	target := filepath.Join(serverDir, filepath.FromSlash(rel))
	if info, err := os.Stat(target); err == nil && info.Mode().IsRegular() {
		if err := verifyMrpackFile(target, file.Hashes, file.FileSize); err == nil {
			return nil
		}
		return fmt.Errorf("%w: file %s already exists", ErrModAlreadyAdded, rel)
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return m.downloadMrpackFile(ctx, target, file)
}

func (m *Manager) downloadMrpackFile(ctx context.Context, target string, file mrpackFile) error {
	downloadURL, err := selectMrpackDownloadURL(file.Downloads)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mrpack-*.part")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(tmpPath)
	defer os.Remove(tmpPath)
	if err := saveFile(ctx, downloadURL, tmpPath, nil, ""); err != nil {
		return err
	}
	if err := verifyMrpackFile(tmpPath, file.Hashes, file.FileSize); err != nil {
		return err
	}
	return os.Rename(tmpPath, target)
}

func selectMrpackDownloadURL(downloads []string) (string, error) {
	for _, raw := range downloads {
		u, err := url.ParseRequestURI(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" {
			continue
		}
		return raw, nil
	}
	return "", fmt.Errorf("modpack file has no HTTPS download URL")
}

func verifyMrpackFile(path string, hashes map[string]string, expectedSize int64) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if expectedSize > 0 && int64(len(data)) != expectedSize {
		return fmt.Errorf("download size mismatch (expected %d bytes, got %d)", expectedSize, len(data))
	}
	wantSHA512 := strings.ToLower(strings.TrimSpace(hashes["sha512"]))
	wantSHA1 := strings.ToLower(strings.TrimSpace(hashes["sha1"]))
	if wantSHA512 == "" && wantSHA1 == "" {
		return fmt.Errorf("modpack file has no checksum")
	}
	if wantSHA512 != "" {
		sum := sha512.Sum512(data)
		if hex.EncodeToString(sum[:]) != wantSHA512 {
			return fmt.Errorf("download was corrupted (SHA-512 checksum mismatch)")
		}
	}
	if wantSHA1 != "" {
		sum := sha1.Sum(data)
		if hex.EncodeToString(sum[:]) != wantSHA1 {
			return fmt.Errorf("download was corrupted (SHA-1 checksum mismatch)")
		}
	}
	return nil
}

func protectMrpackTarget(rel string) error {
	lower := strings.ToLower(rel)
	if lower == "eula.txt" || lower == "tinker.json" || strings.HasPrefix(lower, "tinker/") {
		return fmt.Errorf("%w: modpacks may not replace %s", ErrBadPath, rel)
	}
	return nil
}

func applyMrpackOverrides(serverDir string, overrides map[string][]byte) error {
	paths := make([]string, 0, len(overrides))
	for path := range overrides {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, rel := range paths {
		if err := protectMrpackTarget(rel); err != nil {
			continue
		}
		target := filepath.Join(serverDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(target), ".override-*")
		if err != nil {
			return err
		}
		tmpPath := tmp.Name()
		if _, err := tmp.Write(overrides[rel]); err != nil {
			tmp.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		if err := os.Rename(tmpPath, target); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
	}
	return nil
}
