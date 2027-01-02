package mc

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const (
	neoforgeVersionsURL = "https://maven.neoforged.net/api/maven/versions/releases/net/neoforged/neoforge"
	neoforgeMavenURL    = "https://maven.neoforged.net/releases/net/neoforged/neoforge"
)

var validLoaderVersion = regexp.MustCompile(`^[0-9A-Za-z._+~-]{1,64}$`)

// neoforgeVersionForMC picks the newest NeoForge version for a Minecraft
// version. NeoForge versions use a different numbering scheme per Minecraft
// generation, so map the Minecraft version to the matching NeoForge prefix.
func neoforgeVersionForMC(ctx context.Context, mcVersion string) (string, error) {
	prefix, err := neoforgeVersionPrefix(mcVersion)
	if err != nil {
		return "", err
	}
	var response struct {
		Versions []string `json:"versions"`
	}
	if err := getJSON(ctx, neoforgeVersionsURL, &response); err != nil {
		return "", fmt.Errorf("fetch NeoForge versions: %w", err)
	}
	var stable, fallback string
	for _, version := range response.Versions {
		if !strings.HasPrefix(version, prefix) || !validLoaderVersion.MatchString(version) {
			continue
		}
		if fallback == "" || compareVersions(version, fallback) > 0 {
			fallback = version
		}
		if !strings.ContainsAny(version, "-+") {
			if stable == "" || compareVersions(version, stable) > 0 {
				stable = version
			}
		}
	}
	if stable != "" {
		return stable, nil
	}
	if fallback != "" {
		return fallback, nil
	}
	return "", fmt.Errorf("%w: NeoForge doesn't support Minecraft %s yet", ErrBadVersion, mcVersion)
}

func neoforgeVersionPrefix(mcVersion string) (string, error) {
	switch {
	case mcVersion == "1.20.1":
		return "47.1.", nil
	case strings.HasPrefix(mcVersion, "1.20."):
		parts := strings.Split(mcVersion, ".")
		if len(parts) == 3 {
			return "20." + parts[2] + ".", nil
		}
	case mcVersion == "1.21":
		return "21.0.", nil
	case strings.HasPrefix(mcVersion, "1.21."):
		return "21." + strings.TrimPrefix(mcVersion, "1.21.") + ".", nil
	case strings.HasPrefix(mcVersion, "26."):
		return mcVersion + ".", nil
	}
	return "", fmt.Errorf("%w: NeoForge doesn't support Minecraft %s yet", ErrBadVersion, mcVersion)
}

// compareVersions compares two version strings numerically where possible.
func compareVersions(a, b string) int {
	partsA := strings.FieldsFunc(a, func(r rune) bool { return r == '.' || r == '-' || r == '+' })
	partsB := strings.FieldsFunc(b, func(r rune) bool { return r == '.' || r == '-' || r == '+' })
	for i := 0; i < len(partsA) || i < len(partsB); i++ {
		var pa, pb string
		if i < len(partsA) {
			pa = partsA[i]
		}
		if i < len(partsB) {
			pb = partsB[i]
		}
		if pa == pb {
			continue
		}
		na, errA := parseVersionNumber(pa)
		nb, errB := parseVersionNumber(pb)
		switch {
		case errA == nil && errB == nil:
			if na > nb {
				return 1
			}
			return -1
		case errA == nil:
			return 1
		case errB == nil:
			return -1
		case pa > pb:
			return 1
		default:
			return -1
		}
	}
	return 0
}

func parseVersionNumber(s string) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("not a number")
		}
		n = n*10 + int(r-'0')
	}
	return n, nil
}

// installNeoForge downloads and runs the official NeoForge installer into dir.
// It returns the Minecraft version and the NeoForge loader version installed.
func installNeoForge(ctx context.Context, mcVersion, dir, java string) (string, string, error) {
	if mcVersion == "" {
		v, err := latestRelease(ctx)
		if err != nil {
			return "", "", err
		}
		mcVersion = v
	}
	if !validVersion.MatchString(mcVersion) {
		return "", "", fmt.Errorf("%w: %q", ErrBadVersion, mcVersion)
	}
	loaderVersion, err := neoforgeVersionForMC(ctx, mcVersion)
	if err != nil {
		return "", "", err
	}
	installerPath := filepath.Join(dir, ".neoforge-installer.jar")
	installerURL := fmt.Sprintf("%s/%s/neoforge-%s-installer.jar",
		neoforgeMavenURL, url.PathEscape(loaderVersion), url.PathEscape(loaderVersion))
	if err := saveFile(ctx, installerURL, installerPath, nil, ""); err != nil {
		return "", "", fmt.Errorf("download NeoForge installer: %w", err)
	}
	defer os.Remove(installerPath)
	defer os.Remove(installerPath + ".log")

	if java == "" {
		java = "java"
	}
	cmd := exec.CommandContext(ctx, java, "-jar", installerPath, "--installServer", dir)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(output))
		if len(text) > 1200 {
			text = text[len(text)-1200:]
		}
		if text != "" {
			return "", "", fmt.Errorf("NeoForge installer failed: %w: %s", err, text)
		}
		return "", "", fmt.Errorf("NeoForge installer failed: %w", err)
	}
	if _, err := neoforgeArgsFile(dir, loaderVersion); err != nil {
		return "", "", fmt.Errorf("NeoForge installed but launch arguments are missing: %w", err)
	}
	return mcVersion, loaderVersion, nil
}

// neoforgeArgsFile returns the relative path to NeoForge's launch arguments
// file. An empty loader version scans the installed NeoForge libraries.
func neoforgeArgsFile(dir, loaderVersion string) (string, error) {
	argsName := "unix_args.txt"
	if runtime.GOOS == "windows" {
		argsName = "win_args.txt"
	}
	if loaderVersion != "" {
		rel := filepath.Join("libraries", "net", "neoforged", "neoforge", loaderVersion, argsName)
		if info, err := os.Stat(filepath.Join(dir, rel)); err == nil && info.Mode().IsRegular() {
			return rel, nil
		}
		return "", fmt.Errorf("NeoForge arguments for %s are missing", loaderVersion)
	}
	base := filepath.Join(dir, "libraries", "net", "neoforged", "neoforge")
	entries, err := os.ReadDir(base)
	if err != nil {
		return "", err
	}
	found := ""
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		rel := filepath.Join("libraries", "net", "neoforged", "neoforge", entry.Name(), argsName)
		if info, err := os.Stat(filepath.Join(dir, rel)); err == nil && info.Mode().IsRegular() {
			if found == "" || compareVersions(entry.Name(), filepath.Base(filepath.Dir(found))) > 0 {
				found = rel
			}
		}
	}
	if found == "" {
		return "", fmt.Errorf("NeoForge launch arguments were not found")
	}
	return found, nil
}

// detectNeoForge checks whether dir contains a NeoForge server installation.
func detectNeoForge(dir string) (loaderVersion, mcVersion string, ok bool) {
	rel, err := neoforgeArgsFile(dir, "")
	if err != nil {
		return "", "", false
	}
	loaderVersion = filepath.Base(filepath.Dir(rel))
	mcVersion = detectNeoForgeMC(dir, loaderVersion)
	return loaderVersion, mcVersion, true
}

var neoforgeMCVersionLine = regexp.MustCompile(`--fml\.mcVersion\s+([0-9A-Za-z._-]+)`)

func detectNeoForgeMC(dir, loaderVersion string) string {
	var mcVersion string
	for _, name := range []string{"unix_args.txt", "win_args.txt"} {
		path := filepath.Join(dir, "libraries", "net", "neoforged", "neoforge", loaderVersion, name)
		if data, err := os.ReadFile(path); err == nil {
			if match := neoforgeMCVersionLine.FindSubmatch(data); len(match) == 2 {
				return string(match[1])
			}
		}
	}
	// Fall back to the Minecraft server library directory.
	serverBase := filepath.Join(dir, "libraries", "net", "minecraft", "server")
	entries, err := os.ReadDir(serverBase)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		version := entry.Name()
		if !validVersion.MatchString(version) {
			continue
		}
		jar := filepath.Join(serverBase, version, "server-"+version+".jar")
		if _, err := os.Stat(jar); err == nil {
			if mcVersion == "" || compareVersions(version, mcVersion) > 0 {
				mcVersion = version
			}
		}
	}
	return mcVersion
}
