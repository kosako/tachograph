// Package agentpath resolves on-disk homes for agent CLIs.
package agentpath

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// ClaudeRoot resolves the Claude Code config root.
func ClaudeRoot(root string) (string, bool) {
	if root != "" {
		return root, true
	}
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d, true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(home, ".claude"), true
}

// CodexRoot resolves the Codex config root.
func CodexRoot(root string) (string, bool) {
	if root != "" {
		return root, true
	}
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d, true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	return filepath.Join(home, ".codex"), true
}

// Absent reports whether there is nothing at path, for a caller told that it
// doesn't exist. A link that leads nowhere, at path or above it, reads the same
// way — a config directory on a disk that isn't mounted, say — and so does a
// file above it on Windows. What belongs there isn't known, so it is not absent
// (#609).
func Absent(path string) bool {
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	for dir := filepath.Dir(path); dir != path; path, dir = dir, filepath.Dir(dir) {
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		info, err := os.Stat(dir)
		return err == nil && info.IsDir()
	}
	return true
}
