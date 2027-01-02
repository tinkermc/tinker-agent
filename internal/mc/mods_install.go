package mc

import (
	"context"
	"crypto/sha512"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type preparedMod struct {
	projectID string
	version   modrinthVersionResponse
	metadata  modMetadata
}

type modInstallRecord struct {
	jarPath  string
	cacheDir string
}

type modInstallTx struct {
	records []modInstallRecord
}

func (tx *modInstallTx) installPrepared(ctx context.Context, m *Manager, serverDir, modsDir string, mod preparedMod) (ModInfo, error) {
	info, record, err := m.installPreparedMod(ctx, serverDir, modsDir, mod)
	if err != nil {
		return ModInfo{}, err
	}
	tx.records = append(tx.records, record)
	return info, nil
}

func (tx *modInstallTx) rollback() {
	for i := len(tx.records) - 1; i >= 0; i-- {
		record := tx.records[i]
		_ = os.Remove(record.jarPath)
		_ = os.RemoveAll(record.cacheDir)
	}
	tx.records = nil
}

func (m *Manager) prepareMod(ctx context.Context, server ServerInfo, projectID string, version modrinthVersionResponse) (preparedMod, error) {
	metadata, err := fetchModrinthMetadataFromVersion(ctx, projectID, version, server.Version, server.Type)
	if err != nil {
		return preparedMod{}, err
	}
	return preparedMod{projectID: projectID, version: version, metadata: metadata}, nil
}

func isRequiredDependency(dep modrinthDependency) bool {
	switch strings.ToLower(strings.TrimSpace(dep.DependencyType)) {
	case "", "required":
		return true
	default:
		return false
	}
}

func resolveModrinthDependency(ctx context.Context, server ServerInfo, dep modrinthDependency) (string, modrinthVersionResponse, error) {
	if dep.VersionID != "" {
		version, err := fetchModrinthVersionByID(ctx, dep.VersionID)
		if err != nil {
			return "", modrinthVersionResponse{}, err
		}
		if dep.ProjectID != "" && version.ProjectID != dep.ProjectID {
			return "", modrinthVersionResponse{}, fmt.Errorf("dependency %s belongs to a different project", dep.VersionID)
		}
		return version.ProjectID, version, nil
	}
	if dep.ProjectID == "" {
		return "", modrinthVersionResponse{}, fmt.Errorf("dependency has no project or version ID")
	}
	versionID, err := fetchLatestCompatibleVersion(ctx, dep.ProjectID, server.Version, server.Type)
	if err != nil {
		return "", modrinthVersionResponse{}, err
	}
	version, err := fetchModrinthVersion(ctx, dep.ProjectID, versionID)
	if err != nil {
		return "", modrinthVersionResponse{}, err
	}
	return dep.ProjectID, version, nil
}

func modProjectInstalled(serverDir, modsDir, projectID string) bool {
	if !validIDRegex.MatchString(projectID) {
		return false
	}
	cacheDir := filepath.Join(serverDir, "tinker", "mods", projectID)
	metadata, err := readModMetadata(filepath.Join(cacheDir, "metadata.json"))
	if err != nil {
		return false
	}
	filename, err := validJarFilename(metadata.JarFilename)
	if err != nil {
		return false
	}
	info, err := os.Stat(filepath.Join(modsDir, filename))
	return err == nil && info.Mode().IsRegular()
}

// planModDependencies returns the missing required dependencies of rootVersion
// in dependency-first order. Dependencies already installed on disk are skipped.
func (m *Manager) planModDependencies(ctx context.Context, server ServerInfo, rootVersion modrinthVersionResponse, rootProjectID, serverDir, modsDir string) ([]preparedMod, error) {
	var ordered []preparedMod
	seen := map[string]bool{rootProjectID: true}
	visiting := map[string]bool{}

	var add func(dep modrinthDependency) error
	add = func(dep modrinthDependency) error {
		if !isRequiredDependency(dep) {
			return nil
		}
		depProjectID, depVersion, err := resolveModrinthDependency(ctx, server, dep)
		if err != nil {
			return err
		}
		if depProjectID == "" || depProjectID == rootProjectID || seen[depProjectID] || visiting[depProjectID] {
			return nil
		}
		if modProjectInstalled(serverDir, modsDir, depProjectID) {
			seen[depProjectID] = true
			return nil
		}
		depMetadata, err := fetchModrinthMetadataFromVersion(ctx, depProjectID, depVersion, server.Version, server.Type)
		if err != nil {
			return fmt.Errorf("dependency %s: %w", depProjectID, err)
		}

		visiting[depProjectID] = true
		for _, child := range depVersion.Dependencies {
			if err := add(child); err != nil {
				return err
			}
		}
		visiting[depProjectID] = false
		seen[depProjectID] = true
		ordered = append(ordered, preparedMod{
			projectID: depProjectID,
			version:   depVersion,
			metadata:  depMetadata,
		})
		return nil
	}

	for _, dep := range rootVersion.Dependencies {
		if err := add(dep); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

func (m *Manager) installPreparedMod(ctx context.Context, serverDir, modsDir string, mod preparedMod) (ModInfo, modInstallRecord, error) {
	file, err := selectedModrinthFile(mod.version)
	if err != nil {
		return ModInfo{}, modInstallRecord{}, err
	}
	filename, err := validJarFilename(file.Filename)
	if err != nil {
		return ModInfo{}, modInstallRecord{}, err
	}
	if file.Hashes.SHA512 == "" {
		return ModInfo{}, modInstallRecord{}, fmt.Errorf("Modrinth did not provide a SHA-512 checksum for the mod")
	}

	cacheRoot := filepath.Join(serverDir, "tinker", "mods")
	if err := os.MkdirAll(cacheRoot, 0o755); err != nil {
		return ModInfo{}, modInstallRecord{}, err
	}
	cacheDir := filepath.Join(cacheRoot, mod.projectID)
	if _, err := os.Stat(cacheDir); err == nil {
		return ModInfo{}, modInstallRecord{}, ErrModAlreadyAdded
	} else if !errors.Is(err, os.ErrNotExist) {
		return ModInfo{}, modInstallRecord{}, err
	}

	jarPath := filepath.Join(modsDir, filename)
	if _, err := os.Stat(jarPath); err == nil {
		return ModInfo{}, modInstallRecord{}, ErrModAlreadyAdded
	} else if !errors.Is(err, os.ErrNotExist) {
		return ModInfo{}, modInstallRecord{}, err
	}

	stageDir, err := os.MkdirTemp(cacheRoot, ".install-")
	if err != nil {
		return ModInfo{}, modInstallRecord{}, err
	}
	defer os.RemoveAll(stageDir)

	stagedJar := filepath.Join(stageDir, filename)
	if err := saveFile(ctx, file.URL, stagedJar, sha512.New(), strings.ToLower(file.Hashes.SHA512)); err != nil {
		return ModInfo{}, modInstallRecord{}, err
	}
	metadata := mod.metadata
	metadata.JarFilename = filename
	metadata.JarSHA512 = strings.ToLower(file.Hashes.SHA512)
	metadata.DownloadURL = file.URL
	metadata.IconFile, err = downloadCachedIcon(ctx, metadata.IconURL, stageDir)
	if err != nil {
		return ModInfo{}, modInstallRecord{}, err
	}
	if err := writeModMetadata(filepath.Join(stageDir, "metadata.json"), metadata); err != nil {
		return ModInfo{}, modInstallRecord{}, err
	}

	if err := os.Rename(stagedJar, jarPath); err != nil {
		return ModInfo{}, modInstallRecord{}, err
	}
	if err := os.Rename(stageDir, cacheDir); err != nil {
		_ = os.Remove(jarPath)
		return ModInfo{}, modInstallRecord{}, err
	}

	absJarPath, err := filepath.Abs(jarPath)
	if err != nil {
		return ModInfo{}, modInstallRecord{}, err
	}
	return modInfoFromMetadata(metadata, absJarPath), modInstallRecord{jarPath: jarPath, cacheDir: cacheDir}, nil
}

func (m *Manager) installModLocked(ctx context.Context, serverID, projectID, versionID string) (ModInfo, error) {
	server, err := m.modServerInfo(serverID)
	if err != nil {
		return ModInfo{}, err
	}
	if err := m.requireStopped(serverID); err != nil {
		return ModInfo{}, err
	}
	return m.installModForServerLocked(ctx, server, projectID, versionID)
}

func (m *Manager) installModForServerLocked(ctx context.Context, server ServerInfo, projectID, versionID string) (ModInfo, error) {
	modsDir, err := m.modsDirectory(server.ID)
	if err != nil {
		return ModInfo{}, err
	}
	serverDir := filepath.Join(m.Root, server.ID)

	version, err := fetchModrinthVersion(ctx, projectID, versionID)
	if err != nil {
		return ModInfo{}, err
	}
	root, err := m.prepareMod(ctx, server, projectID, version)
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

	cacheDir := filepath.Join(serverDir, "tinker", "mods", projectID)
	if _, err := os.Stat(cacheDir); err == nil {
		return ModInfo{}, ErrModAlreadyAdded
	} else if !errors.Is(err, os.ErrNotExist) {
		return ModInfo{}, err
	}
	if _, err := os.Stat(filepath.Join(modsDir, filename)); err == nil {
		return ModInfo{}, ErrModAlreadyAdded
	} else if !errors.Is(err, os.ErrNotExist) {
		return ModInfo{}, err
	}

	dependencies, err := m.planModDependencies(ctx, server, version, projectID, serverDir, modsDir)
	if err != nil {
		return ModInfo{}, err
	}

	tx := &modInstallTx{}
	ok := false
	defer func() {
		if !ok {
			tx.rollback()
		}
	}()
	for _, dep := range dependencies {
		if _, err := tx.installPrepared(ctx, m, serverDir, modsDir, dep); err != nil {
			return ModInfo{}, fmt.Errorf("install dependency %s: %w", dep.metadata.Name, err)
		}
	}
	info, err := tx.installPrepared(ctx, m, serverDir, modsDir, root)
	if err != nil {
		return ModInfo{}, err
	}
	ok = true
	return info, nil
}
