package cli

import (
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
)

// projectHosts maps a project's harness names to host implementations.
//
// Every valid harness has a host (pack.KnownHarnesses matches hostint.Known,
// which a test guards), so a name without one is an internal error.
func projectHosts(e *Env, harnesses []string) ([]hostint.Host, diag.Diagnostics) {
	var d diag.Diagnostics
	if e.Hosts != nil {
		return e.Hosts, d
	}
	var hosts []hostint.Host
	for _, name := range harnesses {
		h, ok := hostint.Lookup(name)
		if !ok {
			d.Errorf("harness.no-host", "", "internal error: harness %q has no host implementation", name)
			continue
		}
		hosts = append(hosts, h)
	}
	return hosts, d
}

// hasHost reports whether hosts includes the named host.
func hasHost(hosts []hostint.Host, name string) bool {
	for _, h := range hosts {
		if h.Name() == name {
			return true
		}
	}
	return false
}

// hostVerifier returns a host's sync precondition, applying the test
// override for OpenCode.
func hostVerifier(e *Env, h hostint.Host, home string) func() diag.Diagnostics {
	if h.Name() == hostint.OpenCodeName && e.VerifyIntegration != nil {
		return e.VerifyIntegration
	}
	return func() diag.Diagnostics { return h.VerifyIntegration(home) }
}
