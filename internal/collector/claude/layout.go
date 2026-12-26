package claude

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kosako/tachograph/internal/agentpath"
)

// Where Claude Code keeps its transcripts, an external contract owned by
// Claude Code: each session's main transcript is
// <root>/projects/<project>/<session>.jsonl, and the session's nested
// transcripts (subagents, workflows) sit under
// <root>/projects/<project>/<session>/ at any depth. Every reader of the
// layout (this collector's transcript route, internal/daily, internal/core,
// tacho doctor) goes through the functions here, so a change to it is made
// in one place (#446). Which transcripts a reader wants (the newest one, or
// all of them) and what a gap means stay the reader's call.

// ProjectsDir is the directory holding the project directories under the
// Claude config root.
func ProjectsDir(root string) string {
	return filepath.Join(root, "projects")
}

// SessionDir is the directory holding the nested transcripts of the session
// whose main transcript is at transcriptPath. It may not exist: a session
// without subagents or workflows has none.
func SessionDir(transcriptPath string) string {
	return strings.TrimSuffix(transcriptPath, ".jsonl")
}

// IsSessionTranscript reports whether the transcript at path, as WalkTranscripts
// gives it for projects, is a session's own rather than one nested under it.
func IsSessionTranscript(projects, path string) bool {
	return filepath.Dir(filepath.Dir(path)) == filepath.Clean(projects)
}

// IsTranscript reports whether a directory entry is a transcript: a
// non-directory .jsonl entry.
func IsTranscript(e fs.DirEntry) bool {
	return !e.IsDir() && filepath.Ext(e.Name()) == ".jsonl"
}

// TranscriptInfo is the file information of the transcript at path, listed
// as e. IsTranscript accepts a symbolic link, and a transcript's content is
// read through it, so for a link this is the file it leads to, whose
// modification time and size say when it was last written: the link's own
// would hide every line added after the link was made (#554). For anything
// else it is e's own.
//
// A link that leads nowhere (no target, or a loop) gets its own information,
// so it is still listed, and reading it fails, as for any transcript that
// can't be read; its absence is not mistaken for an entry removed while
// listing. A link that leads to a directory is an error: it is no
// transcript, and judged by the directory's time it could be skipped and
// leave a total that looks complete.
func TranscriptInfo(path string, e fs.DirEntry) (fs.FileInfo, error) {
	if e.Type()&fs.ModeSymlink == 0 {
		return e.Info()
	}
	info, err := os.Stat(path)
	if err != nil {
		return e.Info()
	}
	if info.IsDir() {
		return nil, fmt.Errorf("transcript %s leads to a directory", path)
	}
	return info, nil
}

// WalkTranscripts calls fn for every transcript under projects (ProjectsDir),
// main and nested, project by project in lexical order. Entries of projects
// that aren't directories are skipped. A missing projects directory holds no
// transcripts and is not an error; one that is there and can't be listed is,
// also when that reads as its absence, as it does behind a dangling link (#609). The walk
// stops at the first error and returns it: projects or a directory under it
// can't be listed, or fn returns one.
func WalkTranscripts(projects string, fn func(path string, f fs.DirEntry) error) error {
	dirs, err := os.ReadDir(projects)
	if errors.Is(err, fs.ErrNotExist) {
		if agentpath.Absent(projects) {
			return nil
		}
		// Made since then, or no directory.
		if dirs, err = os.ReadDir(projects); errors.Is(err, fs.ErrNotExist) {
			err = fmt.Errorf("%s is not a directory, or behind a link that leads nowhere", projects)
		}
	}
	if err != nil {
		return err
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		err := filepath.WalkDir(filepath.Join(projects, d.Name()), func(path string, f fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !IsTranscript(f) {
				return nil
			}
			return fn(path, f)
		})
		if err != nil {
			return err
		}
	}
	return nil
}
