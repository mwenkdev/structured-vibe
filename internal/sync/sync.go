// Package sync materializes the resolved skill set into host-facing
// snapshots.
//
// The transaction (architecture 13.4, 13.5; multi-host spec D10):
//
//	acquire every target host's lock, in sorted host-name order
//	recheck that the targets still apply
//	verify every host's integration
//	stage every host's swap unit and state file beside its destination
//	publish one host at a time, in sorted order: swap, then state
//	release every lock
//
// Up to publication a failure changes nothing for any host. Publication is
// atomic per host only: if host k fails, earlier hosts stay published with
// matching state, host k is reported failed, and later hosts are not
// attempted. There is no cross-host rollback; re-running sync completes the
// rest.
package sync

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/lock"
	"github.com/mwenkdev/structured-vibe/internal/resolve"
)

// StateFileName is the hidden sync-state file inside the snapshot root.
//
// It holds only what is needed to compare the previous snapshot to current
// inputs. It deliberately does not cache a redundant full resolution
// manifest; "svibe resolve --json" remains the source for current resolution
// details (architecture 14).
const StateFileName = ".svibe-sync.json"

// LockFileName is the advisory lock guarding the transaction.
const LockFileName = ".svibe-sync.lock"

// SkillsDirName is the OpenCode swap unit: the directory the host is pointed
// at.
const SkillsDirName = "skills"

// Debris prefixes left beside a swap unit by an interrupted sync.
const (
	stagingPrefix = ".staging-"
	retiredPrefix = ".retired-"
)

// rename is os.Rename, replaceable by tests to inject publication failures.
var rename = os.Rename

// State is the persisted sync metadata.
type State struct {
	SvibeVersion string `json:"svibe_version"`
	Fingerprint  string `json:"fingerprint"`
	SyncedAt     string `json:"synced_at"`
}

// Target is one host's part of a sync.
type Target struct {
	// Name is the host name. Targets are locked and published in sorted
	// name order.
	Name string
	// SnapshotRoot is the directory that holds the swap unit, the state file
	// and the lock, for example <git-root>/.structured-vibe/generated/opencode.
	SnapshotRoot string
	// SwapUnit is the directory name inside SnapshotRoot that is replaced as
	// a whole on publication, for example "skills".
	SwapUnit string
	// Verify checks the host integration. It runs after every lock is held
	// and before anything is staged. An error diagnostic aborts the whole
	// sync with every host untouched.
	Verify func() diag.Diagnostics
	// Stage builds the host's publish layout for the resolved skills inside
	// dir, which already exists and is empty.
	Stage func(dir string, skills []resolve.Resolved) diag.Diagnostics
}

// Request describes one synchronization.
type Request struct {
	// Targets are the hosts to publish to.
	Targets []Target
	// Recheck runs once every lock is held, before anything else. The caller
	// chose Targets before locking; an error diagnostic reports that they no
	// longer apply and aborts the sync with every host untouched.
	Recheck func() diag.Diagnostics
	// Resolution is the already-resolved winning skill set.
	Resolution *resolve.Resolution
	// Fingerprint identifies the inputs that produced Resolution.
	Fingerprint string
	// SvibeVersion is the CLI version, which is also the rules version.
	SvibeVersion string
}

// Outcome is one host's publication result.
type Outcome string

// Publication outcomes (D10 step 4).
const (
	OutcomePublished    Outcome = "published"
	OutcomeFailed       Outcome = "failed"
	OutcomeNotAttempted Outcome = "not_attempted"
)

// HostResult reports what publication did for one host.
type HostResult struct {
	Host         string  `json:"host"`
	Outcome      Outcome `json:"outcome"`
	SnapshotRoot string  `json:"snapshot_root"`
	// SwapDir is the live swap-unit path.
	SwapDir string `json:"swap_dir"`
	// RetiredPath is set when publication failed and the previous snapshot
	// could not be restored: it is the only surviving copy of that tree.
	RetiredPath string `json:"retired_path,omitempty"`
}

// Result reports a sync that reached publication.
type Result struct {
	// Hosts holds one entry per target, in publication order.
	Hosts       []HostResult `json:"hosts"`
	SkillCount  int          `json:"skill_count"`
	Fingerprint string       `json:"fingerprint"`
	SyncedAt    string       `json:"synced_at"`
}

// Host returns the result for the named host, or nil.
func (r *Result) Host(name string) *HostResult {
	if r == nil {
		return nil
	}
	for i := range r.Hosts {
		if r.Hosts[i].Host == name {
			return &r.Hosts[i]
		}
	}
	return nil
}

// Run executes the sync transaction.
//
// A failure before publication returns a nil Result and changes nothing for
// any host. Once publication starts, Run always returns a Result carrying
// every host's outcome; a failed publication is also reported as an error
// diagnostic.
func Run(req Request) (*Result, diag.Diagnostics) {
	var d diag.Diagnostics

	if req.Resolution == nil {
		d.Errorf("sync.no-resolution", "", "cannot sync without a resolution")
		return nil, d
	}
	targets, td := sortedTargets(req.Targets)
	d.Extend(td)
	if td.HasErrors() {
		return nil, d
	}

	// 1. Lock every host, in sorted order, for the entire transaction.
	var locks []*lock.Lock
	defer func() {
		for i := len(locks) - 1; i >= 0; i-- {
			_ = locks[i].Release()
		}
	}()
	for _, t := range targets {
		lk, ld := acquire(t.SnapshotRoot)
		d.Extend(ld)
		if lk == nil {
			return nil, d
		}
		locks = append(locks, lk)
		// Staging never held a published tree, so it is safe to clear as
		// soon as this host is locked (R-14).
		removeDebris(t.SnapshotRoot, stagingPrefix)
	}
	if req.Recheck != nil {
		d.Extend(req.Recheck())
		if d.HasErrors() {
			return nil, d
		}
	}

	// 2. Preconditions must all pass before anything is staged.
	for _, t := range targets {
		if t.Verify != nil {
			d.Extend(t.Verify())
		}
	}
	if d.HasErrors() {
		return nil, d
	}

	// 3. Stage every host beside its destination so each final swap is a
	// same-filesystem rename. A temp directory elsewhere could be on another
	// filesystem, turning the atomic swap into a slow copy that can fail
	// halfway.
	syncedAt := time.Now().UTC().Format(time.RFC3339)
	state := State{
		SvibeVersion: req.SvibeVersion,
		Fingerprint:  req.Fingerprint,
		SyncedAt:     syncedAt,
	}
	stagings := make([]string, 0, len(targets))
	defer func() {
		for _, s := range stagings {
			_ = os.RemoveAll(s)
		}
	}()
	for _, t := range targets {
		staging, sd := stage(t, req.Resolution.Skills, state)
		d.Extend(sd)
		if staging != "" {
			stagings = append(stagings, staging)
		}
		if sd.HasErrors() {
			return nil, d
		}
	}

	// 4. Publish one host at a time. Everything below is per-host atomic: a
	// failure leaves earlier hosts published and stops before later ones.
	res := &Result{
		SkillCount:  len(req.Resolution.Skills),
		Fingerprint: req.Fingerprint,
		SyncedAt:    syncedAt,
	}
	failed := false
	for i, t := range targets {
		hr := HostResult{
			Host:         t.Name,
			SnapshotRoot: t.SnapshotRoot,
			SwapDir:      filepath.Join(t.SnapshotRoot, t.SwapUnit),
		}
		if failed {
			hr.Outcome = OutcomeNotAttempted
			d.Warnf("sync.not-attempted", t.SnapshotRoot,
				"the %s snapshot was not published because an earlier host failed; "+
					"re-run \"svibe sync\" to publish it", t.Name)
		} else {
			pd := publish(t, stagings[i], &hr)
			d.Extend(pd)
			failed = pd.HasErrors()
		}
		res.Hosts = append(res.Hosts, hr)
	}
	return res, d
}

// sortedTargets validates the targets and returns them in host-name order.
func sortedTargets(in []Target) ([]Target, diag.Diagnostics) {
	var d diag.Diagnostics
	if len(in) == 0 {
		d.Errorf("sync.no-target", "", "cannot determine where to publish the snapshot")
		return nil, d
	}
	out := append([]Target(nil), in...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	for i, t := range out {
		switch {
		case t.SnapshotRoot == "" || t.SwapUnit == "" || t.Stage == nil:
			d.Errorf("sync.no-target", "", "host %q has no complete publish target", t.Name)
		case i > 0 && out[i-1].Name == t.Name:
			d.Errorf("sync.duplicate-target", "", "host %q is listed more than once", t.Name)
		}
	}
	return out, d
}

// acquire creates a snapshot root and takes its lock. A nil lock means the
// returned diagnostics carry the failure.
func acquire(root string) (*lock.Lock, diag.Diagnostics) {
	var d diag.Diagnostics
	if err := os.MkdirAll(root, 0o755); err != nil {
		d.Errorf("sync.mkdir", root, "cannot create snapshot root: %v", err)
		return nil, d
	}
	lk, err := lock.Acquire(filepath.Join(root, LockFileName))
	if err != nil {
		if err == lock.ErrHeld {
			d.Errorf("sync.locked", root,
				"another svibe sync is in progress for this snapshot; "+
					"svibe does not wait, retry, or break locks")
			return nil, d
		}
		d.Errorf("sync.lock", root, "cannot acquire sync lock: %v", err)
		return nil, d
	}
	return lk, d
}

// stage builds one host's swap unit and state file in a staging directory
// inside its snapshot root. It returns the staging directory, if one was
// created, so the caller can remove it.
func stage(t Target, skills []resolve.Resolved, state State) (string, diag.Diagnostics) {
	var d diag.Diagnostics

	staging, err := os.MkdirTemp(t.SnapshotRoot, stagingPrefix)
	if err != nil {
		d.Errorf("sync.staging", t.SnapshotRoot, "cannot create staging directory: %v", err)
		return "", d
	}

	unit := filepath.Join(staging, t.SwapUnit)
	if err := os.MkdirAll(unit, 0o755); err != nil {
		d.Errorf("sync.staging", unit, "cannot create staging %s directory: %v", t.SwapUnit, err)
		return staging, d
	}

	d.Extend(t.Stage(unit, skills))
	if d.HasErrors() {
		return staging, d
	}

	if err := writeState(filepath.Join(staging, StateFileName), state); err != nil {
		d.Errorf("sync.state", staging, "cannot write sync state: %v", err)
	}
	return staging, d
}

// publish runs one host's publication: swap the unit into place, then
// rename the state file. It is today's single-host publication, unchanged.
func publish(t Target, staging string, hr *HostResult) diag.Diagnostics {
	var d diag.Diagnostics

	unrestored, err := swapDir(filepath.Join(staging, t.SwapUnit), hr.SwapDir)
	if err != nil {
		hr.Outcome = OutcomeFailed
		hr.RetiredPath = unrestored
		d.Errorf("sync.publish", hr.SwapDir, "cannot publish snapshot: %v", err)
		return d
	}

	// The state file is written only after the swap unit is live, so a
	// failure or crash between the two leaves state describing the older
	// snapshot. That reads as stale, which is recoverable; the reverse would
	// claim currency for a snapshot that was never published. The swap is not
	// rolled back (D10, R-18).
	if err := rename(
		filepath.Join(staging, StateFileName),
		filepath.Join(t.SnapshotRoot, StateFileName),
	); err != nil {
		hr.Outcome = OutcomeFailed
		d.Errorf("sync.state", t.SnapshotRoot,
			"cannot publish sync state: %v; the new snapshot is live but reads as "+
				"stale until \"svibe sync\" is re-run", err)
		return d
	}

	hr.Outcome = OutcomePublished
	// A retired tree may be the only surviving copy of an older snapshot, so
	// it is removed only once this host has published successfully (R-14).
	removeDebris(t.SnapshotRoot, retiredPrefix)
	return d
}

// removeDebris deletes entries in root whose names start with prefix. It is
// best effort: leftover debris is harmless and is retried by the next sync.
func removeDebris(root, prefix string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

// swapDir replaces live with staged as close to atomically as the platform
// allows.
//
// os.Rename cannot replace a non-empty directory on Windows, and on Unix
// rename(2) only replaces an empty one. So the live tree is renamed aside
// first, the new tree moved into place, and the old tree removed afterwards.
// If the second rename fails, the original is restored. If that restore also
// fails, unrestored names the retired path holding the previous tree.
func swapDir(staged, live string) (unrestored string, err error) {
	parent := filepath.Dir(live)
	retired := ""

	if _, err := os.Lstat(live); err == nil {
		retired = filepath.Join(parent, fmt.Sprintf("%s%d", retiredPrefix, time.Now().UnixNano()))
		if err := rename(live, retired); err != nil {
			return "", fmt.Errorf("moving previous snapshot aside: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}

	if err := rename(staged, live); err != nil {
		if retired != "" {
			// Restore the previous snapshot; the caller must see it intact.
			if restoreErr := rename(retired, live); restoreErr != nil {
				return retired, fmt.Errorf(
					"publishing failed (%v) and the previous snapshot could not be "+
						"restored (%v); it remains at %s", err, restoreErr, retired)
			}
		}
		return "", fmt.Errorf("moving new snapshot into place: %w", err)
	}

	if retired != "" {
		// Best effort: the new snapshot is already live.
		_ = os.RemoveAll(retired)
	}
	return "", nil
}

func writeState(path string, s State) error {
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

// ReadState loads the sync state from a snapshot root.
func ReadState(snapshotRoot string) (*State, error) {
	raw, err := os.ReadFile(filepath.Join(snapshotRoot, StateFileName))
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// SkillsDir is the published skills directory for a snapshot root.
func SkillsDir(snapshotRoot string) string {
	return filepath.Join(snapshotRoot, SkillsDirName)
}

// CopySkills writes the OpenCode publish layout into dir: one complete copy
// of each winning skill directory, including supporting files, named after
// the skill.
//
// Source directories are never symlinked: the snapshot is a point-in-time
// copy of the resolved state (architecture 13.3).
func CopySkills(dir string, skills []resolve.Resolved) diag.Diagnostics {
	var d diag.Diagnostics
	for _, s := range skills {
		if err := copyTree(s.Dir, filepath.Join(dir, s.Name)); err != nil {
			d.Errorf("sync.copy", s.Dir, "cannot materialize skill %q: %v", s.Name, err)
			return d
		}
	}
	return d
}

// copyTree copies a directory recursively, preserving the executable bit.
func copyTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", src)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}

	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}

	for _, e := range entries {
		s := filepath.Join(src, e.Name())
		t := filepath.Join(dst, e.Name())

		switch {
		case e.IsDir():
			if err := copyTree(s, t); err != nil {
				return err
			}
		case e.Type()&os.ModeSymlink != 0:
			// Skill validation rejects symlinks that escape the skill
			// directory. Materialize the content so the snapshot stands alone.
			if err := copyFile(s, t); err != nil {
				return err
			}
		case e.Type().IsRegular():
			if err := copyFile(s, t); err != nil {
				return err
			}
		default:
			// Devices, sockets and pipes have no meaning in a skill snapshot.
			continue
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	info, err := in.Stat()
	if err != nil {
		return err
	}

	mode := os.FileMode(0o644)
	if info.Mode()&0o111 != 0 {
		mode = 0o755
	}

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}

	// Close is checked rather than deferred and discarded: on a written file
	// it can report a deferred write error, which would silently corrupt the
	// published snapshot.
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
