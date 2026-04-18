package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadCodexSessionMeta(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "rollout.jsonl")
	content := "" +
		"{\"type\":\"ignored\"}\n" +
		"{\"type\":\"session_meta\",\"payload\":{\"id\":\"codex-session\",\"cwd\":\"/tmp/project\"}}\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write transcript: %v", err)
	}

	meta, err := readCodexSessionMeta(path)
	if err != nil {
		t.Fatalf("readCodexSessionMeta: %v", err)
	}
	if meta.SessionID != "codex-session" {
		t.Fatalf("SessionID = %q, want %q", meta.SessionID, "codex-session")
	}
	if meta.CWD != "/tmp/project" {
		t.Fatalf("CWD = %q, want %q", meta.CWD, "/tmp/project")
	}
}

func TestIndexClaudeTranscriptsPrefersNewestAndSkipsSubagents(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	oldPath := filepath.Join(dir, "project-a", "session-1.jsonl")
	newPath := filepath.Join(dir, "project-b", "session-1.jsonl")
	ignoredPath := filepath.Join(dir, "project-b", "subagents", "session-2.jsonl")

	for _, path := range []string{oldPath, newPath, ignoredPath} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", path, err)
		}
		if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}

	oldTime := time.Now().Add(-2 * time.Hour)
	newTime := time.Now().Add(-1 * time.Hour)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatalf("chtimes oldPath: %v", err)
	}
	if err := os.Chtimes(newPath, newTime, newTime); err != nil {
		t.Fatalf("chtimes newPath: %v", err)
	}

	index := indexClaudeTranscripts(dir)
	if got := index["session-1"]; got != newPath {
		t.Fatalf("session-1 path = %q, want %q", got, newPath)
	}
	if _, ok := index["session-2"]; ok {
		t.Fatalf("session-2 should be skipped from subagents")
	}
}

func TestRegisterDiscoveredAssignsStableFallbackIDs(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	tmp := t.TempDir()
	if err := os.Chdir(tmp); err != nil {
		t.Fatalf("chdir tempdir: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(wd)
	})
	t.Setenv("CSWEET_STATE_HOME", filepath.Join(tmp, "state"))
	t.Setenv("CSWEET_CONFIG_HOME", filepath.Join(tmp, "config"))

	db, err := openStore()
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer db.Close()

	agents := []DiscoveredAgent{
		{
			PID:            101,
			Provider:       "codex",
			CWD:            "/tmp/project-a",
			TranscriptPath: "/tmp/rollout-a.jsonl",
		},
		{
			PID:            102,
			Provider:       "codex",
			CWD:            "/tmp/project-b",
			TranscriptPath: "/tmp/rollout-b.jsonl",
		},
	}

	registerDiscovered(db, agents)
	registerDiscovered(db, agents)

	stored, err := listAgents(db)
	if err != nil {
		t.Fatalf("listAgents: %v", err)
	}
	if len(stored) != 2 {
		t.Fatalf("stored agent count = %d, want 2", len(stored))
	}
	if stored[0].ID == "" || stored[1].ID == "" {
		t.Fatalf("fallback IDs must be non-empty: %+v", stored)
	}
	if stored[0].ID == stored[1].ID {
		t.Fatalf("fallback IDs must be distinct: %+v", stored)
	}
}
