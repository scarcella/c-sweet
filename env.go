package main

import (
	"bufio"
	"os"
	"strings"
)

func loadDefaultEnv() {
	loadEnv(".env")

	configEnv, err := configEnvPath()
	if err != nil {
		return
	}
	loadEnv(configEnv)
}

// loadEnv reads a .env file and sets any variables not already in the environment.
func loadEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return // missing .env is fine
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		// don't overwrite existing env vars
		if os.Getenv(k) == "" {
			os.Setenv(k, v)
		}
	}
}
