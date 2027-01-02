package mc

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServerConfigUpdateAndReset(t *testing.T) {
	root := t.TempDir()
	dir := writeTestServer(t, root, "survival", "paper", "1.21.4")
	if err := os.WriteFile(filepath.Join(dir, "server.properties"), []byte("# keep this comment\nserver-port=25565\nlevel-name=my-world\ndifficulty=hard\nmotd=Old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveSettings(dir, Settings{Name: "Survival", Type: "paper", Version: "1.21.4", Jar: "server.jar", MemoryMB: 2048}); err != nil {
		t.Fatal(err)
	}
	m := NewManager(root, filepath.Join(t.TempDir(), "missing-java"))

	cfg, icon, err := m.ServerConfig("survival")
	if err != nil {
		t.Fatalf("ServerConfig: %v", err)
	}
	if icon != nil || cfg.Name != "Survival" || cfg.Motd != "Old" || cfg.Difficulty != "hard" {
		t.Fatalf("unexpected initial config: %+v icon=%v", cfg, icon)
	}
	if cfg.Gamemode != "survival" || cfg.MaxPlayers != 20 || cfg.ViewDistance != 10 || !cfg.PvP ||
		cfg.Whitelist || !cfg.OnlineMode || cfg.AllowFlight || cfg.MemoryMB != 2048 || cfg.Port != 25565 {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	name := "  New Name  "
	motd := "Hello \u2603\nSecond line\n\n"
	difficulty := "normal"
	gamemode := "creative"
	maxPlayers := int32(42)
	viewDistance := int32(16)
	pvp := false
	whitelist := true
	onlineMode := false
	allowFlight := true
	memoryMB := int32(4096)
	port := int32(25570)
	updated, err := m.UpdateConfig("survival", ConfigUpdate{
		Name: &name, Motd: &motd, Difficulty: &difficulty, Gamemode: &gamemode,
		MaxPlayers: &maxPlayers, ViewDistance: &viewDistance, PvP: &pvp,
		Whitelist: &whitelist, OnlineMode: &onlineMode, AllowFlight: &allowFlight,
		MemoryMB: &memoryMB, Port: &port,
	})
	if err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if updated.Name != "New Name" || updated.Motd != "Hello \u2603\nSecond line" ||
		updated.Difficulty != "normal" || updated.Gamemode != "creative" ||
		updated.MaxPlayers != 42 || updated.ViewDistance != 16 || updated.PvP ||
		!updated.Whitelist || updated.OnlineMode || !updated.AllowFlight ||
		updated.MemoryMB != 4096 || updated.Port != 25570 {
		t.Fatalf("unexpected updated config: %+v", updated)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "server.properties"))
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	for _, want := range []string{"# keep this comment", "level-name=my-world", "server-port=25570", "query.port=25570", `motd=Hello \u2603\nSecond line`} {
		if !strings.Contains(content, want) {
			t.Fatalf("server.properties missing %q:\n%s", want, content)
		}
	}
	settings := loadSettings(dir, "survival")
	if settings.Name != "New Name" || settings.MemoryMB != 4096 {
		t.Fatalf("tinker.json not updated: %+v", settings)
	}

	reset, err := m.ResetConfig("survival")
	if err != nil {
		t.Fatalf("ResetConfig: %v", err)
	}
	if reset.Name != "New Name" || reset.Motd != "New Name" || reset.Difficulty != "easy" ||
		reset.Gamemode != "survival" || reset.MaxPlayers != 20 || reset.ViewDistance != 10 ||
		!reset.PvP || reset.Whitelist || !reset.OnlineMode || reset.AllowFlight ||
		reset.MemoryMB != 4096 || reset.Port != 25570 {
		t.Fatalf("unexpected reset config: %+v", reset)
	}
	raw, err = os.ReadFile(filepath.Join(dir, "server.properties"))
	if err != nil {
		t.Fatal(err)
	}
	content = string(raw)
	for _, want := range []string{"# keep this comment", "level-name=my-world", "server-port=25570", "difficulty=easy", "motd=New Name"} {
		if !strings.Contains(content, want) {
			t.Fatalf("reset server.properties missing %q:\n%s", want, content)
		}
	}

	badDifficulty := "impossible"
	if _, err := m.UpdateConfig("survival", ConfigUpdate{Difficulty: &badDifficulty}); !errors.Is(err, ErrBadConfig) {
		t.Fatalf("bad difficulty error = %v", err)
	}
	badPlayers := int32(0)
	if _, err := m.UpdateConfig("survival", ConfigUpdate{MaxPlayers: &badPlayers}); !errors.Is(err, ErrBadConfig) {
		t.Fatalf("bad max players error = %v", err)
	}
	badMemory := int32(128)
	if _, err := m.UpdateConfig("survival", ConfigUpdate{MemoryMB: &badMemory}); !errors.Is(err, ErrBadMemory) {
		t.Fatalf("bad memory error = %v", err)
	}

	// Another server can't steal a port that's already in use.
	otherDir := writeTestServer(t, root, "other", "vanilla", "1.21.4")
	if err := os.WriteFile(filepath.Join(otherDir, "server.properties"), []byte("server-port=25571\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.UpdateConfig("other", ConfigUpdate{Port: &port}); !errors.Is(err, ErrBadPort) {
		t.Fatalf("duplicate port error = %v", err)
	}
}

func TestServerIconLifecycle(t *testing.T) {
	root := t.TempDir()
	writeTestServer(t, root, "survival", "fabric", "1.21.1")
	m := NewManager(root, "")

	img := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	img.Set(0, 0, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := m.SetIcon("survival", buf.Bytes()); err != nil {
		t.Fatalf("SetIcon: %v", err)
	}
	cfg, icon, err := m.ServerConfig("survival")
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.HasIcon || !bytes.Equal(icon, buf.Bytes()) {
		t.Fatalf("icon not returned: hasIcon=%v len=%d", cfg.HasIcon, len(icon))
	}

	small := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	var smallBuf bytes.Buffer
	if err := png.Encode(&smallBuf, small); err != nil {
		t.Fatal(err)
	}
	if err := m.SetIcon("survival", smallBuf.Bytes()); !errors.Is(err, ErrBadConfig) {
		t.Fatalf("wrong-size icon error = %v", err)
	}
	if err := m.SetIcon("survival", []byte("not png")); !errors.Is(err, ErrBadConfig) {
		t.Fatalf("invalid icon error = %v", err)
	}

	if err := m.DeleteIcon("survival"); err != nil {
		t.Fatalf("DeleteIcon: %v", err)
	}
	if err := m.DeleteIcon("survival"); err != nil {
		t.Fatalf("second DeleteIcon: %v", err)
	}
	cfg, icon, err = m.ServerConfig("survival")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HasIcon || len(icon) != 0 {
		t.Fatalf("icon should be gone: hasIcon=%v len=%d", cfg.HasIcon, len(icon))
	}
}

func TestDeleteServerRemovesOnlyServerFolder(t *testing.T) {
	root := t.TempDir()
	dir := writeTestServer(t, root, "survival", "vanilla", "1.21.4")
	if err := os.WriteFile(filepath.Join(dir, "world.marker"), []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManager(root, "")
	if err := m.DeleteServer("survival"); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("server folder still exists: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("servers root should remain: %v", err)
	}
	if _, err := m.Info("survival"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Info after delete = %v", err)
	}
}

func TestChangeSoftwareDownloadsNewServerJar(t *testing.T) {
	jarData := []byte("new paper jar")
	sum := sha1.Sum(jarData)
	var requests []string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		switch r.URL.Path {
		case "/mc/game/version_manifest_v2.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"latest": map[string]string{"release": "1.21.4"},
				"versions": []map[string]string{{
					"id": "1.21.4", "url": "https://piston-meta.mojang.com/v1/packages/1.21.4.json",
				}},
			})
		case "/v1/packages/1.21.4.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"downloads": map[string]any{
					"server": map[string]string{
						"url": "https://piston-data.mojang.com/server.jar", "sha1": hex.EncodeToString(sum[:]),
					},
				},
			})
		case "/server.jar":
			_, _ = w.Write(jarData)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()
	oldClient := httpClient
	httpClient = &http.Client{Timeout: 5 * time.Second, Transport: rewriteModrinthHost{baseURL: mock.URL}}
	t.Cleanup(func() { httpClient = oldClient })

	root := t.TempDir()
	dir := writeTestServer(t, root, "survival", "fabric", "1.21.1")
	if err := os.WriteFile(filepath.Join(dir, "server.jar"), []byte("old jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewManager(root, "")
	info, err := m.ChangeSoftware(context.Background(), "survival", "vanilla", "1.21.4")
	if err != nil {
		t.Fatalf("ChangeSoftware: %v", err)
	}
	if info.Type != "vanilla" || info.Version != "1.21.4" || info.Jar != "server.jar" {
		t.Fatalf("unexpected changed info: %+v", info)
	}
	data, err := os.ReadFile(filepath.Join(dir, "server.jar"))
	if err != nil || !bytes.Equal(data, jarData) {
		t.Fatalf("server.jar = %q err=%v", data, err)
	}
	if len(requests) == 0 {
		t.Fatal("expected download requests")
	}
}
