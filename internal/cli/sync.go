package cli

import (
	"fmt"
	"io"

	"github.com/mwenkdev/structured-vibe/internal/buildinfo"
	"github.com/mwenkdev/structured-vibe/internal/cliout"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/sync"
)

type syncResult struct {
	SnapshotRoot string `json:"snapshot_root"`
	SkillsDir    string `json:"skills_dir"`
	SkillCount   int    `json:"skill_count"`
	Fingerprint  string `json:"fingerprint"`
	SyncedAt     string `json:"synced_at"`
	// RestartRequired is always true: the host memoizes skill discovery at
	// startup and never hot-reloads it.
	RestartRequired bool `json:"restart_required"`
}

func (r *syncResult) PrintHuman(w io.Writer) {
	fmt.Fprintf(w, "synced %d skill(s)\n", r.SkillCount)
	fmt.Fprintf(w, "  %s\n", r.SkillsDir)
	fmt.Fprintf(w, "  fingerprint %s\n", short(r.Fingerprint))
	fmt.Fprintln(w, "\nRestart OpenCode to pick up these skills.")
	fmt.Fprintln(w, "OpenCode reads skills once at startup and does not reload them.")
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

	p, d := buildPlan(e)
	if p == nil || d.HasErrors() {
		out.Emit(false, d, nil)
		return Failure
	}

	home := p.env.Home
	hosts := projectHosts(e, p.env.ProjectRoot)

	var targets []sync.Target
	for _, h := range hosts {
		root := h.SnapshotRoot(p.env.ProjectRoot, p.env.ConfigHome)
		if root == "" {
			d.Errorf("sync.no-target", "", "cannot determine where to publish the snapshot")
			out.Emit(false, d, nil)
			return Failure
		}
		targets = append(targets, sync.Target{
			Name:         h.Name(),
			SnapshotRoot: root,
			SwapUnit:     h.SwapUnit(),
			Verify:       hostVerifier(e, h, home),
			Stage:        h.StageSnapshot,
		})
	}

	// A project-scope skills.paths replaces rather than merges with a global
	// one, so tell the user before their global skills quietly disappear.
	if hasHost(hosts, hostint.OpenCodeName) {
		d.Extend(hostint.CheckGlobalSkillsPathsShadowed(home, p.env.ProjectRoot))
	}

	res, sd := sync.Run(sync.Request{
		Targets:      targets,
		Resolution:   p.resolution,
		Fingerprint:  p.fingerprint,
		SvibeVersion: buildinfo.Version,
	})
	d.Extend(sd)
	// A publication failure still returns per-host outcomes; rendering them
	// is the D11 harnesses array (sv-bj8.4). Until then the diagnostics name
	// the failed and unattempted hosts.
	if res == nil || sd.HasErrors() {
		out.Emit(false, d, nil)
		return Failure
	}

	result := &syncResult{
		SkillCount:      res.SkillCount,
		Fingerprint:     res.Fingerprint,
		SyncedAt:        res.SyncedAt,
		RestartRequired: true,
	}
	if oc := res.Host(hostint.OpenCodeName); oc != nil {
		result.SnapshotRoot = oc.SnapshotRoot
		result.SkillsDir = oc.SwapDir
	}

	if !out.Emit(!d.HasErrors(), d, result) {
		return Failure
	}
	return nil
}

func short(fp string) string {
	if len(fp) > 12 {
		return fp[:12]
	}
	return fp
}
