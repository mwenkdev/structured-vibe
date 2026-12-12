package sync

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/lock"
)

// Snapshot removal (multi-host spec D12, R-11).

func TestRemoveSnapshotKeepsRootAndLock(t *testing.T) {
	f := newFleet(t, "a")
	f.publishAll("fp-1")
	root := f.roots["a"]

	removed, d := RemoveSnapshot(root, SkillsDirName)
	if d.HasErrors() || !removed {
		t.Fatalf("removed=%v errs=%+v", removed, d.Errors())
	}
	for _, gone := range []string{SkillsDirName, StateFileName} {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Errorf("%s still present (err=%v)", gone, err)
		}
	}
	for _, kept := range []string{"", LockFileName} {
		if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
			t.Errorf("%q must survive removal: %v", kept, err)
		}
	}
	if Published(root, SkillsDirName) {
		t.Error("a root holding only a lock file is not a published snapshot")
	}

	// Idempotent: nothing left to undo is a success.
	removed, d = RemoveSnapshot(root, SkillsDirName)
	if d.HasErrors() || removed {
		t.Fatalf("second run: removed=%v errs=%+v", removed, d.Errors())
	}
}

func TestRemoveSnapshotMissingRootIsANoOp(t *testing.T) {
	root := filepath.Join(t.TempDir(), "never-synced")
	removed, d := RemoveSnapshot(root, SkillsDirName)
	if d.HasErrors() || removed {
		t.Fatalf("removed=%v errs=%+v", removed, d.Errors())
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Error("removal must not create a snapshot root just to lock it")
	}
}

func TestRemoveSnapshotFailsWhileSyncHoldsTheLock(t *testing.T) {
	f := newFleet(t, "a")
	f.publishAll("fp-1")
	root := f.roots["a"]

	lk, err := lock.Acquire(filepath.Join(root, LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	removed, d := RemoveSnapshot(root, SkillsDirName)
	_ = lk.Release()

	if removed || !hasCode(d.Errors(), "sync.locked") {
		t.Fatalf("want sync.locked, got removed=%v errs=%+v", removed, d.Errors())
	}
	f.assertAt("a", "fp-1", "fp-1")
}

// TestSyncFailsWhileRemovalHoldsTheLock: deletion holds the host lock, so a
// sync that starts meanwhile fails with the lock-held error.
func TestSyncFailsWhileRemovalHoldsTheLock(t *testing.T) {
	f := newFleet(t, "a")
	f.publishAll("fp-1")

	var res *Result
	var syncErrs bool
	removeHook = func() {
		r, d := f.sync("fp-2", f.targets([]string{"a"}, "", ""))
		res, syncErrs = r, hasCode(d.Errors(), "sync.locked")
	}
	t.Cleanup(func() { removeHook = nil })

	if _, d := RemoveSnapshot(f.roots["a"], SkillsDirName); d.HasErrors() {
		t.Fatalf("remove: %+v", d.Errors())
	}
	if res != nil || !syncErrs {
		t.Fatalf("concurrent sync should fail with sync.locked; res=%+v", res)
	}
	if Published(f.roots["a"], SkillsDirName) {
		t.Error("the blocked sync must not have republished")
	}
}

func TestPublishedNeedsTheSwapUnit(t *testing.T) {
	root := t.TempDir()
	if Published(root, SkillsDirName) {
		t.Error("empty root is not published")
	}
	if err := os.WriteFile(filepath.Join(root, SkillsDirName), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if Published(root, SkillsDirName) {
		t.Error("a file named like the swap unit is not a published snapshot")
	}
}
