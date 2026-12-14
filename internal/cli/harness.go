package cli

import (
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/env"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/scope"
)

// harnessCheck controls what effectiveHarnesses reports beyond the list.
type harnessCheck int

const (
	// harnessRequired fails when a project has no harness (resolve,
	// validate, advise).
	harnessRequired harnessCheck = iota
	// harnessRequiredWarnMigration also warns when a legacy project has not
	// recorded its harness yet (sync, status; H-07).
	harnessRequiredWarnMigration
)

// effectiveHarnesses returns the harnesses a project command acts on
// (multi-host spec D1, H-08).
//
// Inside Git: the project manifest's harnesses: field when present; else
// [opencode] when there is legacy OpenCode evidence; else an error, also when
// there is no project pack at all. Outside Git there is no project and the
// OpenCode fallback applies unchanged.
//
// It never writes the manifest: only init records the field (H-07).
func effectiveHarnesses(environment *env.Environment, check harnessCheck) ([]string, diag.Diagnostics) {
	var d diag.Diagnostics
	root := environment.ProjectRoot
	if root == "" {
		return []string{hostint.OpenCodeName}, d
	}

	var declared bool
	for _, p := range environment.Packs {
		if p.Scope == scope.Project && p.Manifest.HarnessesDeclared() {
			declared = true
			if len(p.Manifest.Harnesses) > 0 {
				return p.Manifest.Harnesses, d
			}
			break
		}
	}

	if !declared && hostint.HasLegacyEvidence(root) {
		if check == harnessRequiredWarnMigration {
			d.Warnf("harness.migration-needed", root,
				"this project uses OpenCode but does not record it; run \"svibe init\" "+
					"to add \"harnesses: [opencode]\" to the project manifest")
		}
		return []string{hostint.OpenCodeName}, d
	}

	d.Errorf("harness.none-configured", root,
		"no harness configured; run \"svibe init --add-harness <name>\"")
	return nil, d
}
