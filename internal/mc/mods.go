package mc

import (
	"context"
	"crypto/sha512"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	validIDRegex       = regexp.MustCompile(`^[a-zA-Z0-9]+$`)
	ErrModNotFound     = errors.New("mod not found")
	ErrModNotManaged   = errors.New("mod does not have Tinker metadata")
	ErrModAlreadyAdded = errors.New("mod is already installed")
)

const modMetadataRefreshInterval = time.Hour

// ModInfo is the mod data exposed by the API.
type ModInfo struct {
	ProjectID string
	VersionID string
	Name      string
	IconPath  string
	Desc      string
	SourceURL string
	Path      string
	Version   string
	IsLatest  bool
	Author    string
	AuthorURL string
	Enabled   bool
}

func (m *Manager) modsDirectory(serverID string) (string, error) {
	if !validID.MatchString(serverID) {
		return "", ErrBadID
	}

	serverDir := filepath.Join(m.Root, serverID)
	if _, err := os.Stat(serverDir); err != nil {
		return "", fmt.Errorf("check server folder: %w", err)
	}

	dir := filepath.Join(serverDir, "mods")
	info, err := os.Stat(dir)
	if os.IsNotExist(err) {
		if mkErr := os.MkdirAll(dir, 0o755); mkErr != nil {
			return "", fmt.Errorf("create mods folder: %w", mkErr)
		}
		return dir, nil
	}
	if err != nil {
		return "", fmt.Errorf("check mods folder: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("mods path is not a folder")
	}
	return dir, nil
}

func (m *Manager) InstallMod(ctx context.Context, serverID, projectID, versionID string) (ModInfo, error) {
	m.modsMu.Lock()
	defer m.modsMu.Unlock()

	server, err := m.modServerInfo(serverID)
	if err != nil {
		return ModInfo{}, err
	}
	if err := m.requireStopped(serverID); err != nil {
		return ModInfo{}, err
	}
	modsDir, err := m.modsDirectory(serverID)
	if err != nil {
		return ModInfo{}, err
	}

	metadata, version, err := fetchModrinthMetadata(ctx, projectID, versionID, server.Version, server.Type)
	if err != nil {
		return ModInfo{}, err
	}
	file, err := selectedModrinthFile(version)
	if err != nil {
		return ModInfo{}, err
	}
	filename, err := validJarFilename(file.Filename)
	if err != nil {
		return ModInfo{}, err
	}
	if file.Hashes.SHA512 == "" {
		return ModInfo{}, fmt.Errorf("Modrinth did not provide a SHA-512 checksum for the mod")
	}

	serverDir := filepath.Join(m.Root, serverID)
	cacheRoot := filepath.Join(serverDir, "tinker", "mods")
	if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
		return ModInfo{}, err
	}
	cacheDir := filepath.Join(cacheRoot, projectID)
	if _, err := os.Stat(cacheDir); err == nil {
		return ModInfo{}, ErrModAlreadyAdded
	} else if !errors.Is(err, os.ErrNotExist) {
		return ModInfo{}, err
	}

	jarPath := filepath.Join(modsDir, filename)
	if _, err := os.Stat(jarPath); err == nil {
		return ModInfo{}, ErrModAlreadyAdded
	} else if !errors.Is(err, os.ErrNotExist) {
		return ModInfo{}, err
	}

	stageDir, err := os.MkdirTemp(cacheRoot, ".install-")
	if err != nil {
		return ModInfo{}, err
	}
	defer os.RemoveAll(stageDir)

	stagedJar := filepath.Join(stageDir, filename)
	if err := saveFile(ctx, file.URL, stagedJar, sha512.New(), strings.ToLower(file.Hashes.SHA512)); err != nil {
		return ModInfo{}, err
	}
	metadata.JarFilename = filename
	metadata.JarSHA512 = strings.ToLower(file.Hashes.SHA512)
	metadata.IconFile, err = downloadCachedIcon(ctx, metadata.IconURL, stageDir)
	if err != nil {
		return ModInfo{}, err
	}
	if err := writeModMetadata(filepath.Join(stageDir, "metadata.json"), metadata); err != nil {
		return ModInfo{}, err
	}

	if err := os.Rename(stagedJar, jarPath); err != nil {
		return ModInfo{}, err
	}
	if err := os.Rename(stageDir, cacheDir); err != nil {
		_ = os.Remove(jarPath)
		return ModInfo{}, err
	}

	absJarPath, err := filepath.Abs(jarPath)
	if err != nil {
		return ModInfo{}, err
	}
	return modInfoFromMetadata(metadata, absJarPath), nil
}

func (m *Manager) RemoveMod(ctx context.Context, modPath string) error {
	m.modsMu.Lock()
	defer m.modsMu.Unlock()

	serverID, serverDir, _, jarPath, filename, err := m.resolveModPath(modPath)
	if err != nil {
		return err
	}
	if err := m.requireStopped(serverID); err != nil {
		return err
	}

	cacheDir, _, managed, err := findModCacheForJar(serverDir, filename)
	if err != nil {
		return err
	}
	if err := os.Remove(jarPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrModNotFound
		}
		return err
	}
	if managed {
		if err := os.RemoveAll(cacheDir); err != nil {
			return fmt.Errorf("mod jar was removed but its Tinker cache could not be removed: %w", err)
		}
	}
	return nil
}

// ChangeVersion's version argument is a Modrinth version ID.
func (m *Manager) ChangeVersion(ctx context.Context, modPath, versionID string) (ModInfo, error) {
	m.modsMu.Lock()
	defer m.modsMu.Unlock()

	serverID, serverDir, modsDir, oldJarPath, oldFilename, err := m.resolveModPath(modPath)
	if err != nil {
		return ModInfo{}, err
	}
	if err := m.requireStopped(serverID); err != nil {
		return ModInfo{}, err
	}
	server, err := m.modServerInfo(serverID)
	if err != nil {
		return ModInfo{}, err
	}

	cacheDir, oldMetadata, managed, err := findModCacheForJar(serverDir, oldFilename)
	if err != nil {
		return ModInfo{}, err
	}
	if !managed {
		return ModInfo{}, ErrModNotManaged
	}
	if oldMetadata.VersionID == versionID {
		absPath, err := filepath.Abs(oldJarPath)
		if err != nil {
			return ModInfo{}, err
		}
		return modInfoFromMetadata(oldMetadata, absPath), nil
	}

	metadata, version, err := fetchModrinthMetadata(ctx, oldMetadata.ProjectID, versionID, server.Version, server.Type)
	if err != nil {
		return ModInfo{}, err
	}
	file, err := selectedModrinthFile(version)
	if err != nil {
		return ModInfo{}, err
	}
	filename, err := validJarFilename(file.Filename)
	if err != nil {
		return ModInfo{}, err
	}
	if file.Hashes.SHA512 == "" {
		return ModInfo{}, fmt.Errorf("Modrinth did not provide a SHA-512 checksum for the mod")
	}

	newJarPath := filepath.Join(modsDir, filename)
	if filepath.Clean(newJarPath) != filepath.Clean(oldJarPath) {
		if _, err := os.Stat(newJarPath); err == nil {
			return ModInfo{}, ErrModAlreadyAdded
		} else if !errors.Is(err, os.ErrNotExist) {
			return ModInfo{}, err
		}
	}

	cacheRoot := filepath.Dir(cacheDir)
	stageDir, err := os.MkdirTemp(cacheRoot, ".change-")
	if err != nil {
		return ModInfo{}, err
	}
	defer os.RemoveAll(stageDir)

	stagedJar := filepath.Join(stageDir, filename)
	if err := saveFile(ctx, file.URL, stagedJar, sha512.New(), strings.ToLower(file.Hashes.SHA512)); err != nil {
		return ModInfo{}, err
	}
	metadata.JarFilename = filename
	metadata.JarSHA512 = strings.ToLower(file.Hashes.SHA512)
	metadata.IconFile, err = downloadCachedIcon(ctx, metadata.IconURL, stageDir)
	if err != nil {
		return ModInfo{}, err
	}
	if err := writeModMetadata(filepath.Join(stageDir, "metadata.json"), metadata); err != nil {
		return ModInfo{}, err
	}

	jarBackup := oldJarPath + ".tinker-backup"
	cacheBackup := cacheDir + ".tinker-backup"
	jarBackupExists, err := pathExists(jarBackup)
	if err != nil {
		return ModInfo{}, err
	}
	cacheBackupExists, err := pathExists(cacheBackup)
	if err != nil {
		return ModInfo{}, err
	}
	if jarBackupExists || cacheBackupExists {
		return ModInfo{}, fmt.Errorf("a previous mod update left a backup; inspect it before trying again")
	}

	if err := os.Rename(oldJarPath, jarBackup); err != nil {
		return ModInfo{}, err
	}
	if err := os.Rename(cacheDir, cacheBackup); err != nil {
		return ModInfo{}, rollbackModSwap(err, "", "", jarBackup, oldJarPath, false, true)
	}
	if err := os.Rename(stagedJar, newJarPath); err != nil {
		return ModInfo{}, rollbackModSwap(err, "", cacheDir, jarBackup, oldJarPath, true, true)
	}
	if err := os.Rename(stageDir, cacheDir); err != nil {
		return ModInfo{}, rollbackModSwap(err, newJarPath, cacheDir, jarBackup, oldJarPath, true, true)
	}
	if err := os.Remove(jarBackup); err != nil {
		return ModInfo{}, fmt.Errorf("version changed but old jar backup could not be removed: %w", err)
	}
	if err := os.RemoveAll(cacheBackup); err != nil {
		return ModInfo{}, fmt.Errorf("version changed but old metadata backup could not be removed: %w", err)
	}

	absJarPath, err := filepath.Abs(newJarPath)
	if err != nil {
		return ModInfo{}, err
	}
	return modInfoFromMetadata(metadata, absJarPath), nil
}

func (m *Manager) ListMods(ctx context.Context, serverID string) ([]ModInfo, error) {
	m.modsMu.Lock()
	defer m.modsMu.Unlock()

	server, err := m.Info(serverID)
	if err != nil {
		return nil, err
	}
	modsDir, err := m.modsDirectory(serverID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(modsDir)
	if err != nil {
		return nil, err
	}

	jars := make(map[string]string)
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".jar") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		jarPath, err := filepath.Abs(filepath.Join(modsDir, entry.Name()))
		if err != nil {
			return nil, err
		}
		jars[entry.Name()] = jarPath
	}

	serverDir := filepath.Join(m.Root, serverID)
	cacheRoot := filepath.Join(serverDir, "tinker", "mods")
	cacheEntries, err := os.ReadDir(cacheRoot)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	var mods []ModInfo
	managedJars := map[string]bool{}
	for _, entry := range cacheEntries {
		if !entry.IsDir() || !validIDRegex.MatchString(entry.Name()) {
			continue
		}
		cacheDir := filepath.Join(cacheRoot, entry.Name())
		metadata, err := readModMetadata(filepath.Join(cacheDir, "metadata.json"))
		if err != nil {
			return nil, fmt.Errorf("read cached mod %s: %w", entry.Name(), err)
		}
		if metadata.ProjectID != entry.Name() {
			return nil, fmt.Errorf("cached mod folder %s does not match its project ID", entry.Name())
		}
		filename, err := validJarFilename(metadata.JarFilename)
		if err != nil {
			return nil, err
		}
		jarPath, ok := jars[filename]
		if !ok {
			continue
		}

		if time.Since(metadata.LastChecked) >= modMetadataRefreshInterval {
			metadata, err = refreshModMetadata(ctx, server, cacheDir, metadata)
			if err != nil {
				return nil, fmt.Errorf("refresh metadata for %s: %w", metadata.Name, err)
			}
		}
		mods = append(mods, modInfoFromMetadata(metadata, jarPath))
		managedJars[filename] = true
	}

	for filename, jarPath := range jars {
		if managedJars[filename] {
			continue
		}
		mods = append(mods, ModInfo{
			Name:    filename,
			Path:    jarPath,
			Enabled: true,
		})
	}
	sort.Slice(mods, func(i, j int) bool {
		return strings.ToLower(mods[i].Name) < strings.ToLower(mods[j].Name)
	})
	return mods, nil
}

func (m *Manager) modServerInfo(serverID string) (ServerInfo, error) {
	info, err := m.Info(serverID)
	if err != nil {
		return ServerInfo{}, err
	}
	if info.Type != "fabric" {
		return ServerInfo{}, fmt.Errorf("%w: Modrinth mod installs currently require a Fabric server", ErrBadType)
	}
	if info.Version == "" {
		return ServerInfo{}, fmt.Errorf("%w: server Minecraft version is unknown", ErrBadVersion)
	}
	return info, nil
}

func (m *Manager) requireStopped(serverID string) error {
	running, err := m.Running(serverID)
	if err != nil {
		return err
	}
	if running {
		return ErrAlreadyRunning
	}
	return nil
}

func (m *Manager) resolveModPath(modPath string) (serverID, serverDir, modsDir, jarPath, filename string, err error) {
	root, err := filepath.Abs(m.Root)
	if err != nil {
		return "", "", "", "", "", err
	}
	jarPath, err = filepath.Abs(modPath)
	if err != nil {
		return "", "", "", "", "", err
	}
	rel, err := filepath.Rel(root, jarPath)
	if err != nil {
		return "", "", "", "", "", fmt.Errorf("%w: mod path is outside Tinker's server folder", ErrBadPath)
	}
	parts := strings.Split(rel, string(os.PathSeparator))
	if len(parts) != 3 || !validID.MatchString(parts[0]) || parts[1] != "mods" ||
		!strings.EqualFold(filepath.Ext(parts[2]), ".jar") {
		return "", "", "", "", "", fmt.Errorf("%w: expected a jar directly inside a Tinker server's mods folder", ErrBadPath)
	}
	info, err := os.Lstat(jarPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", "", "", "", ErrModNotFound
		}
		return "", "", "", "", "", err
	}
	if !info.Mode().IsRegular() {
		return "", "", "", "", "", fmt.Errorf("%w: mod path is not a regular file", ErrBadPath)
	}
	serverID = parts[0]
	serverDir = filepath.Join(root, serverID)
	modsDir = filepath.Join(serverDir, "mods")
	filename = parts[2]
	return serverID, serverDir, modsDir, jarPath, filename, nil
}

func findModCacheForJar(serverDir, filename string) (string, modMetadata, bool, error) {
	cacheRoot := filepath.Join(serverDir, "tinker", "mods")
	entries, err := os.ReadDir(cacheRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", modMetadata{}, false, nil
		}
		return "", modMetadata{}, false, err
	}
	var (
		foundDir  string
		foundMeta modMetadata
	)
	for _, entry := range entries {
		if !entry.IsDir() || !validIDRegex.MatchString(entry.Name()) {
			continue
		}
		dir := filepath.Join(cacheRoot, entry.Name())
		metadata, err := readModMetadata(filepath.Join(dir, "metadata.json"))
		if err != nil {
			return "", modMetadata{}, false, fmt.Errorf("read cached mod %s: %w", entry.Name(), err)
		}
		if metadata.JarFilename != filename {
			continue
		}
		if foundDir != "" {
			return "", modMetadata{}, false, fmt.Errorf("multiple cached mods refer to %s", filename)
		}
		foundDir, foundMeta = dir, metadata
	}
	if foundDir == "" {
		return "", modMetadata{}, false, nil
	}
	return foundDir, foundMeta, true, nil
}

func refreshModMetadata(ctx context.Context, server ServerInfo, cacheDir string, old modMetadata) (modMetadata, error) {
	updated, _, err := fetchModrinthMetadata(ctx, old.ProjectID, old.VersionID, server.Version, server.Type)
	if err != nil {
		return modMetadata{}, err
	}
	updated.JarFilename = old.JarFilename
	updated.JarSHA512 = old.JarSHA512

	oldIconPath := filepath.Join(cacheDir, old.IconFile)
	keepIcon := updated.IconURL == old.IconURL && updated.ProjectUpdate == old.ProjectUpdate && old.IconFile != ""
	if keepIcon {
		if _, err := os.Stat(oldIconPath); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return modMetadata{}, err
			}
			keepIcon = false
		}
	}
	if keepIcon {
		updated.IconFile = old.IconFile
	} else {
		updated.IconFile, err = downloadCachedIcon(ctx, updated.IconURL, cacheDir)
		if err != nil {
			return modMetadata{}, err
		}
	}

	if err := writeModMetadata(filepath.Join(cacheDir, "metadata.json"), updated); err != nil {
		if updated.IconFile != "" && updated.IconFile != old.IconFile {
			_ = os.Remove(filepath.Join(cacheDir, updated.IconFile))
		}
		return modMetadata{}, err
	}
	if old.IconFile != "" && old.IconFile != updated.IconFile {
		if err := os.Remove(oldIconPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return modMetadata{}, err
		}
	}
	return updated, nil
}

func downloadCachedIcon(ctx context.Context, iconURL, cacheDir string) (string, error) {
	if iconURL == "" {
		return "", nil
	}
	u, err := url.ParseRequestURI(iconURL)
	if err != nil || u.Scheme != "https" || u.Hostname() != "cdn.modrinth.com" {
		return "", fmt.Errorf("Modrinth returned an invalid icon URL")
	}
	ext := strings.ToLower(filepath.Ext(u.Path))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
	default:
		ext = ".img"
	}
	filename := fmt.Sprintf("icon-%d%s", time.Now().UnixNano(), ext)
	if err := saveFile(ctx, iconURL, filepath.Join(cacheDir, filename), nil, ""); err != nil {
		return "", fmt.Errorf("download mod icon: %w", err)
	}
	return filename, nil
}

func selectedModrinthFile(version modrinthVersionResponse) (modrinthFileInfo, error) {
	if len(version.Files) == 0 {
		return modrinthFileInfo{}, fmt.Errorf("Modrinth version has no downloadable files")
	}
	for _, file := range version.Files {
		if file.Primary {
			return validateModrinthFile(file)
		}
	}
	return validateModrinthFile(version.Files[0])
}

func validateModrinthFile(file modrinthFileInfo) (modrinthFileInfo, error) {
	u, err := url.ParseRequestURI(file.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() != "cdn.modrinth.com" {
		return modrinthFileInfo{}, fmt.Errorf("Modrinth returned an invalid download URL")
	}
	if _, err := validJarFilename(file.Filename); err != nil {
		return modrinthFileInfo{}, err
	}
	return file, nil
}

func validJarFilename(filename string) (string, error) {
	safe := filepath.Base(filename)
	if filename == "" || safe != filename || !strings.EqualFold(filepath.Ext(safe), ".jar") {
		return "", fmt.Errorf("Modrinth returned an invalid jar filename")
	}
	return safe, nil
}

func writeModMetadata(path string, metadata modMetadata) error {
	data, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".metadata-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	backup := path + ".backup"
	if _, err := os.Stat(path); err == nil {
		backupExists, err := pathExists(backup)
		if err != nil {
			return err
		}
		if backupExists {
			return fmt.Errorf("metadata backup already exists at %s", backup)
		}
		if err := os.Rename(path, backup); err != nil {
			return err
		}
		if err := os.Rename(tmpPath, path); err != nil {
			if restoreErr := os.Rename(backup, path); restoreErr != nil {
				return fmt.Errorf("write metadata: %v; restore previous metadata: %w", err, restoreErr)
			}
			return err
		}
		if err := os.Remove(backup); err != nil {
			return fmt.Errorf("metadata updated but backup could not be removed: %w", err)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(tmpPath, path)
}

func readModMetadata(path string) (modMetadata, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return modMetadata{}, err
	}
	var metadata modMetadata
	if err := json.Unmarshal(data, &metadata); err != nil {
		return modMetadata{}, fmt.Errorf("invalid metadata JSON: %w", err)
	}
	if !validIDRegex.MatchString(metadata.ProjectID) || !validIDRegex.MatchString(metadata.VersionID) {
		return modMetadata{}, fmt.Errorf("metadata contains an invalid Modrinth ID")
	}
	if _, err := validJarFilename(metadata.JarFilename); err != nil {
		return modMetadata{}, err
	}
	return metadata, nil
}

func modInfoFromMetadata(metadata modMetadata, jarPath string) ModInfo {
	return ModInfo{
		ProjectID: metadata.ProjectID,
		VersionID: metadata.VersionID,
		Name:      metadata.Name,
		IconPath:  metadata.IconURL,
		Desc:      metadata.Description,
		SourceURL: metadata.SourceURL,
		Path:      jarPath,
		Version:   metadata.Version,
		IsLatest:  metadata.IsLatest,
		Author:    metadata.Author,
		AuthorURL: metadata.AuthorURL,
		Enabled:   true,
	}
}

func pathExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func rollbackModSwap(cause error, newJarPath, cacheDir, jarBackup, oldJarPath string, cacheBackedUp, jarBackedUp bool) error {
	if newJarPath != "" {
		if err := os.Remove(newJarPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			cause = fmt.Errorf("%w; remove new jar during rollback: %v", cause, err)
		}
	}
	if cacheBackedUp {
		cacheBackup := cacheDir + ".tinker-backup"
		if err := os.Rename(cacheBackup, cacheDir); err != nil {
			cause = fmt.Errorf("%w; restore old metadata during rollback: %v", cause, err)
		}
	}
	if jarBackedUp {
		if err := os.Rename(jarBackup, oldJarPath); err != nil {
			cause = fmt.Errorf("%w; restore old jar during rollback: %v", cause, err)
		}
	}
	return cause
}
