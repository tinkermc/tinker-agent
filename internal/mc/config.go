package mc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// ServerConfig is the editable set of settings shown on Dash's Server tab.
// Gameplay values live in server.properties, memory lives in tinker.json, and
// the icon is a 64x64 PNG called server-icon.png.
type ServerConfig struct {
	Name         string
	Motd         string
	Difficulty   string
	Gamemode     string
	MaxPlayers   int
	ViewDistance int
	PvP          bool
	Whitelist    bool
	OnlineMode   bool
	AllowFlight  bool
	MemoryMB     int
	Port         int
	HasIcon      bool
	JavaVersion  string
}

// ConfigUpdate only edits the fields that are non-nil.
type ConfigUpdate struct {
	Name         *string
	Motd         *string
	Difficulty   *string
	Gamemode     *string
	MaxPlayers   *int32
	ViewDistance *int32
	PvP          *bool
	Whitelist    *bool
	OnlineMode   *bool
	AllowFlight  *bool
	MemoryMB     *int32
	Port         *int32
}

const (
	iconFile     = "server-icon.png"
	maxIconBytes = 1 << 20 // 1 MiB is generous for a 64x64 PNG
)

var javaVersionPattern = regexp.MustCompile(`(?i)version "([^"]+)"`)

func boolProperty(props map[string]string, key string, fallback bool) bool {
	value, ok := props[key]
	if !ok || value == "" {
		return fallback
	}
	return strings.EqualFold(value, "true")
}

func intProperty(props map[string]string, key string, fallback int) int {
	if n, err := strconv.Atoi(props[key]); err == nil && n > 0 {
		return n
	}
	return fallback
}

func stringProperty(props map[string]string, key, fallback string) string {
	if value := strings.TrimSpace(props[key]); value != "" {
		return value
	}
	return fallback
}

// configFor reads the current editable settings and icon for one server.
func (m *Manager) configFor(id string, info ServerInfo) (ServerConfig, []byte, error) {
	dir := filepath.Join(m.Root, id)
	props := readProperties(dir)
	iconPath := filepath.Join(dir, iconFile)
	iconBytes, err := os.ReadFile(iconPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return ServerConfig{}, nil, err
		}
		iconBytes = nil
	}
	if info, err := os.Stat(iconPath); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		iconBytes = nil
	}
	return ServerConfig{
		Name:         info.Name,
		Motd:         props["motd"],
		Difficulty:   stringProperty(props, "difficulty", "easy"),
		Gamemode:     stringProperty(props, "gamemode", "survival"),
		MaxPlayers:   intProperty(props, "max-players", 20),
		ViewDistance: intProperty(props, "view-distance", 10),
		PvP:          boolProperty(props, "pvp", true),
		Whitelist:    boolProperty(props, "white-list", false),
		OnlineMode:   boolProperty(props, "online-mode", true),
		AllowFlight:  boolProperty(props, "allow-flight", false),
		MemoryMB:     info.MemoryMB,
		Port:         info.Port,
		HasIcon:      len(iconBytes) > 0,
		JavaVersion:  javaRuntimeVersion(m.Java),
	}, iconBytes, nil
}

// ServerConfig returns the settings shown on Dash's Server tab and the raw
// server-icon.png bytes when one is set.
func (m *Manager) ServerConfig(id string) (ServerConfig, []byte, error) {
	info, err := m.Info(id)
	if err != nil {
		return ServerConfig{}, nil, err
	}
	return m.configFor(id, info)
}

// beginMaintenance marks a stopped server as busy for an operation that
// changes files the server needs at startup, so a Start can't race with it.
func (m *Manager) beginMaintenance(id string) (*server, error) {
	if _, err := m.Info(id); err != nil {
		return nil, err
	}
	s, err := m.get(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return nil, ErrAlreadyRunning
	}
	if s.maintenance {
		return nil, ErrBusy
	}
	s.maintenance = true
	return s, nil
}

func (m *Manager) endMaintenance(s *server) {
	s.mu.Lock()
	s.maintenance = false
	s.mu.Unlock()
}

func (m *Manager) UpdateConfig(id string, update ConfigUpdate) (ServerConfig, error) {
	if _, err := m.Info(id); err != nil {
		return ServerConfig{}, err
	}
	m.configMu.Lock()
	defer m.configMu.Unlock()
	dir := filepath.Join(m.Root, id)

	settings := loadSettings(dir, id)
	props := map[string]string{}
	settingsChanged := false

	if update.Name != nil {
		name := strings.TrimSpace(*update.Name)
		if name == "" || utf8.RuneCountInString(name) > 64 {
			return ServerConfig{}, ErrBadName
		}
		if name != settings.Name {
			settings.Name = name
			settingsChanged = true
		}
	}
	if update.Motd != nil {
		motd := strings.ReplaceAll(*update.Motd, "\r\n", "\n")
		motd = strings.ReplaceAll(motd, "\r", "\n")
		motd = strings.TrimRight(motd, "\n")
		if utf8.RuneCountInString(motd) > 256 {
			return ServerConfig{}, fmt.Errorf("%w: MOTD must be 256 characters or fewer", ErrBadConfig)
		}
		props["motd"] = motd
	}
	if update.Difficulty != nil {
		difficulty := strings.ToLower(strings.TrimSpace(*update.Difficulty))
		switch difficulty {
		case "peaceful", "easy", "normal", "hard":
			props["difficulty"] = difficulty
		default:
			return ServerConfig{}, fmt.Errorf("%w: difficulty must be peaceful, easy, normal or hard", ErrBadConfig)
		}
	}
	if update.Gamemode != nil {
		gamemode := strings.ToLower(strings.TrimSpace(*update.Gamemode))
		switch gamemode {
		case "survival", "creative", "adventure", "spectator":
			props["gamemode"] = gamemode
		default:
			return ServerConfig{}, fmt.Errorf("%w: gamemode must be survival, creative, adventure or spectator", ErrBadConfig)
		}
	}
	if update.MaxPlayers != nil {
		n := int(*update.MaxPlayers)
		if n < 1 || n > 1000 {
			return ServerConfig{}, fmt.Errorf("%w: max players must be between 1 and 1000", ErrBadConfig)
		}
		props["max-players"] = strconv.Itoa(n)
	}
	if update.ViewDistance != nil {
		n := int(*update.ViewDistance)
		if n < 3 || n > 32 {
			return ServerConfig{}, fmt.Errorf("%w: view distance must be between 3 and 32 chunks", ErrBadConfig)
		}
		props["view-distance"] = strconv.Itoa(n)
	}
	if update.PvP != nil {
		props["pvp"] = strconv.FormatBool(*update.PvP)
	}
	if update.Whitelist != nil {
		props["white-list"] = strconv.FormatBool(*update.Whitelist)
	}
	if update.OnlineMode != nil {
		props["online-mode"] = strconv.FormatBool(*update.OnlineMode)
	}
	if update.AllowFlight != nil {
		props["allow-flight"] = strconv.FormatBool(*update.AllowFlight)
	}
	if update.MemoryMB != nil {
		n := int(*update.MemoryMB)
		if n < 512 {
			return ServerConfig{}, ErrBadMemory
		}
		if n != settings.MemoryMB {
			settings.MemoryMB = n
			settingsChanged = true
		}
	}
	if update.Port != nil {
		n := int(*update.Port)
		if n < 1024 || n > 65535 {
			return ServerConfig{}, ErrBadPort
		}
		if other, ok := m.portOwner(id, n); ok {
			return ServerConfig{}, fmt.Errorf("%w: port %d is already used by %s", ErrBadPort, n, other)
		}
		props["server-port"] = strconv.Itoa(n)
		props["query.port"] = strconv.Itoa(n)
	}

	if settingsChanged {
		if err := saveSettings(dir, settings); err != nil {
			return ServerConfig{}, err
		}
	}
	if len(props) > 0 {
		if err := updateServerProperties(dir, props); err != nil {
			return ServerConfig{}, err
		}
	}
	updated, err := m.Info(id)
	if err != nil {
		return ServerConfig{}, err
	}
	cfg, _, err := m.configFor(id, updated)
	return cfg, err
}

func (m *Manager) portOwner(id string, port int) (string, bool) {
	list, err := m.List()
	if err != nil {
		return "", false
	}
	for _, other := range list {
		if other.ID != id && other.Port == port {
			return other.Name, true
		}
	}
	return "", false
}

// ResetConfig restores the editable gameplay settings in server.properties to
// Minecraft's defaults, keeping the port, unrelated settings, the world, mods,
// name and memory allocation.
func (m *Manager) ResetConfig(id string) (ServerConfig, error) {
	info, err := m.Info(id)
	if err != nil {
		return ServerConfig{}, err
	}
	s, err := m.beginMaintenance(id)
	if err != nil {
		return ServerConfig{}, err
	}
	defer m.endMaintenance(s)

	m.configMu.Lock()
	defer m.configMu.Unlock()
	dir := filepath.Join(m.Root, id)
	defaults := map[string]string{
		"motd":          info.Name,
		"difficulty":    "easy",
		"gamemode":      "survival",
		"max-players":   "20",
		"view-distance": "10",
		"pvp":           "true",
		"white-list":    "false",
		"online-mode":   "true",
		"allow-flight":  "false",
	}
	if err := updateServerProperties(dir, defaults); err != nil {
		return ServerConfig{}, err
	}
	updated, err := m.Info(id)
	if err != nil {
		return ServerConfig{}, err
	}
	cfg, _, err := m.configFor(id, updated)
	return cfg, err
}

// ChangeSoftware downloads new server software for an existing server. The
// server must be stopped. Worlds, mods and settings stay in place.
func (m *Manager) ChangeSoftware(ctx context.Context, id, kind, version string) (ServerInfo, error) {
	info, err := m.Info(id)
	if err != nil {
		return ServerInfo{}, err
	}
	if kind == "" {
		kind = info.Type
	}
	switch kind {
	case "vanilla", "paper", "fabric", "neoforge":
	default:
		return ServerInfo{}, ErrBadType
	}
	version = strings.TrimSpace(version)
	s, err := m.beginMaintenance(id)
	if err != nil {
		return ServerInfo{}, err
	}
	defer m.endMaintenance(s)

	m.configMu.Lock()
	defer m.configMu.Unlock()
	dir := filepath.Join(m.Root, id)
	settings := loadSettings(dir, id)

	var mcVersion, loaderVersion, jar string
	if kind == "neoforge" {
		mcVersion, loaderVersion, err = installNeoForge(ctx, version, dir, m.Java)
		jar = "run.sh"
	} else {
		mcVersion, loaderVersion, err = downloadJar(ctx, kind, version, dir)
		jar = "server.jar"
	}
	if err != nil {
		return ServerInfo{}, err
	}
	settings.Type = kind
	settings.Version = mcVersion
	settings.LoaderVersion = loaderVersion
	settings.Jar = jar
	if err := saveSettings(dir, settings); err != nil {
		return ServerInfo{}, err
	}
	return m.Info(id)
}

// SetIcon validates and saves server-icon.png. Minecraft expects a 64x64 PNG.
func (m *Manager) SetIcon(id string, data []byte) error {
	if _, err := m.Info(id); err != nil {
		return err
	}
	if len(data) == 0 || len(data) > maxIconBytes {
		return fmt.Errorf("%w: icon must be a PNG under 1 MB", ErrBadConfig)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%w: icon must be a valid PNG image", ErrBadConfig)
	}
	if cfg.Width != 64 || cfg.Height != 64 {
		return fmt.Errorf("%w: icon must be 64x64 pixels", ErrBadConfig)
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		return fmt.Errorf("%w: icon must be a valid PNG image", ErrBadConfig)
	}
	m.configMu.Lock()
	defer m.configMu.Unlock()
	dir := filepath.Join(m.Root, id)
	if err := os.WriteFile(filepath.Join(dir, iconFile), data, 0o644); err != nil {
		return err
	}
	return nil
}

// DeleteIcon removes server-icon.png if it exists.
func (m *Manager) DeleteIcon(id string) error {
	if _, err := m.Info(id); err != nil {
		return err
	}
	m.configMu.Lock()
	defer m.configMu.Unlock()
	err := os.Remove(filepath.Join(m.Root, id, iconFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// DeleteServer removes a stopped server and all of its files.
func (m *Manager) DeleteServer(id string) error {
	s, err := m.beginMaintenance(id)
	if err != nil {
		return err
	}
	defer m.endMaintenance(s)
	m.configMu.Lock()
	defer m.configMu.Unlock()
	dir := filepath.Join(m.Root, id)
	if !m.insideRoot(dir) || filepath.Clean(dir) == filepath.Clean(m.Root) {
		return ErrBadID
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.servers, id)
	m.mu.Unlock()
	m.storageMu.Lock()
	delete(m.storageCache, id)
	m.storageMu.Unlock()
	return nil
}

// updateServerProperties changes keys in server.properties while preserving
// comments, blank lines and unrelated settings.
func updateServerProperties(dir string, changes map[string]string) error {
	path := filepath.Join(dir, "server.properties")
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	content := strings.ReplaceAll(string(raw), "\r\n", "\n")
	trailingNewline := strings.HasSuffix(content, "\n")
	if trailingNewline {
		content = strings.TrimSuffix(content, "\n")
	}
	var lines []string
	if content != "" {
		lines = strings.Split(content, "\n")
	}
	seen := map[string]bool{}
	next := make([]string, 0, len(lines)+len(changes))
	for _, line := range lines {
		key := propertyLineKey(line)
		if key == "" || !hasOwn(changes, key) {
			next = append(next, line)
			continue
		}
		seen[key] = true
		leading := line[:len(line)-len(strings.TrimLeft(line, " \t\f"))]
		next = append(next, leading+key+"="+propertiesEscape(changes[key]))
	}
	keys := make([]string, 0, len(changes))
	for key := range changes {
		if !seen[key] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		next = append(next, key+"="+propertiesEscape(changes[key]))
	}
	out := strings.Join(next, "\n")
	if trailingNewline || len(raw) == 0 {
		out += "\n"
	}
	return os.WriteFile(path, []byte(out), 0o644)
}

func hasOwn(changes map[string]string, key string) bool {
	_, ok := changes[key]
	return ok
}

func propertyLineKey(line string) string {
	trimmed := strings.TrimLeft(line, " \t\f")
	if trimmed == "" || trimmed[0] == '#' || trimmed[0] == '!' {
		return ""
	}
	escaped := false
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '=' || c == ':' || c == ' ' || c == '\t' || c == '\f' {
			return trimmed[:i]
		}
	}
	return trimmed
}

// detectJavaVersion returns a friendly name like "OpenJDK 21.0.7" for the
// Java runtime the Agent launches servers with, or "" when it can't be found.
func javaRuntimeVersion(java string) string {
	if java == "" {
		java = "java"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, java, "-version").CombinedOutput()
	if err != nil && len(output) == 0 {
		return ""
	}
	match := javaVersionPattern.FindStringSubmatch(string(output))
	if len(match) != 2 {
		return ""
	}
	prefix := "Java "
	if strings.Contains(strings.ToLower(string(output)), "openjdk") {
		prefix = "OpenJDK "
	}
	return prefix + match[1]
}

// propertiesEscape formats a value for server.properties (Java properties
// escaping, including newlines and non-ASCII characters).
func propertiesEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\f':
			b.WriteString(`\f`)
		default:
			switch {
			case r < 0x20 || r == 0x7f:
				fmt.Fprintf(&b, `\u%04x`, r)
			case r < 0x7f:
				b.WriteRune(r)
			case r <= 0xFFFF:
				fmt.Fprintf(&b, `\u%04x`, r)
			default:
				r1, r2 := utf16.EncodeRune(r)
				fmt.Fprintf(&b, `\u%04x\u%04x`, r1, r2)
			}
		}
	}
	return b.String()
}

// propertiesUnescape turns server.properties escapes back into text so Dash
// can show the MOTD as the user typed it.
func propertiesUnescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			i++
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
			i++
		case 'r':
			b.WriteByte('\r')
			i++
		case 't':
			b.WriteByte('\t')
			i++
		case 'f':
			b.WriteByte('\f')
			i++
		case 'u':
			if i+5 <= len(s) {
				if n, err := strconv.ParseUint(s[i+1:i+5], 16, 16); err == nil {
					r := rune(n)
					i += 5
					// Combine UTF-16 surrogate pairs if they are present.
					if r >= 0xD800 && r <= 0xDBFF && i+5 < len(s) && s[i] == '\\' && s[i+1] == 'u' {
						if n2, err2 := strconv.ParseUint(s[i+2:i+6], 16, 16); err2 == nil {
							if decoded := utf16.DecodeRune(r, rune(n2)); decoded != utf8.RuneError {
								b.WriteRune(decoded)
								i += 6
								continue
							}
						}
					}
					b.WriteRune(r)
					continue
				}
			}
			b.WriteByte('u')
			i++
		default:
			b.WriteByte(s[i])
			i++
		}
	}
	return b.String()
}
