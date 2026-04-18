package main

import (
	"fmt"
	"log"
)

func runDiscover() {
	agents := discoverAll()
	if len(agents) == 0 {
		fmt.Println("no agents found")
		return
	}

	db, err := openStore()
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer db.Close()

	registerDiscovered(db, agents)

	for _, a := range agents {
		title := a.Title
		if len(title) > 50 {
			title = title[:50] + "..."
		}
		fmt.Printf("%-8s pid=%-6d cwd=%s\n", a.Provider, a.PID, a.CWD)
		if title != "" {
			fmt.Printf("         title=%s\n", title)
		}
		if a.TranscriptPath != "" {
			fmt.Printf("         transcript=%s\n", a.TranscriptPath)
		}
		fmt.Println()
	}
	fmt.Printf("registered %d agents\n", len(agents))
}
