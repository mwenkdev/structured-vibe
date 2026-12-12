package cli

import (
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
)

// projectHosts maps a project's harness names to host implementations.
//
// A valid harness this build does not implement yet (claude-code until
// sv-bj8.8) is returned in unsupported; callers decide how to report it
// (decision on sv-bj8.4: sync fails, status and init warn).
func projectHosts(e *Env, harnesses []string) (hosts []hostint.Host, unsupported []string) {
	if e.Hosts != nil {
		return e.Hosts, nil
	}
	for _, name := range harnesses {
		h, ok := hostint.Lookup(name)
		if !ok {
			unsupported = append(unsupported, name)
			continue
		}
		hosts = append(hosts, h)
	}
	return hosts, unsupported
}

// unsupportedHarness reports a declared harness this build cannot act on.
func unsupportedHarness(d *diag.Diagnostics, fatal bool, root, name string) {
	msg := "harness %q is declared in the project manifest, but this svibe does not " +
		"implement it yet"
	if fatal {
		d.Errorf("harness.unsupported", root, msg+"; nothing was published", name)
		return
	}
	d.Warnf("harness.unsupported", root, msg, name)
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
