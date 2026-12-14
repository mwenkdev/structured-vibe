package cli

import (
	"fmt"
	"io"
	"sort"

	"github.com/mwenkdev/structured-vibe/internal/buildinfo"
	"github.com/mwenkdev/structured-vibe/internal/cliout"
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/paths"
)

// hostTargets returns the names of the host integrations svibe can install
// (hostint.Administered), so "admin update" with no target iterates them rather than
// special-casing one name. These are machine-level known hosts, not a
// project's harnesses.
func hostTargets() []string {
	var out []string
	for _, h := range hostint.Administered() {
		out = append(out, h.Name())
	}
	return out
}

type adminResult struct {
	Action  string            `json:"action"`
	Targets []adminTargetInfo `json:"targets"`
	Version string            `json:"svibe_version"`
}

type adminTargetInfo struct {
	Host string `json:"host"`
	// Installed reports whether the integration is present after the command.
	// When Failed is set it is also true if svibe cannot tell.
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
	// Changed reports whether this invocation modified the installation.
	Changed bool `json:"changed"`
	// Skipped reports that the target was not installed, so update left it
	// alone rather than installing it implicitly.
	Skipped bool `json:"skipped"`
	// Removed reports that remove deleted the integration.
	Removed bool `json:"removed"`
	// Failed reports that the action failed for this target; the envelope's
	// errors say why.
	Failed bool `json:"failed"`
}

func (r *adminResult) PrintHuman(w io.Writer) {
	if r.Action == "remove" {
		r.printRemove(w)
		return
	}
	for _, t := range r.Targets {
		switch {
		case t.Failed:
			r.printFailed(w, t)
		case t.Skipped:
			fmt.Fprintf(w, "%s: not installed, skipped\n", t.Host)
			fmt.Fprintf(w, "  run \"svibe admin setup %s\" to install it\n", t.Host)
		case t.Changed:
			fmt.Fprintf(w, "%s: installed %s\n", t.Host, t.Path)
		default:
			fmt.Fprintf(w, "%s: already current (%s)\n", t.Host, t.Path)
		}
	}
	if r.Action != "setup" {
		return
	}
	for _, t := range r.Targets {
		switch {
		case t.Failed || !t.Installed:
		case t.Host == hostint.OpenCodeName:
			fmt.Fprintln(w, "\nRestart OpenCode to load the integration.")
		case t.Host == hostint.ClaudeCodeName:
			fmt.Fprintln(w, "\nNew Claude Code sessions run the svibe hooks; restart any open session.")
		}
	}
}

// printFailed reports a target whose action failed. The reason is already on
// stderr.
func (r *adminResult) printFailed(w io.Writer, t adminTargetInfo) {
	fmt.Fprintf(w, "%s: %s failed\n", t.Host, r.Action)
}

// printRemove reports admin remove, stating its machine-wide effect (D4).
func (r *adminResult) printRemove(w io.Writer) {
	for _, t := range r.Targets {
		switch {
		case t.Failed:
			r.printFailed(w, t)
		case t.Removed:
			fmt.Fprintf(w, "%s: removed %s\n", t.Host, t.Path)
		default:
			fmt.Fprintf(w, "%s: not installed, nothing to remove\n", t.Host)
		}
	}
	for _, t := range r.Targets {
		if t.Failed {
			continue
		}
		fmt.Fprintf(w, "\nRemoval is machine-wide: every repository on this machine loses %s "+
			"capability warnings until \"svibe admin setup %s\" is run again. Project "+
			"registrations and snapshots are untouched; use \"svibe init --remove-harness %s\" "+
			"in a repository to deactivate it there.\n", t.Host, t.Host, t.Host)
	}
}

func runAdmin(e *Env, args []string) error {
	if len(args) == 0 {
		fmt.Fprintln(e.Stderr, "svibe: admin requires a subcommand: setup, update, or remove")
		return &ExitError{Code: 2}
	}

	switch args[0] {
	case "setup":
		return runAdminSetup(e, args[1:])
	case "update":
		return runAdminUpdate(e, args[1:])
	case "remove":
		return runAdminRemove(e, args[1:])
	default:
		fmt.Fprintf(e.Stderr, "svibe: unknown admin subcommand %q\n", args[0])
		return &ExitError{Code: 2}
	}
}

// runAdminSetup installs a host integration. A target is required: setup is a
// deliberate act, not something to spray across every known host.
func runAdminSetup(e *Env, args []string) error {
	fs := newFlagSet("admin setup", e.Stderr)
	asJSON := fs.Bool("json", false, "emit machine-readable JSON on stdout")

	rest, err := parseMixed(fs, args)
	if err != nil {
		return &ExitError{Code: 2}
	}

	out := cliout.New(e.Stdout, e.Stderr, *asJSON)
	d := e.baseDiags()

	targets, terr := resolveTargets(rest, true)
	if terr != nil {
		fmt.Fprintln(e.Stderr, "svibe:", terr)
		return &ExitError{Code: 2}
	}

	configHome, cerr := paths.ConfigHome()
	if cerr != nil {
		d.Errorf("admin.config-home", "", "cannot determine configuration root: %v", cerr)
		out.Emit(false, d, nil)
		return Failure
	}

	res := &adminResult{Action: "setup", Version: buildinfo.Version}
	home := homeDir()

	for _, host := range targets {
		info, hd := installHost(e, host, configHome, home)
		d.Extend(hd)
		res.Targets = append(res.Targets, info)
	}

	if !out.Emit(!d.HasErrors(), d, res) {
		return Failure
	}
	return nil
}

// runAdminUpdate refreshes installed host integrations.
//
// With no target it updates every installed integration. Named or not, a host
// that is not installed is skipped: update means "bring what I have in line
// with this release", and installing is admin setup's job (D4).
func runAdminUpdate(e *Env, args []string) error {
	fs := newFlagSet("admin update", e.Stderr)
	asJSON := fs.Bool("json", false, "emit machine-readable JSON on stdout")

	rest, err := parseMixed(fs, args)
	if err != nil {
		return &ExitError{Code: 2}
	}

	out := cliout.New(e.Stdout, e.Stderr, *asJSON)
	d := e.baseDiags()

	targets, terr := resolveTargets(rest, false)
	if terr != nil {
		fmt.Fprintln(e.Stderr, "svibe:", terr)
		return &ExitError{Code: 2}
	}

	configHome, cerr := paths.ConfigHome()
	if cerr != nil {
		d.Errorf("admin.config-home", "", "cannot determine configuration root: %v", cerr)
		out.Emit(false, d, nil)
		return Failure
	}

	res := &adminResult{Action: "update", Version: buildinfo.Version}
	home := homeDir()

	for _, host := range targets {
		if !hostInstalled(e, host, home) {
			res.Targets = append(res.Targets, adminTargetInfo{Host: host, Skipped: true})
			continue
		}
		info, hd := installHost(e, host, configHome, home)
		d.Extend(hd)
		res.Targets = append(res.Targets, info)
	}

	if !out.Emit(!d.HasErrors(), d, res) {
		return Failure
	}
	return nil
}

// runAdminRemove deletes host integrations (D4). A target is required, like
// setup. It removes only the svibe-owned machine-level integration and never
// touches a project's registration or snapshot (that is init
// --remove-harness, D12). Removing what is not installed is a no-op success.
func runAdminRemove(e *Env, args []string) error {
	fs := newFlagSet("admin remove", e.Stderr)
	asJSON := fs.Bool("json", false, "emit machine-readable JSON on stdout")

	rest, err := parseMixed(fs, args)
	if err != nil {
		return &ExitError{Code: 2}
	}

	out := cliout.New(e.Stdout, e.Stderr, *asJSON)
	d := e.baseDiags()

	if len(rest) == 0 {
		fmt.Fprintf(e.Stderr, "svibe: admin remove requires a target host: %v\n", hostTargets())
		return &ExitError{Code: 2}
	}
	targets, terr := resolveTargets(rest, true)
	if terr != nil {
		fmt.Fprintln(e.Stderr, "svibe:", terr)
		return &ExitError{Code: 2}
	}

	res := &adminResult{Action: "remove", Version: buildinfo.Version}
	home := homeDir()

	for _, host := range targets {
		info := adminTargetInfo{Host: host}
		h, _ := e.lookupHost(host)
		path, removed, rd := h.RemoveIntegration(home)
		d.Extend(rd)
		info.Path = path
		info.Removed = removed
		info.Changed = removed
		info.Failed = rd.HasErrors()
		info.Installed = info.Failed && h.IntegrationInstalled(home)
		res.Targets = append(res.Targets, info)
	}

	if !out.Emit(!d.HasErrors(), d, res) {
		return Failure
	}
	return nil
}

// installHost installs or refreshes one host integration.
func installHost(e *Env, name, configHome, home string) (adminTargetInfo, diag.Diagnostics) {
	var d diag.Diagnostics
	info := adminTargetInfo{Host: name}

	h, ok := e.lookupHost(name)
	if !ok {
		d.Errorf("admin.unknown-host", "", "unknown host integration %q", name)
		info.Failed = true
		return info, d
	}

	path, changed, id := h.InstallIntegration(configHome, home)
	d.Extend(id)
	info.Path = path
	if id.HasErrors() {
		info.Failed = true
		info.Installed = h.IntegrationInstalled(home)
		return info, d
	}
	info.Installed = true
	info.Changed = changed
	return info, d
}

func hostInstalled(e *Env, name, home string) bool {
	h, ok := e.lookupHost(name)
	return ok && h.IntegrationInstalled(home)
}

// resolveTargets validates requested hosts, defaulting to all known hosts.
func resolveTargets(requested []string, requireTarget bool) ([]string, error) {
	known := hostTargets()
	if len(requested) == 0 {
		if requireTarget {
			return nil, fmt.Errorf("admin setup requires a target host: %v", known)
		}
		out := append([]string(nil), known...)
		sort.Strings(out)
		return out, nil
	}

	for _, r := range requested {
		if !knownHost(r) {
			return nil, fmt.Errorf("unknown host integration %q; known hosts: %v", r, known)
		}
	}
	return requested, nil
}

func knownHost(name string) bool {
	return contains(hostTargets(), name)
}
