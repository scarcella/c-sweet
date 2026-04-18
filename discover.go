package main

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DiscoveredAgent represents an agent found via process scanning.
type DiscoveredAgent struct {
	PID            int
	Provider       string // "claude" or "codex"
	CWD            string
	TranscriptPath string
	Title          string
	Model          string
	SessionID      string
	StartedAt      time.Time
}

// discoverAll finds running Claude Code and Codex agents on the machine.
func discoverAll() []DiscoveredAgent {
	var agents []DiscoveredAgent
	agents = append(agents, discoverCodex()...)
	agents = append(agents, discoverClaude()...)
	return agents
}

// discoverCodex finds running Codex sessions by querying state_5.sqlite
// and matching to live processes via lsof.
func discoverCodex() []DiscoveredAgent {
	// find codex native binary PIDs (not the node wrapper)
	pids := findPIDs("codex/codex")
	if len(pids) == 0 {
		return nil
	}

	// map PID -> transcript path via lsof
	pidTranscripts := make(map[int]string)
	for _, pid := range pids {
		transcript := lsofFindFile(pid, "rollout", ".jsonl")
		if transcript != "" {
			pidTranscripts[pid] = transcript
		}
	}

	// query codex state DB for metadata
	home, _ := os.UserHomeDir()
	stateDB := filepath.Join(home, ".codex", "state_5.sqlite")
	db, err := sql.Open("sqlite", stateDB+"?mode=ro")
	if err != nil {
		return nil
	}
	defer db.Close()

	rows, err := db.Query(`SELECT id, COALESCE(title,''), cwd, COALESCE(model,''), COALESCE(rollout_path,'') FROM threads ORDER BY rowid DESC LIMIT 50`)
	if err != nil {
		return nil
	}
	defer rows.Close()

	type codexThread struct {
		id, title, cwd, model, rolloutPath string
	}
	var threads []codexThread
	for rows.Next() {
		var t codexThread
		rows.Scan(&t.id, &t.title, &t.cwd, &t.model, &t.rolloutPath)
		threads = append(threads, t)
	}

	// match PIDs to threads by rollout path
	var agents []DiscoveredAgent
	for _, pid := range pids {
		transcript := pidTranscripts[pid]
		a := DiscoveredAgent{
			PID:            pid,
			Provider:       "codex",
			TranscriptPath: transcript,
		}
		for _, t := range threads {
			if transcript != "" && rolloutPathMatches(transcript, t.rolloutPath) {
				a.CWD = t.cwd
				a.Title = t.title
				a.Model = t.model
				a.SessionID = t.id
				break
			}
		}
		if transcript != "" {
			meta, err := readCodexSessionMeta(transcript)
			if err == nil {
				if a.SessionID == "" {
					a.SessionID = meta.SessionID
				}
				if a.CWD == "" {
					a.CWD = meta.CWD
				}
			}
		}
		if a.CWD == "" {
			// fallback: get CWD from lsof
			a.CWD = lsofCWD(pid)
		}
		a.SessionID = ensureDiscoveredSessionID(a.Provider, a.SessionID, pid, transcript)
		// parse start time from filename (rollout-2026-04-14T13-51-56-...)
		a.StartedAt = parseRolloutTime(transcript)
		agents = append(agents, a)
	}
	return agents
}

// discoverClaude finds running Claude Code sessions from durable session metadata.
func discoverClaude() []DiscoveredAgent {
	home, _ := os.UserHomeDir()
	sessionsDir := filepath.Join(home, ".claude", "sessions")
	projectsDir := filepath.Join(home, ".claude", "projects")
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		return nil
	}

	transcripts := indexClaudeTranscripts(projectsDir)
	var agents []DiscoveredAgent
	seen := make(map[string]bool)

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		meta, err := readClaudeSessionMeta(filepath.Join(sessionsDir, entry.Name()))
		if err != nil || meta.PID <= 0 {
			continue
		}
		if !processAlive(meta.PID) {
			continue
		}
		if !looksLikeClaudeProcess(getProcessCmdline(meta.PID)) {
			continue
		}
		transcriptPath := transcripts[meta.SessionID]
		sessionID := ensureDiscoveredSessionID("claude", meta.SessionID, meta.PID, transcriptPath)
		if seen[sessionID] {
			continue
		}
		seen[sessionID] = true

		cwd := meta.CWD
		if cwd == "" {
			cwd = lsofCWD(meta.PID)
		}
		agents = append(agents, DiscoveredAgent{
			PID:            meta.PID,
			Provider:       "claude",
			CWD:            cwd,
			TranscriptPath: transcriptPath,
			Title:          readClaudeTitle(transcriptPath),
			Model:          "claude",
			SessionID:      sessionID,
			StartedAt:      timeFromUnixMillis(meta.StartedAt),
		})
	}

	return agents
}

// registerDiscovered adds discovered agents to the store, skipping duplicates.
func registerDiscovered(db *sql.DB, agents []DiscoveredAgent) {
	for _, a := range agents {
		a.SessionID = ensureDiscoveredSessionID(a.Provider, a.SessionID, a.PID, a.TranscriptPath)

		now := time.Now().UTC().Format(time.RFC3339)

		// Prefer stable session identity, then fall back to the current PID.
		res, err := db.Exec(`
			UPDATE agents
			SET pid=?, cwd=?, source=?, heartbeat_at=?, updated_at=?
			WHERE id=? AND ended_at IS NULL`,
			a.PID, a.CWD, a.Provider, now, now, a.SessionID,
		)
		if err == nil {
			if rows, rowsErr := res.RowsAffected(); rowsErr == nil && rows > 0 {
				continue
			}
		}

		res, err = db.Exec(`
			UPDATE agents
			SET source=?, heartbeat_at=?, updated_at=?
			WHERE pid=? AND ended_at IS NULL`,
			a.Provider, now, now, a.PID,
		)
		if err == nil {
			if rows, rowsErr := res.RowsAffected(); rowsErr == nil && rows > 0 {
				continue
			}
		}

		// use the project directory as the name, not a random animal
		dirName := filepath.Base(a.CWD)
		if dirName == "" || dirName == "." || dirName == "/" {
			dirName = generateName()
		}

		title := a.Title
		if len(title) > 50 {
			title = title[:50]
		}

		agent := &Agent{
			ID:        a.SessionID,
			Name:      fmt.Sprintf("%s/%s", a.Provider, dirName),
			Task:      title,
			Command:   a.Provider,
			Source:    a.Provider,
			CWD:       a.CWD,
			PID:       a.PID,
			State:     "active",
			StartedAt: a.StartedAt,
		}
		insertAgent(db, agent)

		// store the transcript path as an event for the tailer
		insertEvent(db, agent.ID, "transcript_path", a.TranscriptPath)
	}
}

// --- helpers ---

func findPIDs(pattern string) []int {
	out, err := exec.Command("pgrep", "-f", pattern).Output()
	if err != nil {
		return nil
	}
	var pids []int
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if pid, err := strconv.Atoi(strings.TrimSpace(line)); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func lsofFindFile(pid int, contains, suffix string) string {
	out, err := exec.Command("lsof", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, contains) && strings.Contains(line, suffix) {
			fields := strings.Fields(line)
			if len(fields) > 0 {
				return fields[len(fields)-1]
			}
		}
	}
	return ""
}

func lsofCWD(pid int) string {
	out, err := exec.Command("lsof", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "n/") {
			return line[1:]
		}
	}
	return ""
}

func getProcessCmdline(pid int) string {
	out, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func looksLikeClaudeProcess(cmdline string) bool {
	if cmdline == "" {
		return false
	}
	if strings.Contains(cmdline, "/bin/zsh") || strings.Contains(cmdline, "csweet") {
		return false
	}
	return strings.HasPrefix(cmdline, "claude") || strings.Contains(cmdline, "/claude")
}

func ensureDiscoveredSessionID(provider, sessionID string, pid int, transcriptPath string) string {
	if sessionID != "" {
		return sessionID
	}
	if transcriptPath != "" {
		base := strings.TrimSuffix(filepath.Base(transcriptPath), filepath.Ext(transcriptPath))
		if base != "" {
			return fmt.Sprintf("%s:%s", provider, base)
		}
	}
	return fmt.Sprintf("%s:pid:%d", provider, pid)
}

func rolloutPathMatches(transcriptPath, rolloutPath string) bool {
	if transcriptPath == "" || rolloutPath == "" {
		return false
	}
	transcriptPath = filepath.Clean(transcriptPath)
	rolloutPath = filepath.Clean(rolloutPath)
	return transcriptPath == rolloutPath || strings.HasPrefix(transcriptPath, rolloutPath)
}

func parseRolloutTime(path string) time.Time {
	if path == "" {
		return time.Now()
	}
	base := filepath.Base(path)
	// rollout-2026-04-14T13-51-56-...
	if strings.HasPrefix(base, "rollout-") {
		ts := base[len("rollout-"):]
		if len(ts) >= 19 {
			ts = ts[:19]
			ts = strings.Replace(ts, "T", "T", 1)
			// convert 2026-04-14T13-51-56 to 2026-04-14T13:51:56
			parts := strings.SplitN(ts, "T", 2)
			if len(parts) == 2 {
				timePart := strings.ReplaceAll(parts[1], "-", ":")
				t, err := time.Parse("2006-01-02T15:04:05", parts[0]+"T"+timePart)
				if err == nil {
					return t
				}
			}
		}
	}
	return time.Now()
}

func timeFromUnixMillis(ms int64) time.Time {
	if ms <= 0 {
		return time.Now()
	}
	return time.Unix(0, ms*int64(time.Millisecond)).UTC()
}

type claudeSessionRecord struct {
	PID       int    `json:"pid"`
	SessionID string `json:"sessionId"`
	CWD       string `json:"cwd"`
	StartedAt int64  `json:"startedAt"`
}

func readClaudeSessionMeta(path string) (*claudeSessionRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var meta claudeSessionRecord
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func indexClaudeTranscripts(projectsDir string) map[string]string {
	type candidate struct {
		path    string
		modTime time.Time
	}

	index := make(map[string]candidate)
	filepath.Walk(projectsDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() && info.Name() == "subagents" {
			return filepath.SkipDir
		}
		if info.IsDir() || !strings.HasSuffix(path, ".jsonl") {
			return nil
		}

		sessionID := strings.TrimSuffix(filepath.Base(path), ".jsonl")
		current, ok := index[sessionID]
		if !ok || info.ModTime().After(current.modTime) {
			index[sessionID] = candidate{path: path, modTime: info.ModTime()}
		}
		return nil
	})

	paths := make(map[string]string, len(index))
	for sessionID, candidate := range index {
		paths[sessionID] = candidate.path
	}
	return paths
}

type codexSessionMeta struct {
	SessionID string
	CWD       string
}

func readCodexSessionMeta(path string) (*codexSessionMeta, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	for i := 0; i < 32 && scanner.Scan(); i++ {
		var entry struct {
			Type    string `json:"type"`
			Payload struct {
				ID  string `json:"id"`
				CWD string `json:"cwd"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &entry); err != nil {
			continue
		}
		if entry.Type == "session_meta" {
			return &codexSessionMeta{
				SessionID: entry.Payload.ID,
				CWD:       entry.Payload.CWD,
			}, nil
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("session_meta not found in %s", path)
}

func decodeCWD(encoded string) string {
	// Claude encodes CWD: /Users/Foo/bar -> -Users-Foo-bar
	// But directory names can contain dashes, so we can't just replace all.
	// Strategy: try each dash as a potential separator, check if the path exists.
	if !strings.HasPrefix(encoded, "-") {
		return encoded
	}
	encoded = encoded[1:] // strip leading dash
	return "/" + findValidPath(strings.Split(encoded, "-"), 0, "")
}

func findValidPath(parts []string, idx int, current string) string {
	if idx >= len(parts) {
		return current
	}
	// try consuming increasingly many parts as one path segment
	for end := idx + 1; end <= len(parts); end++ {
		segment := strings.Join(parts[idx:end], "-")
		var candidate string
		if current == "" {
			candidate = segment
		} else {
			candidate = current + "/" + segment
		}
		// if this is the last segment(s), return it
		if end == len(parts) {
			return candidate
		}
		// check if this prefix exists as a directory
		if info, err := os.Stat("/" + candidate); err == nil && info.IsDir() {
			result := findValidPath(parts, end, candidate)
			if result != "" {
				return result
			}
		}
	}
	// fallback: just join remaining with dashes as one segment
	segment := strings.Join(parts[idx:], "-")
	if current == "" {
		return segment
	}
	return current + "/" + segment
}

func readClaudeTitle(transcriptPath string) string {
	// read the last few lines to find the slug/title
	out, err := exec.Command("tail", "-1", transcriptPath).Output()
	if err != nil {
		return ""
	}
	var entry struct {
		Slug string `json:"slug"`
	}
	json.Unmarshal(out, &entry)
	if entry.Slug != "" {
		return entry.Slug
	}
	return ""
}
