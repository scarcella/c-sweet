package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"text/tabwriter"
)

func runStatus(args []string) {
	jsonOutput := false
	for _, a := range args {
		if a == "--json" {
			jsonOutput = true
		}
	}

	db, err := openStore()
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer db.Close()

	cleanStaleAgents(db)

	agents, err := listAgents(db)
	if err != nil {
		log.Fatalf("list: %v", err)
	}

	if jsonOutput {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(agents)
		return
	}

	if len(agents) == 0 {
		fmt.Println("no agents")
		return
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSTATE\tTASK\tSUMMARY\tUPDATED")
	for _, a := range agents {
		task := a.Task
		if task == "" {
			task = "—"
		}
		summary := a.Summary
		if summary == "" {
			summary = "—"
		}
		if len(summary) > 80 {
			summary = summary[:77] + "..."
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
			a.Name, a.State, task, summary, timeAgo(a.UpdatedAt))
	}
	w.Flush()
}
