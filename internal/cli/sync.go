package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mwenkdev/structured-vibe/internal/buildinfo"
	"github.com/mwenkdev/structured-vibe/internal/cliout"
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/env"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/pack"
	"github.com/mwenkdev/structured-vibe/internal/resolve"
	"github.com/mwenkdev/structured-vibe/internal/scope"
	"github.com/mwenkdev/structured-vibe/internal/sync"
)

type syncResult struct {
	// The OpenCode-specific fields are omitted when OpenCode is not an
	// effective harness (D11, R-16); consumers read Harnesses instead.
	SnapshotRoot string `json:"snapshot_root,omitempty"`
	SkillsDir    string `json:"skills_dir,omitempty"`
	SkillCount   int    `json:"skill_count"`
	Fingerprint  string `json:"fingerprint"`
	SyncedAt     string `json:"synced_at"`
	// RestartRequired is true whenever OpenCode is published: the host
	// memoizes skill discovery at startup and never hot-reloads it.
	RestartRequired *bool `json:"restart_required,omitempty"`
	// Harnesses holds one entry per effective harness, in publication order,
	// with its D10 publication outcome.
	Harnesses []syncHarness `json:"harnesses"`
}

// syncHarness is one harness's publication outcome.
type syncHarness struct {
	Name         string `json:"name"`
	Outcome      string `json:"outcome"`
	SnapshotRoot string `json:"snapshot_root"`
	SwapDir      string `json:"swap_dir"`
	// RetiredPath names the only surviving copy of the previous snapshot
	// when publication failed and it could not be restored.
	RetiredPath string `json:"retired_path,omitempty"`
}

func (r *syncResult) complete() bool {
	for _, h := range r.Harnesses {
		if h.Outcome != string(sync.OutcomePublished) {
			return false
		}
	}
	return true
}

// openCodeOnly reports whether OpenCode is the only harness, in which case
// human output keeps its original form (D11).
func (r *syncResult) openCodeOnly() bool {
	return len(r.Harnesses) == 1 && r.Harnesses[0].Name == hostint.OpenCodeName
}

func (r *syncResult) PrintHuman(w io.Writer) {
	if !r.complete() {
		fmt.Fprintln(w, "sync did not complete:")
		for _, h := range r.Harnesses {
			fmt.Fprintf(w, "  %-12s %s\n", h.Name, strings.ReplaceAll(h.Outcome, "_", " "))
			if h.RetiredPath != "" {
				fmt.Fprintf(w, "    previous snapshot preserved at %s\n", h.RetiredPath)
			}
		}
		fmt.Fprintln(w, "\nRe-run \"svibe sync\" to publish the rest.")
		return
	}

	fmt.Fprintf(w, "synced %d skill(s)\n", r.SkillCount)
	if r.openCodeOnly() {
		fmt.Fprintf(w, "  %s\n", r.SkillsDir)
	} else {
		for _, h := range r.Harnesses {
			fmt.Fprintf(w, "  %s: %s\n", h.Name, h.SwapDir)
		}
	}
	fmt.Fprintf(w, "  fingerprint %s\n", short(r.Fingerprint))
	if r.RestartRequired != nil && *r.RestartRequired {
		fmt.Fprintln(w, "\nRestart OpenCode to pick up these skills.")
		fmt.Fprintln(w, "OpenCode reads skills once at startup and does not reload them.")
	}
}

func runSync(e *Env, args []string) error {
	fs := newFlagSet("sync", e.Stderr)
	asJSON := fs.Bool("json", false, "emit machine-readable JSON on stdout")

	rest, err := parseMixed(fs, args)
	if err != nil {
		return &ExitError{Code: 2}
	}
	if len(rest) > 0 {
		fmt.Fprintln(e.Stderr, "svibe: sync takes no positional arguments")
		return &ExitError{Code: 2}
	}

	out := cliout.New(e.Stdout, e.Stderr, *asJSON)
	result, d := syncProject(e)
	if result == nil {
		out.Emit(false, d, nil)
		return Failure
	}
	if !out.Emit(!d.HasErrors(), d, result) {
		return Failure
	}
	return nil
}

// syncPlannedHook runs after sync has planned and before it takes any lock.
// Tests set it to change the project in between; production leaves it nil.
var syncPlannedHook func()

// syncProject runs the sync transaction for the effective harnesses and
// returns its result. The result is nil when sync failed before publication;
// a failed publication still reports every host's outcome (D10, D11). init
// reuses it to publish before registering Claude Code (D3).
func syncProject(e *Env) (*syncResult, diag.Diagnostics) {
	p, d := buildPlan(e)
	if p == nil || d.HasErrors() {
		return nil, d
	}

	home := p.env.Home
	hosts, hd := projectHosts(e, p.harnesses)
	d.Extend(hd)
	if hd.HasErrors() {
		return nil, d
	}
	packName := projectPackName(p)

	var targets []sync.Target
	for _, h := range hosts {
		root := h.SnapshotRoot(p.env.ProjectRoot, p.env.ConfigHome)
		if root == "" {
			d.Errorf("sync.no-target", "", "cannot determine where to publish the snapshot")
			return nil, d
		}
		targets = append(targets, sync.Target{
			Name:         h.Name(),
			SnapshotRoot: root,
			SwapUnit:     h.SwapUnit(),
			Verify:       hostVerifier(e, h, home),
			Stage:        stager(h, p.env.ProjectRoot, packName, filepath.Join(root, h.SwapUnit())),
		})
	}

	// A project-scope skills.paths replaces rather than merges with a global
	// one, so tell the user before their global skills quietly disappear.
	if hasHost(hosts, hostint.OpenCodeName) {
		d.Extend(hostint.CheckGlobalSkillsPathsShadowed(home, p.env.ProjectRoot))
	}

	if syncPlannedHook != nil {
		syncPlannedHook()
	}

	res, sd := sync.Run(sync.Request{
		Targets:      targets,
		Recheck:      func() diag.Diagnostics { return recheckHarnesses(e, p) },
		Resolution:   p.resolution,
		Fingerprint:  p.fingerprint,
		SvibeVersion: buildinfo.Version,
	})
	d.Extend(sd)
	if res == nil {
		return nil, d
	}

	// A failed publication still reports every host's outcome (D10, D11).
	result := &syncResult{
		SkillCount:  res.SkillCount,
		Fingerprint: res.Fingerprint,
		SyncedAt:    res.SyncedAt,
	}
	for _, h := range res.Hosts {
		result.Harnesses = append(result.Harnesses, syncHarness{
			Name:         h.Host,
			Outcome:      string(h.Outcome),
			SnapshotRoot: h.SnapshotRoot,
			SwapDir:      h.SwapDir,
			RetiredPath:  h.RetiredPath,
		})
	}
	if oc := res.Host(hostint.OpenCodeName); oc != nil {
		result.SnapshotRoot = oc.SnapshotRoot
		result.SkillsDir = oc.SwapDir
		// Only a published OpenCode snapshot needs a host restart.
		restart := oc.Outcome == sync.OutcomePublished
		result.RestartRequired = &restart
	}
	return result, d
}

// recheckHarnesses fails when the project's effective harnesses are no longer
// the ones p was planned for. Sync calls it with every target locked, and init
// --remove-harness changes the list only under the removed harness's lock, so
// a removed harness cannot be published again (D10, D12).
func recheckHarnesses(e *Env, p *plan) diag.Diagnostics {
	var d diag.Diagnostics
	environment, ed := env.LoadWithOptions(e.cwd(), env.Options{Manifest: e.manifest()})
	if environment == nil || ed.HasErrors() {
		d.Extend(ed.Errors())
		d.Errorf("sync.recheck", p.env.ProjectRoot,
			"cannot re-read the project after locking it; nothing was published")
		return d
	}
	// An error here means no harness is left, which is a change too.
	now, _ := effectiveHarnesses(environment, harnessRequired)
	if !sameSet(now, p.harnesses) {
		d.Errorf("sync.harnesses-changed", p.env.ProjectRoot,
			"the project's harnesses changed while this sync was starting, so nothing was "+
				"published; run \"svibe sync\" again")
	}
	return d
}

// sameSet reports whether a and b hold the same names in any order.
func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// stager adapts a host's layout to the sync transaction's staging step.
func stager(h hostint.Host, projectRoot, packName, swapDir string) func(string, []resolve.Resolved) diag.Diagnostics {
	return func(dir string, skills []resolve.Resolved) diag.Diagnostics {
		return h.StageSnapshot(dir, hostint.PublishContext{
			Skills:       skills,
			ProjectRoot:  projectRoot,
			PackName:     packName,
			SwapDir:      swapDir,
			SvibeVersion: buildinfo.Version,
		})
	}
}

// projectPackName is the project pack's name, or the name init would give it
// when the project has no pack (a legacy OpenCode project).
func projectPackName(p *plan) string {
	for _, pk := range p.env.Packs {
		if pk.Scope == scope.Project {
			return pk.Manifest.Name
		}
	}
	if p.env.ProjectRoot == "" {
		return ""
	}
	return pack.DeriveName(filepath.Base(p.env.ProjectRoot))
}

func short(fp string) string {
	if len(fp) > 12 {
		return fp[:12]
	}
	return fp
}
