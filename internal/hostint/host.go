package hostint

import (
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/resolve"
)

// Host is the per-host plumbing svibe's commands share (multi-host spec D9).
//
// It covers exactly what the commands need from a host today. Deactivation,
// "admin remove", and detection of undeclared registrations join it when
// they are implemented (sv-bj8.6), not before.
type Host interface {
	// Name is the host's manifest and command-line name, for example
	// "opencode".
	Name() string

	// SnapshotRoot is the directory holding this host's swap unit, sync
	// state and sync lock. Inside a Git repository it is repo-local; outside
	// one it falls back to the user config root (architecture 13.2). It is
	// "" when neither is available.
	SnapshotRoot(projectRoot, configHome string) string
	// SwapUnit is the directory inside SnapshotRoot that sync replaces as a
	// whole on publication.
	SwapUnit() string
	// StageSnapshot writes the host's publish layout for the resolved skills
	// into dir, which exists and is empty.
	StageSnapshot(dir string, skills []resolve.Resolved) diag.Diagnostics

	// VerifyIntegration reports whether the host's machine-level integration
	// is usable. An error is a hard sync failure (architecture 13.4).
	VerifyIntegration(home string) diag.Diagnostics
	// InstallIntegration installs or refreshes the machine-level
	// integration, reporting whether anything changed.
	InstallIntegration(configHome, home string) (path string, changed bool, d diag.Diagnostics)
	// IntegrationInstalled reports whether the integration is present.
	IntegrationInstalled(home string) bool

	// Register points the host at this project's snapshot. configPath is the
	// host file that holds the registration; changed reports whether this
	// call modified it.
	Register(projectRoot string) (configPath string, changed bool, d diag.Diagnostics)

	// Status reports the host-specific facts status prints for a project.
	Status(projectRoot, home string) Status
}

// Status is a host's contribution to "svibe status".
type Status struct {
	IntegrationInstalled bool
	// IntegrationPath is where the integration is expected; "" when the home
	// directory is unknown.
	IntegrationPath string
	// Registered reports whether the project registration points the host at
	// the snapshot. It is meaningful only inside a project.
	Registered bool
	// Diagnostics are the warnings status reports for this host.
	Diagnostics diag.Diagnostics
}

// Known returns every host integration svibe can install, in name order.
func Known() []Host {
	return []Host{OpenCode{}}
}

// Lookup returns the known host with the given name.
func Lookup(name string) (Host, bool) {
	for _, h := range Known() {
		if h.Name() == name {
			return h, true
		}
	}
	return nil, false
}
