package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

const appDirName = "csweet"

type pathInfo struct {
	ConfigDir   string
	ConfigEnv   string
	StateDir    string
	StoreDB     string
	GroupingLog string
}

func currentPathInfo() (pathInfo, error) {
	configDir, err := configDirPath()
	if err != nil {
		return pathInfo{}, err
	}
	configEnv, err := configEnvPath()
	if err != nil {
		return pathInfo{}, err
	}
	stateDir, err := stateDirPath()
	if err != nil {
		return pathInfo{}, err
	}
	storeDB, err := storePath()
	if err != nil {
		return pathInfo{}, err
	}
	groupingLog, err := groupingLogPath()
	if err != nil {
		return pathInfo{}, err
	}
	return pathInfo{
		ConfigDir:   configDir,
		ConfigEnv:   configEnv,
		StateDir:    stateDir,
		StoreDB:     storeDB,
		GroupingLog: groupingLog,
	}, nil
}

func configDirPath() (string, error) {
	if dir := os.Getenv("CSWEET_CONFIG_HOME"); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve config dir: %w", err)
	}
	return filepath.Join(base, appDirName), nil
}

func configEnvPath() (string, error) {
	dir, err := configDirPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.env"), nil
}

func stateDirPath() (string, error) {
	if dir := os.Getenv("CSWEET_STATE_HOME"); dir != "" {
		return dir, nil
	}

	if runtime.GOOS == "darwin" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("resolve state dir: %w", err)
		}
		return filepath.Join(base, appDirName), nil
	}

	if base := os.Getenv("XDG_STATE_HOME"); base != "" {
		return filepath.Join(base, appDirName), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve state dir: %w", err)
	}
	return filepath.Join(home, ".local", "state", appDirName), nil
}

func storePath() (string, error) {
	dir, err := stateDirPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "csweet.db"), nil
}

func groupingLogPath() (string, error) {
	dir, err := stateDirPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "grouping.log"), nil
}

func ensureParentDir(path string) error {
	return os.MkdirAll(filepath.Dir(path), 0o755)
}
