package main

import (
	"database/sql"
	"fmt"
	"syscall"
)

// cleanStaleAgents checks unfinished agents and updates their state:
// - discovered process dead → done
// - managed process dead → errored
// - process alive but idle → idle
func cleanStaleAgents(db *sql.DB) {
	agents, err := listAgents(db)
	if err != nil {
		return
	}

	for _, a := range agents {
		if a.EndedAt != nil {
			continue
		}

		if !processAlive(a.PID) {
			if a.Source != "managed" {
				updateAgentSummary(db, a.ID, "done",
					fmt.Sprintf("session ended (pid %d)", a.PID),
					fmt.Sprintf("%s session is no longer running.", a.Source),
					"", "")
				updateAgentEnded(db, a.ID, "done")
				continue
			}

			updateAgentSummary(db, a.ID, "errored",
				fmt.Sprintf("process lost (pid %d)", a.PID),
				"Agent process is no longer running.",
				"", "")
			updateAgentEnded(db, a.ID, "errored")
		}
		// if process is alive, leave its state alone —
		// the inference loop will update it based on transcript activity
	}
}

func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil
}
