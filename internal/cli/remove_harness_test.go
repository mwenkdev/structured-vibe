package cli

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/lock"
	"github.com/mwenkdev/structured-vibe/internal/paths"
	"github.com/mwenkdev/structured-vibe/internal/sync"
)

// svibe init --remove-harness deactivation, last-harness removal, and status
// drift detection (multi-host spec D12, H-08, R-11, R-13).

type deactivatedJSON struct {
	Name            string `json:"name"`
	Unregistered    bool   `json:"unregistered"`
	SnapshotRemoved bool   `json:"snapshot_removed"`
}

func parseDeactivated(t *testing.T, got runOutput) []deactivatedJSON {
	t.Helper()
	if got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	var env struct {
		Result struct {
			Deactivated []deactivatedJSON `json:"deactivated"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &env); err != nil {
		t.Fatalf("stdout not JSON: %v\n%s", err, got.stdout)
	}
	return env.Result.Deactivated
}

// warningCodes returns the codes of an envelope's warnings.
func warningCodes(t *testing.T, stdout string) []string {
	t.Helper()
	var env struct {
		Warnings []struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("stdout not JSON: %v\n%s", err, stdout)
	}
	var out []string
	for _, w := range env.Warnings {
		out = append(out, w.Code)
	}
	return out
}

// publishedOpenCodeRepo is a synced project declaring both harnesses, with a
// user entry beside the svibe one in opencode.json.
func publishedOpenCodeRepo(t *testing.T) (configHome, repo string, run func(args ...string) runOutput) {
	t.Helper()
	configHome = t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo = newRepo(t)
	setupHome(t)
	run = func(args ...string) runOutput { return runHost(t, configHome, repo, m, args...) }

	if got := run("init", "--add-harness", "opencode", "--add-harness", "claude-code"); got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	cfg := `{"model": "x", "skills": {"paths": ["team-skills", "` + paths.OpenCodeSkillsRelPath + `"]}}` + "\n"
	if err := os.WriteFile(filepath.Join(repo, "opencode.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := run("sync"); got.err != nil {
		t.Fatalf("sync: %v\n%s", got.err, got.stderr)
	}
	return configHome, repo, run
}

func TestRemoveHarnessDeactivatesOpenCode(t *testing.T) {
	_, repo, run := publishedOpenCodeRepo(t)
	root := paths.OpenCodeSnapshotDir(repo)
	if !sync.Published(root, sync.SkillsDirName) {
		t.Fatal("setup: no published OpenCode snapshot")
	}

	got := parseDeactivated(t, run("init", "--remove-harness", "opencode", "--json"))
	if len(got) != 1 || got[0] != (deactivatedJSON{"opencode", true, true}) {
		t.Fatalf("deactivated = %+v", got)
	}

	if values, _ := declared(t, repo); strings.Join(values, ",") != "claude-code" {
		t.Errorf("harnesses = %v, want [claude-code]", values)
	}
	cfg := readFile(t, filepath.Join(repo, "opencode.json"))
	if strings.Contains(cfg, paths.OpenCodeSkillsRelPath) || !strings.Contains(cfg, "team-skills") ||
		!strings.Contains(cfg, `"model"`) {
		t.Errorf("opencode.json should keep everything but the svibe entry:\n%s", cfg)
	}
	for _, gone := range []string{sync.SkillsDirName, sync.StateFileName} {
		if _, err := os.Stat(filepath.Join(root, gone)); !os.IsNotExist(err) {
			t.Errorf("%s survived deactivation", gone)
		}
	}
	if _, err := os.Stat(filepath.Join(root, sync.LockFileName)); err != nil {
		t.Errorf("the snapshot root and lock file must stay: %v", err)
	}
	if !sync.Published(hostint.ClaudeCode{}.SnapshotRoot(repo, ""), hostint.MarketplaceDirName) {
		t.Error("the still-declared Claude Code snapshot was touched")
	}

	// A second run has nothing to do and succeeds.
	again := parseDeactivated(t, run("init", "--remove-harness", "opencode", "--json"))
	if len(again) != 1 || again[0] != (deactivatedJSON{Name: "opencode"}) {
		t.Fatalf("second run deactivated = %+v", again)
	}
	if st := run("status", "--json"); st.err != nil {
		t.Fatalf("status: %v\n%s", st.err, st.stderr)
	} else if codes := strings.Join(warningCodes(t, st.stdout), ","); strings.Contains(codes, "undeclared") {
		t.Errorf("no drift expected after deactivation, got %s", codes)
	}
}

func TestRemoveHarnessFailsWhileSyncHoldsTheLock(t *testing.T) {
	_, repo, run := publishedOpenCodeRepo(t)
	lk, err := lock.Acquire(filepath.Join(paths.OpenCodeSnapshotDir(repo), sync.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	got := run("init", "--remove-harness", "opencode")
	_ = lk.Release()

	if got.err == nil || !strings.Contains(got.stderr, "(sync.locked)") {
		t.Fatalf("want sync.locked, got err=%v\n%s", got.err, got.stderr)
	}
	if !sync.Published(paths.OpenCodeSnapshotDir(repo), sync.SkillsDirName) {
		t.Error("the snapshot was deleted without the lock")
	}
}

// repoFiles maps every file in repo to its content, except Git's own files and
// the sync lock files, whose content is diagnostics only.
func repoFiles(t *testing.T, repo string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(repo, func(p string, e fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case e.IsDir() && e.Name() == ".git":
			return filepath.SkipDir
		case e.IsDir() || e.Name() == sync.LockFileName:
			return nil
		}
		files[p] = readFile(t, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// expectLockedNoChange runs init with args while the lock in snapshotRoot is
// held, and requires the lock-held error with no file in repo changed.
func expectLockedNoChange(t *testing.T, repo, snapshotRoot string,
	run func(args ...string) runOutput, args ...string) {
	t.Helper()
	before := repoFiles(t, repo)
	lk, err := lock.Acquire(filepath.Join(snapshotRoot, sync.LockFileName))
	if err != nil {
		t.Fatal(err)
	}
	got := run(append([]string{"init"}, args...)...)
	if err := lk.Release(); err != nil {
		t.Fatal(err)
	}
	if got.err == nil || !strings.Contains(got.stderr, "(sync.locked)") {
		t.Fatalf("want sync.locked, got err=%v\n%s", got.err, got.stderr)
	}
	if after := repoFiles(t, repo); !maps.Equal(before, after) {
		t.Errorf("a held lock must leave the project unchanged\nbefore: %v\nafter: %v", before, after)
	}
}

// TestRemoveLastHarnessUnderHeldLockChangesNothing: otherwise the leftover
// snapshot of a project with no harnesses: line is legacy evidence, and the
// next init migrates it back to [opencode] (sv-bj8.14).
func TestRemoveLastHarnessUnderHeldLockChangesNothing(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	run := func(args ...string) runOutput { return runHost(t, configHome, repo, m, args...) }
	for _, args := range [][]string{{"init", "--add-harness", "opencode"}, {"sync"}} {
		if got := run(args...); got.err != nil {
			t.Fatalf("%v: %v\n%s", args, got.err, got.stderr)
		}
	}

	expectLockedNoChange(t, repo, paths.OpenCodeSnapshotDir(repo), run, "--remove-harness", "opencode")

	// Once the lock is free the same command reaches the off state.
	deact := parseDeactivated(t, run("init", "--remove-harness", "opencode", "--json"))
	if len(deact) != 1 || deact[0] != (deactivatedJSON{"opencode", true, true}) {
		t.Fatalf("deactivated = %+v", deact)
	}
	if values, present := declared(t, repo); !present || len(values) != 0 || hostint.HasLegacyEvidence(repo) {
		t.Error("the retry did not reach the off state")
	}
}

// TestRemoveTwoHarnessesWithOneLockHeld: a lock held on either host leaves
// both untouched, and the lock that was acquired is released again.
func TestRemoveTwoHarnessesWithOneLockHeld(t *testing.T) {
	_, repo, run := publishedOpenCodeRepo(t)
	both := []string{"--remove-harness", "opencode", "--remove-harness", "claude-code"}
	for _, root := range []string{
		paths.OpenCodeSnapshotDir(repo),
		hostint.ClaudeCode{}.SnapshotRoot(repo, ""),
	} {
		expectLockedNoChange(t, repo, root, run, both...)
	}

	deact := parseDeactivated(t, run(append([]string{"init", "--json"}, both...)...))
	if len(deact) != 2 || !deact[0].SnapshotRemoved || !deact[1].SnapshotRemoved {
		t.Fatalf("deactivated = %+v", deact)
	}
}

// TestFirstInitRemovingHarnessUnderHeldLock: a legacy OpenCode project with no
// pack yet gets no pack either when the lock is held.
func TestFirstInitRemovingHarnessUnderHeldLock(t *testing.T) {
	_, repo, run := publishedOpenCodeRepo(t)
	for _, p := range []string{
		manifestPathOf(repo),
		filepath.Join(paths.ProjectPackDir(repo), "skills"),
		filepath.Join(repo, ".gitignore"),
	} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	if !hostint.HasLegacyEvidence(repo) {
		t.Fatal("setup: expected legacy evidence")
	}
	expectLockedNoChange(t, repo, paths.OpenCodeSnapshotDir(repo), run, "--remove-harness", "opencode")
}

// TestSyncDoesNotRepublishAHarnessRemovedMeanwhile: sync read its harness list
// before init --remove-harness ran to completion, and must not publish the
// removed harness again (sv-bj8.18).
func TestSyncDoesNotRepublishAHarnessRemovedMeanwhile(t *testing.T) {
	tests := []struct {
		name      string
		harnesses []string
		synced    bool // published before the race
		legacy    bool // the harness is in use by evidence, not declared
	}{
		{name: "last harness", harnesses: []string{"opencode"}, synced: true},
		{name: "last harness, never published", harnesses: []string{"opencode"}},
		{name: "last harness, legacy project", harnesses: []string{"opencode"}, synced: true, legacy: true},
		{name: "one of two", harnesses: []string{"opencode", "claude-code"}, synced: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configHome := t.TempDir()
			m := newCore(t, configHome, "sv-plan")
			repo := newRepo(t)
			setupHome(t)
			run := func(args ...string) runOutput { return runHost(t, configHome, repo, m, args...) }
			must := func(args ...string) {
				t.Helper()
				if got := run(args...); got.err != nil {
					t.Fatalf("%v: %v\n%s", args, got.err, got.stderr)
				}
			}
			for _, h := range tt.harnesses {
				must("init", "--add-harness", h)
			}
			if tt.synced {
				must("sync")
			}
			if tt.legacy {
				raw := strings.Replace(readFile(t, manifestPathOf(repo)), "harnesses: [opencode]\n", "", 1)
				if err := os.WriteFile(manifestPathOf(repo), []byte(raw), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			var before map[string]string
			syncPlannedHook = func() {
				syncPlannedHook = nil
				must("init", "--remove-harness", "opencode")
				before = repoFiles(t, repo)
			}
			t.Cleanup(func() { syncPlannedHook = nil })

			got := run("sync")
			if got.err == nil || !strings.Contains(got.stderr, "(sync.harnesses-changed)") ||
				!strings.Contains(got.stderr, `run "svibe sync" again`) {
				t.Errorf("want sync.harnesses-changed naming the fix, got err=%v\n%s", got.err, got.stderr)
			}
			if after := repoFiles(t, repo); !maps.Equal(before, after) {
				t.Errorf("sync changed the project\nbefore: %v\nafter: %v", before, after)
			}
			if sync.Published(paths.OpenCodeSnapshotDir(repo), sync.SkillsDirName) {
				t.Error("sync republished the removed harness")
			}

			// Running it again acts on the new list.
			if len(tt.harnesses) > 1 {
				must("sync")
			} else {
				expectNoneConfigured(t, "sync", run("sync"))
			}
		})
	}
}

// TestRemoveHarnessLocksBeforeTheFirstSync: a harness in use is locked even
// when it was never published, so a first sync cannot start in between. One
// that is not in use gets no snapshot root.
func TestRemoveHarnessLocksBeforeTheFirstSync(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	run := func(args ...string) runOutput { return runHost(t, configHome, repo, m, args...) }
	if got := run("init", "--add-harness", "opencode"); got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}

	if got := run("init", "--remove-harness", "opencode", "--remove-harness", "claude-code"); got.err != nil {
		t.Fatalf("remove: %v\n%s", got.err, got.stderr)
	}
	if _, err := os.Stat(filepath.Join(paths.OpenCodeSnapshotDir(repo), sync.LockFileName)); err != nil {
		t.Errorf("the declared harness was not locked: %v", err)
	}
	if _, err := os.Stat(hostint.ClaudeCode{}.SnapshotRoot(repo, "")); !os.IsNotExist(err) {
		t.Errorf("a snapshot root was created for a harness not in use: %v", err)
	}
}

// TestRemoveHarnessLocksALegacyProjectBeforeTheFirstSync: the same for a
// project that uses OpenCode by its registration alone, as in a fresh clone.
func TestRemoveHarnessLocksALegacyProjectBeforeTheFirstSync(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	writeOpenCodeRegistration(t, repo)

	got := runHost(t, configHome, repo, m, "init", "--remove-harness", "opencode")
	if got.err != nil {
		t.Fatalf("remove: %v\n%s", got.err, got.stderr)
	}
	if _, err := os.Stat(filepath.Join(paths.OpenCodeSnapshotDir(repo), sync.LockFileName)); err != nil {
		t.Errorf("the legacy harness was not locked: %v", err)
	}
}

// TestRepeatedRemoveHarnessFlag: naming a harness twice deactivates it once.
func TestRepeatedRemoveHarnessFlag(t *testing.T) {
	_, _, run := publishedOpenCodeRepo(t)
	deact := parseDeactivated(t, run("init", "--json",
		"--remove-harness", "opencode", "--remove-harness", "opencode"))
	if len(deact) != 1 || deact[0] != (deactivatedJSON{"opencode", true, true}) {
		t.Fatalf("deactivated = %+v", deact)
	}
}

// TestRemoveHarnessWithUnparseableConfig: the host-side step fails, but the
// manifest is still updated and the snapshot removed, with a manual step.
func TestRemoveHarnessWithUnparseableConfig(t *testing.T) {
	_, repo, run := publishedOpenCodeRepo(t)
	broken := `{"skills": {"paths": ["` + paths.OpenCodeSkillsRelPath + `", oops`
	if err := os.WriteFile(filepath.Join(repo, "opencode.json"), []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}

	got := run("init", "--remove-harness", "opencode", "--json")
	deact := parseDeactivated(t, got)
	if len(deact) != 1 || deact[0] != (deactivatedJSON{"opencode", false, true}) {
		t.Fatalf("deactivated = %+v", deact)
	}
	if !strings.Contains(strings.Join(warningCodes(t, got.stdout), ","), "hostint.config.invalid") {
		t.Errorf("want a manual-step warning:\n%s", got.stdout)
	}
	if values, _ := declared(t, repo); strings.Join(values, ",") != "claude-code" {
		t.Errorf("harnesses = %v, want [claude-code]", values)
	}
	if readFile(t, filepath.Join(repo, "opencode.json")) != broken {
		t.Error("the unparseable config was modified")
	}
}

// TestRemoveLastHarnessIsTheOffState: removing the only harness records
// explicit off, and nothing can auto-detect OpenCode again.
func TestRemoveLastHarnessIsTheOffState(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	run := func(args ...string) runOutput { return runHost(t, configHome, repo, m, args...) }

	if got := run("init"); got.err != nil { // detects opencode on PATH
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	if got := run("sync"); got.err != nil {
		t.Fatalf("sync: %v\n%s", got.err, got.stderr)
	}
	if !hostint.HasLegacyEvidence(repo) {
		t.Fatal("setup: expected a registration and a published snapshot")
	}

	got := run("init", "--remove-harness", "opencode")
	if got.err != nil {
		t.Fatalf("remove: %v\n%s", got.err, got.stderr)
	}
	if values, present := declared(t, repo); !present || len(values) != 0 {
		t.Error("removing the last harness must write harnesses: []")
	}
	if hostint.HasLegacyEvidence(repo) {
		t.Error("deactivation left legacy OpenCode evidence behind")
	}
	for _, cmd := range []string{"sync", "status", "resolve"} {
		expectNoneConfigured(t, cmd, run(cmd))
	}

	// A later init does not migrate it back.
	again := runInitWith(t, configHome, repo, m, lookup("opencode"), "init", "--json")
	if r := parseInit(t, again).Result; r.Migrated || len(r.DeclaredHarnesses) != 0 {
		t.Errorf("init resurrected a harness: %+v", r)
	}
}

func TestPartialRemovalCannotResurrectOpenCode(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	run := func(args ...string) runOutput { return runHost(t, configHome, repo, m, args...) }
	for _, args := range [][]string{{"init", "--add-harness", "opencode"}, {"sync"}} {
		if got := run(args...); got.err != nil {
			t.Fatalf("%v: %v\n%s", args, got.err, got.stderr)
		}
	}
	// Legacy detection can read skills.paths without decoding the unrelated
	// number, while the lossless removal path refuses to rewrite this config.
	cfg := `{"skills":{"paths":["` + paths.OpenCodeSkillsRelPath + `"]},"unrelated":1e400}`
	if err := os.WriteFile(filepath.Join(repo, "opencode.json"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := parseDeactivated(t, run("init", "--remove-harness", "opencode", "--json")); len(got) != 1 || got[0] != (deactivatedJSON{"opencode", false, true}) {
		t.Fatalf("partial removal = %+v", got)
	}
	if !hostint.HasLegacyEvidence(repo) {
		t.Fatal("test setup should leave detectable OpenCode registration behind")
	}
	expectNoneConfigured(t, "sync", run("sync"))
	if sync.Published(paths.OpenCodeSnapshotDir(repo), sync.SkillsDirName) {
		t.Fatal("sync republished the removed harness")
	}
}

// TestStatusReportsUndeclaredOpenCode covers drift after a hand edit, and
// --remove-harness of a harness that is no longer declared as the fix.
func TestStatusReportsUndeclaredOpenCode(t *testing.T) {
	_, repo, run := publishedOpenCodeRepo(t)
	// Hand edit: drop opencode from the manifest without deactivating it.
	manifest := manifestPathOf(repo)
	raw := strings.Replace(readFile(t, manifest), "harnesses: [opencode, claude-code]",
		"harnesses: [claude-code]", 1)
	if err := os.WriteFile(manifest, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	st := run("status", "--json")
	if st.err != nil {
		t.Fatalf("status: %v\n%s", st.err, st.stderr)
	}
	codes := strings.Join(warningCodes(t, st.stdout), ",")
	for _, want := range []string{"status.undeclared-registration", "status.undeclared-snapshot"} {
		if !strings.Contains(codes, want) {
			t.Errorf("status warnings %s lack %s", codes, want)
		}
	}
	if human := run("status"); !strings.Contains(human.stderr, `svibe init --remove-harness opencode`) {
		t.Errorf("drift warning should name the fix:\n%s", human.stderr)
	}

	// Sync never deletes anything for an undeclared host.
	if got := run("sync"); got.err != nil {
		t.Fatalf("sync: %v\n%s", got.err, got.stderr)
	}
	if !sync.Published(paths.OpenCodeSnapshotDir(repo), sync.SkillsDirName) {
		t.Error("sync removed an undeclared host's snapshot")
	}

	// The fix works for a harness that is no longer declared.
	deact := parseDeactivated(t, run("init", "--remove-harness", "opencode", "--json"))
	if len(deact) != 1 || deact[0] != (deactivatedJSON{"opencode", true, true}) {
		t.Fatalf("deactivated = %+v", deact)
	}
	st = run("status", "--json")
	if codes := strings.Join(warningCodes(t, st.stdout), ","); strings.Contains(codes, "undeclared") {
		t.Errorf("drift remains after the fix: %s", codes)
	}
}

// TestLockOnlyRootIsNotDrift: a snapshot root holding only its lock file is
// inert (R-11).
func TestLockOnlyRootIsNotDrift(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	writeProjectManifest(t, repo, "harnesses: [claude-code]\n")
	root := paths.OpenCodeSnapshotDir(repo)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, sync.LockFileName), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	st := runHost(t, configHome, repo, m, "status", "--json")
	if st.err != nil {
		t.Fatalf("status: %v\n%s", st.err, st.stderr)
	}
	if codes := strings.Join(warningCodes(t, st.stdout), ","); strings.Contains(codes, "undeclared") {
		t.Errorf("a lock-only root is not drift: %s", codes)
	}
}
