package main

import (
	"fmt"
	"log"
)

func runPaths() {
	info, err := currentPathInfo()
	if err != nil {
		log.Fatalf("paths: %v", err)
	}

	fmt.Printf("config dir   %s\n", info.ConfigDir)
	fmt.Printf("config env   %s\n", info.ConfigEnv)
	fmt.Printf("state dir    %s\n", info.StateDir)
	fmt.Printf("store db     %s\n", info.StoreDB)
	fmt.Printf("grouping log %s\n", info.GroupingLog)
}
