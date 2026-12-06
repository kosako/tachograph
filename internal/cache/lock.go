package cache

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/kosako/tachograph/internal/atomicfile"
)

// snapshotLockWait bounds the wait for another process's merge of the same
// snapshot, which takes milliseconds. Past it the caller still draws its line
// from its merge but doesn't save it, so as not to roll back what the holder
// saves; only a system without a file lock saves unlocked (see the statusline's
// writeStatuslineSnapshot). A var only so tests can shorten it
// (SetLockWaitsForTest).
var snapshotLockWait = time.Second

// checkLockFile refuses a lock file that isn't a regular file — a link left
// in its place (opened as itself, not followed: see lockPath), a FIFO, a
// directory — so the lock is taken only on a file of tacho's own (#448).
func checkLockFile(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("lock file %s is not a regular file (%s)", f.Name(), info.Mode().Type())
	}
	return nil
}

// lockContended, when set (tests only), is called each time lockFile finds
// the lock held and is about to wait and retry, so a test can tell the
// contended path ran before it lets the holder go.
var lockContended func()

// SetLockWaitsForTest sets the waits that LockSnapshot, LockNotifyState, and
// LockConfig give a lock another process holds to d, and returns a func that
// puts them back. It is for tests that hold a lock past the wait on purpose
// to see the caller give up, which would otherwise sit through the whole
// second each time (#526). The CLI never calls it, and a test that does must
// not run in parallel with others: the waits are the package's.
func SetLockWaitsForTest(d time.Duration) (restore func()) {
	snapshot, notify, config := snapshotLockWait, notifyStateLockWait, configLockWait
	snapshotLockWait, notifyStateLockWait, configLockWait = d, d, d
	return func() {
		snapshotLockWait, notifyStateLockWait, configLockWait = snapshot, notify, config
	}
}

// LockSnapshot holds tool's snapshot across processes for one read-merge-
// write: every Claude session's statusline rewrites the one file, and a
// merge read before another session's write would save over it, rolling a
// newer observation back (#330). unlock releases it. err is non-nil when the
// lock isn't held — still taken by another process after snapshotLockWait,
// or not supported on this system.
func LockSnapshot(tool string) (unlock func(), err error) {
	return lockFile("snapshot-"+tool+".lock", snapshotLockWait)
}

// notifyStateLockWait bounds the wait for another plugin's notification
// pass, which takes about as long as one `open`. A var as snapshotLockWait.
var notifyStateLockWait = time.Second

// LockNotifyState holds the notification record across processes for one
// read-evaluate-send-write pass: SwiftBar plugins for different profiles
// share the record, and a pass read before another's write would save over
// it, losing that profile's announcements (#364). unlock and err as for
// LockSnapshot.
func LockNotifyState() (unlock func(), err error) {
	return lockFile("notify-state.lock", notifyStateLockWait)
}

// configLockWait bounds the wait for another process's config update, which
// reads, edits, and rewrites one small file. A var as snapshotLockWait.
var configLockWait = time.Second

// LockConfig holds the config file at path across processes for one
// read-edit-write update (config.Update): every `tacho config` edit rewrites
// the whole file, so two that overlap — a `config set` and a SwiftBar
// Settings click — would otherwise each save over the other's edit (#439).
// The lock sits beside the file the save writes (atomicfile.Target: a linked
// config.json's target, in a directory the save writes its temp file to), not
// in the cache dir: every process saving that file takes the same lock, by
// whatever path or cache dir (TACHO_CACHE_DIR) it reaches the file. unlock
// and err as for LockSnapshot.
func LockConfig(path string) (unlock func(), err error) {
	if path == "" {
		return nil, errors.New("config: no home directory")
	}
	target, err := atomicfile.Target(path)
	if err != nil {
		return nil, err
	}
	return lockPath(target+".lock", configLockWait)
}
