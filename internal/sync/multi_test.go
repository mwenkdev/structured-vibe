package sync

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/lock"
	"github.com/mwenkdev/structured-vibe/internal/resolve"
)

// Multi-host transaction tests (spec D10, R-14, R-18). Hosts are named so
// their sorted order is a, b, c; "b" is host k in the publication tests.

var errInjected = errors.New("injected failure")

type fleet struct {
	t     *testing.T
	src   string
	roots map[string]string
}

func newFleet(t *testing.T, names ...string) *fleet {
	t.Helper()
	f := &fleet{t: t, src: t.TempDir(), roots: map[string]string{}}
	base := t.TempDir()
	for _, n := range names {
		f.roots[n] = filepath.Join(base, n)
	}
	return f
}

// targets builds one target per host, in the given (deliberately unsorted)
// order. A host listed in failVerify fails integration verification; one in
// failStage fails while staging.
func (f *fleet) targets(order []string, failVerify, failStage string) []Target {
	var out []Target
	for _, n := range order {
		name := n
		t := Target{
			Name: name, SnapshotRoot: f.roots[name], SwapUnit: SkillsDirName,
			Verify: okIntegration, Stage: CopySkills,
		}
		if name == failVerify {
			t.Verify = func() diag.Diagnostics {
				var d diag.Diagnostics
				d.Errorf("hostint.missing", "", "%s integration not installed", name)
				return d
			}
		}
		if name == failStage {
			t.Stage = func(string, []resolve.Resolved) diag.Diagnostics {
				var d diag.Diagnostics
				d.Errorf("sync.copy", "", "%s staging failed", name)
				return d
			}
		}
		out = append(out, t)
	}
	return out
}

// sync runs one transaction publishing a single skill named after fp.
func (f *fleet) sync(fp string, targets []Target) (*Result, diag.Diagnostics) {
	f.t.Helper()
	r := &resolve.Resolution{Skills: []resolve.Resolved{
		srcSkill(f.t, f.src, "skill-"+fp, map[string]string{"SKILL.md": fp}),
	}}
	return Run(Request{
		Targets: targets, Resolution: r, Fingerprint: fp, SvibeVersion: "1.0.0",
	})
}

// publishAll establishes a previous snapshot for every host.
func (f *fleet) publishAll(fp string) {
	f.t.Helper()
	var names []string
	for n := range f.roots {
		names = append(names, n)
	}
	if _, d := f.sync(fp, f.targets(names, "", "")); d.HasErrors() {
		f.t.Fatalf("setup sync: %+v", d.Errors())
	}
}

// assertAt checks that host's tree holds exactly the skill for treeFP and
// its state file records stateFP.
func (f *fleet) assertAt(host, treeFP, stateFP string) {
	f.t.Helper()
	root := f.roots[host]
	entries, err := os.ReadDir(SkillsDir(root))
	if err != nil {
		f.t.Fatalf("%s: no live tree: %v", host, err)
	}
	if len(entries) != 1 || entries[0].Name() != "skill-"+treeFP {
		var got []string
		for _, e := range entries {
			got = append(got, e.Name())
		}
		f.t.Errorf("%s tree = %v, want [skill-%s]", host, got, treeFP)
	}
	st, err := ReadState(root)
	if err != nil {
		f.t.Fatalf("%s: state: %v", host, err)
	}
	if st.Fingerprint != stateFP {
		f.t.Errorf("%s state fingerprint = %q, want %q", host, st.Fingerprint, stateFP)
	}
}

func (f *fleet) assertNoDebris(prefix string) {
	f.t.Helper()
	for host, root := range f.roots {
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), prefix) {
				f.t.Errorf("%s: %s left behind", host, e.Name())
			}
		}
	}
}

// injectRename makes rename fail whenever fail(old, new) is true.
func injectRename(t *testing.T, fail func(oldPath, newPath string) bool) {
	t.Helper()
	orig := rename
	rename = func(oldPath, newPath string) error {
		if fail(oldPath, newPath) {
			return errInjected
		}
		return orig(oldPath, newPath)
	}
	t.Cleanup(func() { rename = orig })
}

func outcomes(res *Result) map[string]Outcome {
	out := map[string]Outcome{}
	for _, h := range res.Hosts {
		out[h.Host] = h.Outcome
	}
	return out
}

func TestMultiHostPublishesEveryHostInSortedOrder(t *testing.T) {
	f := newFleet(t, "a", "b", "c")

	res, d := f.sync("fp-1", f.targets([]string{"c", "a", "b"}, "", ""))
	if d.HasErrors() {
		t.Fatalf("unexpected errors: %+v", d.Errors())
	}

	var order []string
	for _, h := range res.Hosts {
		order = append(order, h.Host)
		if h.Outcome != OutcomePublished {
			t.Errorf("%s outcome = %s", h.Host, h.Outcome)
		}
		if h.SwapDir != SkillsDir(f.roots[h.Host]) {
			t.Errorf("%s swap dir = %s", h.Host, h.SwapDir)
		}
	}
	if strings.Join(order, ",") != "a,b,c" {
		t.Errorf("publication order = %v, want sorted", order)
	}
	for _, h := range []string{"a", "b", "c"} {
		f.assertAt(h, "fp-1", "fp-1")
	}
	f.assertNoDebris(stagingPrefix)
	f.assertNoDebris(retiredPrefix)
}

// TestMultiHostFailureBeforePublicationTouchesNoHost covers verification and
// staging failures on any host: every host keeps its previous snapshot and
// state, and nothing is staged afterwards.
func TestMultiHostFailureBeforePublicationTouchesNoHost(t *testing.T) {
	cases := []struct {
		name, failVerify, failStage string
	}{
		{name: "verification fails on first host", failVerify: "a"},
		{name: "verification fails on last host", failVerify: "c"},
		{name: "staging fails on first host", failStage: "a"},
		{name: "staging fails on last host", failStage: "c"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFleet(t, "a", "b", "c")
			f.publishAll("fp-1")

			res, d := f.sync("fp-2", f.targets([]string{"a", "b", "c"}, tc.failVerify, tc.failStage))
			if res != nil || !d.HasErrors() {
				t.Fatalf("sync should have failed before publication: res=%+v", res)
			}
			for _, h := range []string{"a", "b", "c"} {
				f.assertAt(h, "fp-1", "fp-1")
			}
			f.assertNoDebris(stagingPrefix)
		})
	}
}

// TestMultiHostCopyFailureTouchesNoHost uses a real copy error rather than an
// injected stager.
func TestMultiHostCopyFailureTouchesNoHost(t *testing.T) {
	f := newFleet(t, "a", "b")
	f.publishAll("fp-1")

	broken := &resolve.Resolution{Skills: []resolve.Resolved{{
		Name: "broken", Dir: filepath.Join(f.src, "does-not-exist"),
	}}}
	res, d := Run(Request{
		Targets: f.targets([]string{"a", "b"}, "", ""), Resolution: broken,
		Fingerprint: "fp-2", SvibeVersion: "1.0.0",
	})
	if res != nil || !hasCode(d.Errors(), "sync.copy") {
		t.Fatalf("want sync.copy before publication, got res=%+v errs=%+v", res, d.Errors())
	}
	f.assertAt("a", "fp-1", "fp-1")
	f.assertAt("b", "fp-1", "fp-1")
	f.assertNoDebris(stagingPrefix)
}

// TestMultiHostHeldLockTouchesNoHostAndReleasesLocks: a held lock on any one
// host fails immediately, changes nothing, and releases the locks already
// acquired.
func TestMultiHostHeldLockTouchesNoHostAndReleasesLocks(t *testing.T) {
	for _, held := range []string{"a", "b", "c"} {
		t.Run("held on "+held, func(t *testing.T) {
			f := newFleet(t, "a", "b", "c")
			f.publishAll("fp-1")

			lk, err := lock.Acquire(filepath.Join(f.roots[held], LockFileName))
			if err != nil {
				t.Fatal(err)
			}

			verified := false
			targets := f.targets([]string{"a", "b", "c"}, "", "")
			for i := range targets {
				targets[i].Verify = func() diag.Diagnostics { verified = true; return nil }
			}
			res, d := f.sync("fp-2", targets)
			_ = lk.Release()

			if res != nil || !hasCode(d.Errors(), "sync.locked") {
				t.Fatalf("want sync.locked, got res=%+v errs=%+v", res, d.Errors())
			}
			if verified {
				t.Error("verification ran although a lock was held")
			}
			for _, h := range []string{"a", "b", "c"} {
				f.assertAt(h, "fp-1", "fp-1")
			}

			// Every lock this sync acquired must have been released.
			for _, h := range []string{"a", "b", "c"} {
				l, err := lock.Acquire(filepath.Join(f.roots[h], LockFileName))
				if err != nil {
					t.Errorf("%s lock still held after the failed sync: %v", h, err)
					continue
				}
				_ = l.Release()
			}
		})
	}
}

// TestRecheckRunsUnderEveryLock: the caller re-reads what it planned only once
// nothing can change it any more, and its error leaves every host untouched
// (sv-bj8.18).
func TestRecheckRunsUnderEveryLock(t *testing.T) {
	f := newFleet(t, "a", "b")
	f.publishAll("fp-1")

	targets := f.targets([]string{"b", "a"}, "", "")
	verified := false
	for i := range targets {
		targets[i].Verify = func() diag.Diagnostics { verified = true; return nil }
	}
	rechecked := false
	res, d := Run(Request{
		Targets: targets, Resolution: &resolve.Resolution{}, Fingerprint: "fp-2", SvibeVersion: "1.0.0",
		Recheck: func() diag.Diagnostics {
			rechecked = true
			for host, root := range f.roots {
				if lk, ld := LockSnapshot(root, false); lk != nil || !hasCode(ld.Errors(), "sync.locked") {
					_ = lk.Release()
					t.Errorf("%s was not locked during the recheck", host)
				}
			}
			var d diag.Diagnostics
			d.Errorf("test.changed", "", "the targets no longer apply")
			return d
		},
	})
	if !rechecked || res != nil || !hasCode(d.Errors(), "test.changed") {
		t.Fatalf("rechecked=%v res=%+v errs=%+v", rechecked, res, d.Errors())
	}
	if verified {
		t.Error("verification ran although the recheck failed")
	}
	for host := range f.roots {
		f.assertAt(host, "fp-1", "fp-1")
	}
	f.assertNoDebris(stagingPrefix)
}

// TestMultiHostSwapFailureAtHostK: earlier hosts are published with matching
// state, host k keeps its previous snapshot, later hosts are not attempted.
func TestMultiHostSwapFailureAtHostK(t *testing.T) {
	f := newFleet(t, "a", "b", "c")
	f.publishAll("fp-1")

	liveB := SkillsDir(f.roots["b"])
	injectRename(t, func(oldPath, newPath string) bool {
		return newPath == liveB && strings.Contains(oldPath, stagingPrefix)
	})

	res, d := f.sync("fp-2", f.targets([]string{"a", "b", "c"}, "", ""))
	if res == nil {
		t.Fatalf("publication failures must still report outcomes: %+v", d.Errors())
	}
	if !hasCode(d.Errors(), "sync.publish") {
		t.Errorf("want sync.publish error, got %+v", d.Errors())
	}
	if !hasCode(d, "sync.not-attempted") {
		t.Errorf("want sync.not-attempted warning for c, got %+v", d)
	}

	want := map[string]Outcome{"a": OutcomePublished, "b": OutcomeFailed, "c": OutcomeNotAttempted}
	for h, o := range want {
		if got := outcomes(res)[h]; got != o {
			t.Errorf("%s outcome = %s, want %s", h, got, o)
		}
	}
	if res.Host("b").RetiredPath != "" {
		t.Error("a restored swap must not report a retired path")
	}

	f.assertAt("a", "fp-2", "fp-2")
	f.assertAt("b", "fp-1", "fp-1")
	f.assertAt("c", "fp-1", "fp-1")
	f.assertNoDebris(stagingPrefix)
}

// TestMultiHostStateRenameFailureAtHostK (R-18): host k ends with the new tree
// and its older state file, which reads as stale. The swap is not rolled back.
func TestMultiHostStateRenameFailureAtHostK(t *testing.T) {
	f := newFleet(t, "a", "b", "c")
	f.publishAll("fp-1")

	stateB := filepath.Join(f.roots["b"], StateFileName)
	injectRename(t, func(_, newPath string) bool { return newPath == stateB })

	res, d := f.sync("fp-2", f.targets([]string{"a", "b", "c"}, "", ""))
	if res == nil {
		t.Fatalf("publication failures must still report outcomes: %+v", d.Errors())
	}
	if !hasCode(d.Errors(), "sync.state") {
		t.Errorf("want sync.state error, got %+v", d.Errors())
	}

	want := map[string]Outcome{"a": OutcomePublished, "b": OutcomeFailed, "c": OutcomeNotAttempted}
	for h, o := range want {
		if got := outcomes(res)[h]; got != o {
			t.Errorf("%s outcome = %s, want %s", h, got, o)
		}
	}

	f.assertAt("a", "fp-2", "fp-2")
	f.assertAt("b", "fp-2", "fp-1") // new tree, older state: stale
	f.assertAt("c", "fp-1", "fp-1")
}

// TestMultiHostUnrestorableSwapReportsRetiredPath: when the previous snapshot
// cannot be put back, the outcome names the surviving tree, and the next
// successful publication of that host removes it.
func TestMultiHostUnrestorableSwapReportsRetiredPath(t *testing.T) {
	f := newFleet(t, "a", "b")
	f.publishAll("fp-1")

	liveB := SkillsDir(f.roots["b"])
	injectRename(t, func(_, newPath string) bool { return newPath == liveB })

	res, d := f.sync("fp-2", f.targets([]string{"a", "b"}, "", ""))
	if res == nil || !d.HasErrors() {
		t.Fatalf("want a failed publication, got res=%+v", res)
	}
	hb := res.Host("b")
	if hb.Outcome != OutcomeFailed || hb.RetiredPath == "" {
		t.Fatalf("b = %+v, want failed with a retired path", hb)
	}
	if _, err := os.Stat(filepath.Join(hb.RetiredPath, "skill-fp-1", "SKILL.md")); err != nil {
		t.Errorf("previous tree not preserved at the reported path: %v", err)
	}
	if _, err := os.Stat(liveB); !os.IsNotExist(err) {
		t.Errorf("b should have no live swap unit, stat err = %v", err)
	}

	rename = os.Rename
	if _, d := f.sync("fp-3", f.targets([]string{"a", "b"}, "", "")); d.HasErrors() {
		t.Fatalf("recovery sync: %+v", d.Errors())
	}
	f.assertAt("b", "fp-3", "fp-3")
	f.assertNoDebris(retiredPrefix)
}

// TestDebrisCleanup (R-14): staging debris is removed at lock time even when
// the sync then fails; retired debris survives a failed sync and is removed
// only after that host publishes.
func TestDebrisCleanup(t *testing.T) {
	f := newFleet(t, "a", "b")
	f.publishAll("fp-1")

	for _, root := range f.roots {
		for _, name := range []string{stagingPrefix + "old", retiredPrefix + "old"} {
			if err := os.MkdirAll(filepath.Join(root, name, "x"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}

	if res, _ := f.sync("fp-2", f.targets([]string{"a", "b"}, "b", "")); res != nil {
		t.Fatal("sync should have failed preconditions")
	}
	f.assertNoDebris(stagingPrefix)
	for host, root := range f.roots {
		if _, err := os.Stat(filepath.Join(root, retiredPrefix+"old", "x")); err != nil {
			t.Errorf("%s: retired tree removed by a failed sync: %v", host, err)
		}
	}

	if _, d := f.sync("fp-3", f.targets([]string{"a", "b"}, "", "")); d.HasErrors() {
		t.Fatalf("sync: %+v", d.Errors())
	}
	f.assertNoDebris(retiredPrefix)
}

func TestDuplicateTargetIsAnError(t *testing.T) {
	f := newFleet(t, "a")
	res, d := f.sync("fp", f.targets([]string{"a", "a"}, "", ""))
	if res != nil || !hasCode(d.Errors(), "sync.duplicate-target") {
		t.Errorf("want sync.duplicate-target, got %+v", d.Errors())
	}
}

func TestNoTargetsIsAnError(t *testing.T) {
	_, d := Run(Request{Resolution: &resolve.Resolution{}, SvibeVersion: "1.0.0"})
	if !hasCode(d.Errors(), "sync.no-target") {
		t.Errorf("want sync.no-target, got %+v", d.Errors())
	}
}
