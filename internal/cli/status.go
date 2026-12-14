package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mwenkdev/structured-vibe/internal/buildinfo"
	"github.com/mwenkdev/structured-vibe/internal/cliout"
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/paths"
	"github.com/mwenkdev/structured-vibe/internal/sync"
)

// Snapshot states reported by status.
const (
	// stateCurrent means the published snapshot matches current inputs.
	stateCurrent = "current"
	// stateStale means inputs changed since the last sync. Staleness is
	// informational state, not command failure (architecture 14).
	stateStale = "stale"
	// stateMissing means nothing has been published yet.
	stateMissing = "missing"
	// stateInvalid means a snapshot exists but cannot be interpreted.
	stateInvalid = "invalid"
)

type statusResult struct {
	ProjectRoot  string `json:"project_root,omitempty"`
	ConfigHome   string `json:"config_home"`
	SnapshotRoot string `json:"snapshot_root,omitempty"`

	// State and the other OpenCode-specific top-level fields describe the
	// OpenCode snapshot. They are omitted when OpenCode is not an effective
	// harness (D11, R-16); consumers read Harnesses instead.
	State string `json:"state,omitempty"`
	// SkillCount is the number of skills the current resolution would publish.
	SkillCount int `json:"skill_count"`

	Fingerprint     string `json:"fingerprint"`
	SyncedAt        string `json:"synced_at,omitempty"`
	SyncedFrom      string `json:"synced_fingerprint,omitempty"`
	SvibeVersion    string `json:"svibe_version"`
	SnapshotVersion string `json:"snapshot_svibe_version,omitempty"`
	// VersionDrift means the snapshot was produced by a different svibe.
	// The CLI version is also the resolver/rules version.
	VersionDrift bool `json:"version_drift"`

	// SnapshotRelPath is the repo-relative path registered in skills.paths.
	SnapshotRelPath string `json:"snapshot_rel_path"`

	IntegrationInstalled *bool  `json:"integration_installed,omitempty"`
	IntegrationPath      string `json:"integration_path,omitempty"`
	Registered           *bool  `json:"snapshot_registered,omitempty"`

	// Harnesses holds one entry per effective harness (D11).
	Harnesses []statusHarness `json:"harnesses"`
}

// statusHarness is one harness's status.
type statusHarness struct {
	Name string `json:"name"`
	// State is current, stale, missing, or invalid.
	State           string `json:"state"`
	SnapshotRoot    string `json:"snapshot_root,omitempty"`
	SwapDir         string `json:"swap_dir,omitempty"`
	SyncedAt        string `json:"synced_at,omitempty"`
	SyncedFrom      string `json:"synced_fingerprint,omitempty"`
	SnapshotVersion string `json:"snapshot_svibe_version,omitempty"`
	VersionDrift    bool   `json:"version_drift"`

	IntegrationInstalled bool   `json:"integration_installed"`
	IntegrationPath      string `json:"integration_path,omitempty"`
	Registered           bool   `json:"registered"`
}

func (r *statusResult) openCodeOnly() bool {
	return len(r.Harnesses) == 1 && r.Harnesses[0].Name == hostint.OpenCodeName
}

func (r *statusResult) PrintHuman(w io.Writer) {
	if r.ProjectRoot != "" {
		fmt.Fprintf(w, "project:     %s\n", r.ProjectRoot)
	} else {
		fmt.Fprintln(w, "project:     (none: not inside a git repository)")
	}
	fmt.Fprintf(w, "config:      %s\n", r.ConfigHome)
	fmt.Fprintf(w, "svibe:       %s\n", r.SvibeVersion)

	if !r.openCodeOnly() {
		r.printHarnesses(w)
		return
	}

	fmt.Fprintf(w, "\nsnapshot:    %s\n", r.State)
	if r.SnapshotRoot != "" {
		fmt.Fprintf(w, "  path:      %s\n", r.SnapshotRoot)
	}
	fmt.Fprintf(w, "  skills:    %d resolved\n", r.SkillCount)
	fmt.Fprintf(w, "  inputs:    %s\n", short(r.Fingerprint))
	if r.SyncedFrom != "" {
		fmt.Fprintf(w, "  published: %s at %s\n", short(r.SyncedFrom), r.SyncedAt)
	}
	if r.VersionDrift {
		fmt.Fprintf(w, "  drift:     published by svibe %s\n", r.SnapshotVersion)
	}

	fmt.Fprintf(w, "\nintegration: ")
	if r.IntegrationInstalled != nil && *r.IntegrationInstalled {
		fmt.Fprintf(w, "installed (%s)\n", r.IntegrationPath)
	} else {
		fmt.Fprintln(w, "not installed - run \"svibe admin setup opencode\"")
	}
	fmt.Fprintf(w, "registered:  %v\n", r.Registered != nil && *r.Registered)

	printSyncHint(w, r.State)
}

// printHarnesses renders one block per harness, used whenever the project
// has a harness other than OpenCode (D11).
func (r *statusResult) printHarnesses(w io.Writer) {
	fmt.Fprintf(w, "skills:      %d resolved\n", r.SkillCount)
	fmt.Fprintf(w, "inputs:      %s\n", short(r.Fingerprint))

	hint := ""
	for _, h := range r.Harnesses {
		fmt.Fprintf(w, "\nharness:     %s\n", h.Name)
		fmt.Fprintf(w, "  snapshot:  %s\n", h.State)
		if h.SnapshotRoot != "" {
			fmt.Fprintf(w, "  path:      %s\n", h.SnapshotRoot)
		}
		if h.SyncedFrom != "" {
			fmt.Fprintf(w, "  published: %s at %s\n", short(h.SyncedFrom), h.SyncedAt)
		}
		if h.VersionDrift {
			fmt.Fprintf(w, "  drift:     published by svibe %s\n", h.SnapshotVersion)
		}
		if h.IntegrationInstalled {
			fmt.Fprintf(w, "  integration: installed (%s)\n", h.IntegrationPath)
		} else if administered(h.Name) {
			fmt.Fprintf(w, "  integration: not installed - run \"svibe admin setup %s\"\n", h.Name)
		} else {
			fmt.Fprintln(w, "  integration: not installed")
		}
		fmt.Fprintf(w, "  registered: %v\n", h.Registered)
		if hint == "" && (h.State == stateStale || h.State == stateMissing) {
			hint = h.State
		}
	}
	printSyncHint(w, hint)
}

// administered reports whether "svibe admin setup" can install the named
// host's integration, so status only suggests commands that exist.
func administered(name string) bool {
	for _, h := range hostint.Administered() {
		if h.Name() == name {
			return true
		}
	}
	return false
}

func printSyncHint(w io.Writer, state string) {
	switch state {
	case stateStale:
		fmt.Fprintln(w, "\nRun \"svibe sync\" to republish.")
	case stateMissing:
		fmt.Fprintln(w, "\nRun \"svibe sync\" to publish the snapshot.")
	}
}

func runStatus(e *Env, args []string) error {
	fs := newFlagSet("status", e.Stderr)
	asJSON := fs.Bool("json", false, "emit machine-readable JSON on stdout")

	rest, err := parseMixed(fs, args)
	if err != nil {
		return &ExitError{Code: 2}
	}
	if len(rest) > 0 {
		fmt.Fprintln(e.Stderr, "svibe: status takes no positional arguments")
		return &ExitError{Code: 2}
	}

	out := cliout.New(e.Stdout, e.Stderr, *asJSON)

	p, d := buildPlan(e)
	if p == nil || d.HasErrors() {
		if p != nil {
			d.Extend(undeclaredDrift(e.knownHosts(), p.env.ProjectRoot, p.env.ConfigHome, p.harnesses))
		}
		out.Emit(false, d, nil)
		return Failure
	}

	res := &statusResult{
		ProjectRoot:     p.env.ProjectRoot,
		ConfigHome:      p.env.ConfigHome,
		SkillCount:      len(p.resolution.Skills),
		Fingerprint:     p.fingerprint,
		SvibeVersion:    buildinfo.Version,
		SnapshotRelPath: paths.OpenCodeSkillsRelPath,
		Harnesses:       []statusHarness{},
	}

	hosts, hd := projectHosts(e, p.harnesses)
	d.Extend(hd)
	if hd.HasErrors() {
		out.Emit(false, d, nil)
		return Failure
	}
	for _, h := range hosts {
		root := h.SnapshotRoot(p.env.ProjectRoot, p.env.ConfigHome)
		snap := evaluateSnapshot(root, h.SwapUnit(), p.fingerprint)
		st := h.Status(p.env.ProjectRoot, p.env.Home)
		d.Extend(st.Diagnostics)

		sh := statusHarness{
			Name:                 h.Name(),
			State:                snap.State,
			SnapshotRoot:         root,
			SyncedAt:             snap.SyncedAt,
			SyncedFrom:           snap.SyncedFrom,
			SnapshotVersion:      snap.SnapshotVersion,
			VersionDrift:         snap.VersionDrift,
			IntegrationInstalled: st.IntegrationInstalled,
			IntegrationPath:      st.IntegrationPath,
			Registered:           st.Registered,
		}
		if root != "" {
			sh.SwapDir = filepath.Join(root, h.SwapUnit())
		}
		res.Harnesses = append(res.Harnesses, sh)

		// The top-level fields keep describing OpenCode when it is effective.
		if h.Name() != hostint.OpenCodeName {
			continue
		}
		res.SnapshotRoot = root
		res.State = snap.State
		res.SyncedAt = snap.SyncedAt
		res.SyncedFrom = snap.SyncedFrom
		res.SnapshotVersion = snap.SnapshotVersion
		res.VersionDrift = snap.VersionDrift
		installed, registered := st.IntegrationInstalled, st.Registered
		res.IntegrationInstalled = &installed
		res.IntegrationPath = st.IntegrationPath
		res.Registered = &registered
	}

	d.Extend(undeclaredDrift(e.knownHosts(), p.env.ProjectRoot, p.env.ConfigHome, p.harnesses))

	// Staleness is informational state, not command failure.
	if !out.Emit(!d.HasErrors(), d, res) {
		return Failure
	}
	return nil
}

// undeclaredDrift warns about a host this project does not declare but that
// still has a registration or a published snapshot here (D12). Status only
// reports it; removal is always the explicit "svibe init --remove-harness".
// A snapshot root holding only a lock file is not drift (R-11).
func undeclaredDrift(known []hostint.Host, projectRoot, configHome string, effective []string) diag.Diagnostics {
	var d diag.Diagnostics
	if projectRoot == "" {
		return d
	}
	for _, h := range known {
		if contains(effective, h.Name()) {
			continue
		}
		fix := fmt.Sprintf("run \"svibe init --remove-harness %s\"", h.Name())
		if h.HasRegistration(projectRoot) {
			d.Warnf("status.undeclared-registration", projectRoot,
				"this repository registers the %s snapshot, but %s is not a declared "+
					"harness; %s to deactivate it", h.Name(), h.Name(), fix)
		}
		root := h.SnapshotRoot(projectRoot, configHome)
		if sync.Published(root, h.SwapUnit()) {
			d.Warnf("status.undeclared-snapshot", filepath.Join(root, h.SwapUnit()),
				"a published %s snapshot remains, but %s is not a declared harness; %s "+
					"to remove it", h.Name(), h.Name(), fix)
		}
	}
	return d
}

// snapshotInfo is the classification of one published snapshot.
type snapshotInfo struct {
	State           string
	SyncedAt        string
	SyncedFrom      string
	SnapshotVersion string
	VersionDrift    bool
}

// evaluateSnapshot classifies a published snapshot against current inputs.
func evaluateSnapshot(root, swapUnit, want string) snapshotInfo {
	if root == "" {
		return snapshotInfo{State: stateMissing}
	}

	if _, err := os.Stat(filepath.Join(root, swapUnit)); err != nil {
		return snapshotInfo{State: stateMissing}
	}

	state, err := sync.ReadState(root)
	if err != nil {
		// Skills are published but no readable state file describes them,
		// so freshness cannot be established.
		return snapshotInfo{State: stateInvalid}
	}

	info := snapshotInfo{
		SyncedAt:        state.SyncedAt,
		SyncedFrom:      state.Fingerprint,
		SnapshotVersion: state.SvibeVersion,
		VersionDrift:    state.SvibeVersion != buildinfo.Version,
	}

	switch {
	case state.Fingerprint == "":
		info.State = stateInvalid
	case state.Fingerprint != want:
		info.State = stateStale
	case info.VersionDrift:
		// The CLI version is the rules version: identical inputs can resolve
		// differently under a different svibe, so drift means stale.
		info.State = stateStale
	default:
		info.State = stateCurrent
	}
	return info
}
