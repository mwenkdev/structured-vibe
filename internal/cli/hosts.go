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
		var hosts []hostint.Host
		for _, h := range e.Hosts {
			hosts = append(hosts, e.withRunner(h))
		}
		return hosts, d
	}
	var hosts []hostint.Host
	for _, name := range harnesses {
		h, ok := e.lookupHost(name)
		if !ok {
			d.Errorf("harness.no-host", "", "internal error: harness %q has no host implementation", name)
			continue
		}
		hosts = append(hosts, h)
	}
	return hosts, d
}

// defaultClaudeRunner runs the claude CLI when Env.ClaudeRunner is nil; nil
// means the real executable. The package tests replace it so no test can
// change the machine's Claude Code configuration.
var defaultClaudeRunner hostint.ClaudeRunner

// defaultSvibePath is the svibe path the Claude Code hooks run when
// Env.SvibePath is empty; "" means the running executable. The package tests
// replace it, because the test binary is not named svibe.
var defaultSvibePath string

// withRunner gives a Claude Code host this command's claude runner and svibe
// path. Every host the commands use passes through it.
func (e *Env) withRunner(h hostint.Host) hostint.Host {
	cc, ok := h.(hostint.ClaudeCode)
	if !ok {
		return h
	}
	cc.Runner = e.ClaudeRunner
	if cc.Runner == nil {
		cc.Runner = defaultClaudeRunner
	}
	cc.Executable = e.SvibePath
	if cc.Executable == "" {
		cc.Executable = defaultSvibePath
	}
	return cc
}

// lookupHost is hostint.Lookup with this command's claude runner.
func (e *Env) lookupHost(name string) (hostint.Host, bool) {
	h, ok := hostint.Lookup(name)
	if !ok {
		return nil, false
	}
	return e.withRunner(h), true
}

// knownHosts is hostint.Known with this command's claude runner.
func (e *Env) knownHosts() []hostint.Host {
	var out []hostint.Host
	for _, h := range hostint.Known() {
		out = append(out, e.withRunner(h))
	}
	return out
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
