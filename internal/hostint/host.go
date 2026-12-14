package hostint

import (
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/resolve"
)

// Host is the per-host plumbing svibe's commands share (multi-host spec D9).
//
// It covers exactly what the commands need from a host today: the snapshot
// layout, integration install/verify/remove, project registration and
// deactivation, undeclared-registration detection, and status.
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
	// StageSnapshot writes the host's publish layout into dir, which exists
	// and is empty. dir is a staging directory; ctx.SwapDir is where it will
	// be published.
	StageSnapshot(dir string, ctx PublishContext) diag.Diagnostics

	// VerifyIntegration reports whether the host's machine-level integration
	// is usable. An error is a hard sync failure (architecture 13.4).
	VerifyIntegration(home string) diag.Diagnostics
	// InstallIntegration installs or refreshes the machine-level
	// integration, reporting whether anything changed.
	InstallIntegration(configHome, home string) (path string, changed bool, d diag.Diagnostics)
	// IntegrationInstalled reports whether the integration is present. A host
	// that cannot tell returns true, so that callers go on to install or
	// remove it and report why that fails.
	IntegrationInstalled(home string) bool
	// RemoveIntegration deletes the svibe-owned machine-level integration
	// and nothing else (D4). path is where it was expected; removed reports
	// whether anything was deleted. A missing integration is a no-op success.
	RemoveIntegration(home string) (path string, removed bool, d diag.Diagnostics)

	// Register points the host at this project's snapshot. configPath is the
	// host file that holds the registration, or "" when nothing was
	// registered; changed reports whether this call modified it.
	Register(projectRoot string) (configPath string, changed bool, d diag.Diagnostics)
	// Deactivate removes this project's svibe registration from the host,
	// leaving every other host setting alone (D12). It is idempotent. When
	// the host side cannot be undone it returns a warning naming the exact
	// manual steps, never an error: the manifest is the source of truth.
	Deactivate(projectRoot string) (configPath string, changed bool, d diag.Diagnostics)
	// HasRegistration reports whether the project's host configuration
	// registers the svibe snapshot, declared or not. Status uses it to report
	// undeclared registrations (D12 drift).
	HasRegistration(projectRoot string) bool

	// Status reports the host-specific facts status prints for a project.
	Status(projectRoot, home string) Status
}

// PublishContext is what a host needs to lay out one snapshot.
type PublishContext struct {
	// Skills are the resolved winning skills, in resolution order.
	Skills []resolve.Resolved
	// ProjectRoot is the Git root, or "" outside a project.
	ProjectRoot string
	// PackName is the project pack's name.
	PackName string
	// SwapDir is the absolute path the staged swap unit is published to.
	SwapDir string
	// SvibeVersion is the running svibe version.
	SvibeVersion string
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

// Known returns every host svibe implements, in name order. Every valid
// harnesses: entry (pack.KnownHarnesses) has one.
func Known() []Host {
	return []Host{ClaudeCode{}, OpenCode{}}
}

// Administered returns the hosts whose machine-level integration "svibe
// admin" installs, in name order.
func Administered() []Host {
	return []Host{ClaudeCode{}, OpenCode{}}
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
