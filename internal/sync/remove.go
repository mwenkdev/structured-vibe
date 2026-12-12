package sync

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/mwenkdev/structured-vibe/internal/diag"
)

// removeHook runs while RemoveSnapshot holds the lock, before it deletes
// anything. Tests set it to observe the held lock; production leaves it nil.
var removeHook func()

// RemoveSnapshot unpublishes one host's snapshot (multi-host spec D12, R-11).
//
// Under the snapshot root's sync lock it deletes the swap unit and the sync
// state file. The root and its lock file stay in place: deleting the root
// would unlink a held lock, letting a concurrent sync lock a new inode. A
// missing root, swap unit, or state file is nothing to undo, so the call is
// idempotent. removed reports whether anything was deleted.
func RemoveSnapshot(root, swapUnit string) (removed bool, d diag.Diagnostics) {
	if root == "" || swapUnit == "" {
		return false, d
	}
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		// Nothing was ever published; do not create a root just to lock it.
		return false, d
	}

	lk, ld := acquire(root)
	d.Extend(ld)
	if lk == nil {
		return false, d
	}
	defer func() { _ = lk.Release() }()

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
