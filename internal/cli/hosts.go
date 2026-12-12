package cli

import (
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
)

// projectHosts returns the hosts the project commands (sync, status, init)
// act on for the project at projectRoot.
//
// Until the harnesses: manifest field lands (sv-bj8.4), every project uses
// OpenCode, so this is a fixed [opencode]. sv-bj8.4 replaces this body with
// effective-harness resolution; callers do not change.
func projectHosts(e *Env, projectRoot string) []hostint.Host {
	_ = projectRoot // used by effective-harness resolution (sv-bj8.4)
	if e.Hosts != nil {
		return e.Hosts
	}
	return []hostint.Host{hostint.OpenCode{}}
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
