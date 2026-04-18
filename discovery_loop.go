package main

import (
	"context"
	"database/sql"
	"time"
)

type trackedSession struct {
	agentID string
	cancel  context.CancelFunc
}

// runDiscoveryLoop periodically scans for new agent processes,
// registers them, and starts tailing their transcripts.
func runDiscoveryLoop(ctx context.Context, db *sql.DB) {
	tracked := make(map[int]trackedSession)

	for {
		select {
		case <-ctx.Done():
			for _, session := range tracked {
				if session.cancel != nil {
					session.cancel()
				}
			}
			return
		default:
		}

		agents := discoverAll()
		registerDiscovered(db, agents)

		for _, a := range agents {
			session := tracked[a.PID]
			session.agentID = a.SessionID
			tracked[a.PID] = session

			if session.cancel != nil || a.TranscriptPath == "" {
				continue
			}
			// look up the registered agent to get its name
			registered, err := getAgent(db, a.SessionID)
			name := a.Provider
			task := ""
			if err == nil && registered != nil {
				name = registered.Name
				task = registered.Task
			}

			tailCtx, tailCancel := context.WithCancel(ctx)
			tracked[a.PID] = trackedSession{
				agentID: a.SessionID,
				cancel:  tailCancel,
			}

			buf := NewRingBuf(64 * 1024)
			go tailTranscript(tailCtx, a.TranscriptPath, buf)
			go runInferenceLoop(tailCtx, db, a.SessionID, name, task, a.CWD, buf, nil)
		}

		// stop tracking for dead processes and mark their session finished.
		for pid, session := range tracked {
			if !processAlive(pid) {
				if session.cancel != nil {
					session.cancel()
				}
				delete(tracked, pid)
				updateAgentEnded(db, session.agentID, "done")
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}
