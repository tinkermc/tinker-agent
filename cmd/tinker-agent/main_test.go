package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.env")
	if err := os.WriteFile(path, []byte("\uFEFF# settings\n TINKER_PORT = 7123 \nTINKER_LABEL=\"My Server\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := loadConfig(path); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("TINKER_PORT"); got != "7123" {
		t.Fatalf("TINKER_PORT = %q", got)
	}
	if got := os.Getenv("TINKER_LABEL"); got != "My Server" {
		t.Fatalf("TINKER_LABEL = %q", got)
	}
}

func TestLoadConfigReportsBadLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.env")
	if err := os.WriteFile(path, []byte("TINKER_PORT=7122\nbad line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := loadConfig(path); err == nil {
		t.Fatal("expected malformed config error")
	}
}
