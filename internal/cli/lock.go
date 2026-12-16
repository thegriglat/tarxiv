package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// LockFile is the name of the pipeline lock in the XDG state dir.
//
// Only one process runs the pipeline at a time: the TUI holds the lock for
// its whole life, `tarxiv fetch` and `tarxiv cache clean` while they run.
// Job claims are atomic across processes (one UPDATE … RETURNING in an
// IMMEDIATE transaction), but a starting pipeline resets jobs left
// "running", and two LLM workers would fight for VRAM, so two pipelines
// must not run together. Read-only commands (list, show, ask, …) and small
// writes (mark, add, resummarize) need no lock: SQLite WAL serializes them.
const LockFile = "pipeline.lock"

// errLocked is returned by tryLock when another process holds the lock.
var errLocked = errors.New("locked")

// Lock is a held pipeline lock.
type Lock struct {
	f *os.File
}

// LockHolder describes the process holding the lock.
type LockHolder struct {
	PID  int
	Mode string // "tui", "fetch", "cache-clean"
}

func (h LockHolder) String() string {
	what := "tarxiv " + h.Mode
	if h.Mode == "tui" {
		what = "the tarxiv TUI"
	}
	if h.PID > 0 {
		return fmt.Sprintf("%s (pid %d)", what, h.PID)
	}
	return what
}

// LockedError reports that another process holds the pipeline lock.
type LockedError struct{ Holder LockHolder }

func (e *LockedError) Error() string {
	return e.Holder.String() + " is running the pipeline"
}

// AcquireLock takes the pipeline lock in dir without waiting. It returns a
// *LockedError if another process holds it. mode is recorded in the file
// for that process's error message.
func AcquireLock(dir, mode string) (*Lock, error) {
	path := filepath.Join(dir, LockFile)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("lock: %w", err)
	}
	if err := tryLock(f); err != nil {
		_ = f.Close()
		if errors.Is(err, errLocked) {
			return nil, &LockedError{Holder: readHolder(path)}
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	// The content is informational; the lock is the flock itself.
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(fmt.Sprintf("%d %s\n", os.Getpid(), mode)), 0)
	}
	return &Lock{f: f}, nil
}

// Release unlocks. The file is left in place: removing it would race with
// a process that has just opened it.
func (l *Lock) Release() {
	if l == nil || l.f == nil {
		return
	}
	_ = l.f.Truncate(0)
	_ = unlock(l.f)
	_ = l.f.Close()
	l.f = nil
}

func readHolder(path string) LockHolder {
	b, err := os.ReadFile(path)
	if err != nil {
		return LockHolder{}
	}
	f := strings.Fields(string(b))
	var h LockHolder
	if len(f) > 0 {
		h.PID, _ = strconv.Atoi(f[0])
	}
	if len(f) > 1 {
		h.Mode = f[1]
	}
	if h.Mode == "" {
		h.Mode = "process"
	}
	return h
}
