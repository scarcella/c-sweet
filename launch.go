package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func genID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return fmt.Sprintf("%x", b)
}

func runLaunch(args []string) {
	var task, name string
	var cmdArgs []string

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--task":
			if i+1 < len(args) {
				i++
				task = args[i]
			}
		case "--name":
			if i+1 < len(args) {
				i++
				name = args[i]
			}
		default:
			cmdArgs = args[i:]
			i = len(args)
		}
	}

	if len(cmdArgs) == 0 {
		fmt.Fprintln(os.Stderr, "usage: csweet launch [--task TASK] [--name NAME] <command...>")
		os.Exit(1)
	}

	if name == "" {
		name = generateName()
	}

	id := genID()
	cwd, _ := os.Getwd()

	db, err := openStore()
	if err != nil {
		log.Fatalf("store: %v", err)
	}
	defer db.Close()

	agent := &Agent{
		ID:      id,
		Name:    name,
		Task:    task,
		Command: strings.Join(cmdArgs, " "),
		Source:  "managed",
		CWD:     cwd,
		PID:     os.Getpid(),
		State:   "starting",
	}

	if err := insertAgent(db, agent); err != nil {
		log.Fatalf("insert agent: %v", err)
	}

	ringBuf := NewRingBuf(64 * 1024) // 64KB

	// heartbeat: update every 10s so TUI/status can detect stale agents
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				updateAgentHeartbeat(db, id)
			}
		}
	}()

	// update state to active
	updateAgentState(db, id, "active")

	// start workspace watcher
	watcher := startWatcher(cwd)
	if watcher != nil {
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-time.After(5 * time.Second):
					files := watcher.ChangedFiles()
					if len(files) > 0 {
						updateAgentFiles(db, id, files)
					}
				}
			}
		}()
		defer watcher.Close()
	}

	// start inference loop
	go runInferenceLoop(ctx, db, id, name, task, cwd, ringBuf, watcher)

	// handle signals — forward to child via PTY
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		cancel()
	}()

	// run the agent in a PTY
	fmt.Fprintf(os.Stderr, "\033[2m[csweet] %s — %s\033[0m\n", name, strings.Join(cmdArgs, " "))

	exitCode, err := StartPTY(cmdArgs, ringBuf)

	cancel() // stop heartbeat + inference

	if err != nil {
		updateAgentEnded(db, id, "errored")
		log.Fatalf("pty: %v", err)
	}

	if exitCode == 0 {
		updateAgentEnded(db, id, "done")
	} else {
		updateAgentEnded(db, id, "errored")
	}
}
