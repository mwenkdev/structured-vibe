package cli

import (
	"github.com/mwenkdev/structured-vibe/internal/buildinfo"
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/env"
	"github.com/mwenkdev/structured-vibe/internal/fingerprint"
	"github.com/mwenkdev/structured-vibe/internal/resolve"
)

// plan is the shared preparation for sync and status: load the environment,
// resolve, and compute the fingerprint of the inputs.
type plan struct {
	env         *env.Environment
	resolution  *resolve.Resolution
	fingerprint string
	// harnesses are the project's effective harnesses (D1).
	harnesses []string
}

// buildPlan resolves the environment and computes the input fingerprint.
// With no effective harness, it returns only the environment and an error.
func buildPlan(e *Env) (*plan, diag.Diagnostics) {
	d := e.baseDiags()

	environment, ed := env.LoadWithOptions(e.cwd(), env.Options{Manifest: e.manifest()})
	d.Extend(ed)
	if environment == nil || d.HasErrors() {
		return nil, d
	}

	harnesses, hd := effectiveHarnesses(environment, harnessRequiredWarnMigration)
	d.Extend(hd)
	if hd.HasErrors() {
		// Status still needs the project location to report undeclared drift.
		return &plan{env: environment}, d
	}

	resolution, rd := resolve.Resolve(resolve.Input{
		Packs:          environment.Packs,
		ProjectRoot:    environment.ProjectRoot,
		Home:           environment.Home,
		ExcludeRoots:   excludeRoots(environment.ProjectRoot),
		ExtraSkillDirs: extraSkillDirs(environment.ProjectRoot, environment.Home),
	})
	d.Extend(rd)
	if resolution == nil {
		return nil, d
	}

	fp, err := fingerprint.Compute(fingerprintInput(resolution))
	if err != nil {
		d.Errorf("plan.fingerprint", "", "cannot compute input fingerprint: %v", err)
		return nil, d
	}

	return &plan{
		env:         environment,
		resolution:  resolution,
		fingerprint: fp,
		harnesses:   harnesses,
	}, d
}

// fingerprintInput assembles everything that could change the snapshot.
func fingerprintInput(r *resolve.Resolution) fingerprint.Input {
	in := fingerprint.Input{
		SvibeVersion: buildinfo.Version,
		Scopes:       scopeNames(),
	}
	for _, p := range r.Packs {
		in.Packs = append(in.Packs, p.Scope+":"+p.Name+"@"+p.Version+":"+p.Root)
	}
	for _, s := range r.Skills {
		in.Skills = append(in.Skills, fingerprint.SkillInput{
			Name:  s.Name,
			Scope: s.Origin.Scope,
			Pack:  s.Origin.Pack,
			Dir:   s.Dir,
		})
	}
	return in
}
