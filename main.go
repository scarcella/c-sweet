package main

import (
	"fmt"
	"os"
)

func main() {
	loadDefaultEnv()

	if len(os.Args) < 2 {
		runDashboard()
		return
	}

	switch os.Args[1] {
	case "launch":
		runLaunch(os.Args[2:])
	case "status":
		runStatus(os.Args[2:])
	case "discover":
		runDiscover()
	case "paths":
		runPaths()
	case "serve":
		runServe()
	case "help", "-h", "--help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, `csweet — agent management dashboard

Usage:
  csweet                              open the TUI dashboard
  csweet serve                        run discovery + inference without the TUI
  csweet launch [flags] <command...>  launch an agent
  csweet status                       print agent table to stdout
  csweet discover                     scan for running agents (debug)
  csweet paths                        print config and state paths

Launch flags:
  --task  TASK   tag agent with a task identifier
  --name  NAME   give the agent a human-friendly name

Environment:
  OPENROUTER_API_KEY   required for LLM inference
  CSWEET_CONFIG_HOME   override config directory
  CSWEET_STATE_HOME    override state directory
`)
}
