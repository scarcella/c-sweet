package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanStaleAgentsMarksDiscoveredSessionDone(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CSWEET_STATE_HOME", filepath.Join(tmp, "state"))
	t.Setenv("CSWEET_CONFIG_HOME", filepath.Join(tmp, "config"))

	db, err := openStore()
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer db.Close()

	agent := &Agent{
		ID:      "claude:dead-session",
		Name:    "claude/project",
		Command: "claude",
		Source:  "claude",
		CWD:     "/tmp/project",
		PID:     999999,
		State:   "active",
	}
	if err := insertAgent(db, agent); err != nil {
		t.Fatalf("insertAgent: %v", err)
	}
	if err := insertEvent(db, agent.ID, "transcript_path", "/tmp/transcript.jsonl"); err != nil {
		t.Fatalf("insertEvent: %v", err)
	}

	cleanStaleAgents(db)

	got, err := getAgent(db, agent.ID)
	if err != nil {
		t.Fatalf("getAgent: %v", err)
	}
	if got.State != "done" {
		t.Fatalf("state = %q, want done", got.State)
	}
	if got.EndedAt == nil {
		t.Fatalf("ended_at should be set")
	}
	if !strings.Contains(strings.ToLower(got.Summary), "session ended") {
		t.Fatalf("summary = %q, want session ended", got.Summary)
	}
}

func TestCleanStaleAgentsMarksManagedSessionErrored(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("CSWEET_STATE_HOME", filepath.Join(tmp, "state"))
	t.Setenv("CSWEET_CONFIG_HOME", filepath.Join(tmp, "config"))

	db, err := openStore()
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer db.Close()

	agent := &Agent{
		ID:      "managed-dead-session",
		Name:    "worker",
		Command: "npm test",
		Source:  "managed",
		CWD:     "/tmp/project",
		PID:     999998,
		State:   "active",
	}
	if err := insertAgent(db, agent); err != nil {
		t.Fatalf("insertAgent: %v", err)
	}

	cleanStaleAgents(db)

	got, err := getAgent(db, agent.ID)
	if err != nil {
		t.Fatalf("getAgent: %v", err)
	}
	if got.State != "errored" {
		t.Fatalf("state = %q, want errored", got.State)
	}
	if got.EndedAt == nil {
		t.Fatalf("ended_at should be set")
	}
	if !strings.Contains(strings.ToLower(got.Summary), "process lost") {
		t.Fatalf("summary = %q, want process lost", got.Summary)
	}
}
