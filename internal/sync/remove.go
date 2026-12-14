package sync

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/lock"
)

// removeHook runs while RemoveSnapshot holds the lock, before it deletes
// anything. Tests set it to observe the held lock; production leaves it nil.
var removeHook func()

// LockSnapshot takes a snapshot root's sync lock ahead of RemoveSnapshot, so a
// caller can find out that it is held before changing anything else (D12).
//
// A missing root has nothing published. With create it is made so that it can
// be locked, which keeps out a first sync that would create it; otherwise the
// lock is nil without an error. Releasing a nil lock is a no-op.
func LockSnapshot(root string, create bool) (*lock.Lock, diag.Diagnostics) {
	if root == "" {
		return nil, nil
	}
	if _, err := os.Stat(root); !create && errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return acquire(root)
}

// RemoveSnapshot unpublishes one host's snapshot (multi-host spec D12, R-11).
//
// Under the snapshot root's sync lock it deletes the swap unit and the sync
// state file. held is that lock when the caller already took it with
// LockSnapshot, and stays the caller's to release; with nil, RemoveSnapshot
// takes and releases the lock itself.
//
// The root and its lock file stay in place: deleting the root would unlink a
// held lock, letting a concurrent sync lock a new inode. A missing root, swap
// unit, or state file is nothing to undo, so the call is idempotent. removed
// reports whether anything was deleted.
func RemoveSnapshot(root, swapUnit string, held *lock.Lock) (removed bool, d diag.Diagnostics) {
	if root == "" || swapUnit == "" {
		return false, d
	}
	if held == nil {
		lk, ld := LockSnapshot(root, false)
		d.Extend(ld)
		if lk == nil {
			return false, d
		}
		defer func() { _ = lk.Release() }()
	}

	if removeHook != nil {
		removeHook()
	}

	for _, p := range []string{filepath.Join(root, swapUnit), filepath.Join(root, StateFileName)} {
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := os.RemoveAll(p); err != nil {
			d.Errorf("sync.remove", p, "cannot remove published snapshot: %v", err)
			return removed, d
		}
		removed = true
	}
	return removed, d
}

// Published reports whether a snapshot root holds a published swap unit. A
// root holding only a lock file, state file, or sync debris is not a
// published snapshot (R-11).
func Published(root, swapUnit string) bool {
	if root == "" || swapUnit == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(root, swapUnit))
	return err == nil && info.IsDir()
}
