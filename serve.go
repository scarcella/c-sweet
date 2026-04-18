package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
)

// runServe runs discovery + tailing + inference without the TUI.
// Useful for headless mode or testing.
func runServe() {
	db, err := openStore()
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer db.Close()

	cleanStaleAgents(db)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go runDiscoveryLoop(ctx, db)

	fmt.Fprintln(os.Stderr, "[csweet] serving — discovery + inference running")
	fmt.Fprintln(os.Stderr, "[csweet] use 'csweet status' in another terminal to see results")

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	cancel()
}
