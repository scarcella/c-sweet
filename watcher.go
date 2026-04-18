package main

import (
	"path/filepath"
	"strings"
	"sync"

	"github.com/fsnotify/fsnotify"
)

var ignoreDirs = map[string]bool{
	".git":         true,
	".csweet":      true,
	"node_modules": true,
	"vendor":       true,
	"__pycache__":  true,
	".next":        true,
	"dist":         true,
	"build":        true,
	"target":       true,
}

// Watcher tracks file changes in a workspace directory.
type Watcher struct {
	fsw   *fsnotify.Watcher
	mu    sync.Mutex
	files map[string]bool
}

func startWatcher(dir string) *Watcher {
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil
	}

	w := &Watcher{
		fsw:   fsw,
		files: make(map[string]bool),
	}

	// add the root dir
	fsw.Add(dir)

	// walk and add subdirs (non-recursive fsnotify needs this)
	entries, _ := filepath.Glob(filepath.Join(dir, "*"))
	for _, e := range entries {
		base := filepath.Base(e)
		if ignoreDirs[base] || strings.HasPrefix(base, ".") {
			continue
		}
		fsw.Add(e)
	}

	go w.loop()
	return w
}

func (w *Watcher) loop() {
	for {
		select {
		case event, ok := <-w.fsw.Events:
			if !ok {
				return
			}
			if shouldIgnore(event.Name) {
				continue
			}
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
				w.mu.Lock()
				w.files[event.Name] = true
				w.mu.Unlock()
			}
		case _, ok := <-w.fsw.Errors:
			if !ok {
				return
			}
		}
	}
}

func shouldIgnore(path string) bool {
	parts := strings.Split(path, string(filepath.Separator))
	for _, p := range parts {
		if ignoreDirs[p] {
			return true
		}
	}
	return false
}

// ChangedFiles returns the set of changed files and keeps accumulating.
func (w *Watcher) ChangedFiles() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	files := make([]string, 0, len(w.files))
	for f := range w.files {
		files = append(files, f)
	}
	return files
}

// Reset clears the changed file set.
func (w *Watcher) Reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.files = make(map[string]bool)
}

func (w *Watcher) Close() {
	w.fsw.Close()
}
