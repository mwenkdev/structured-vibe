package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mwenkdev/structured-vibe/internal/atomicfile"
	"github.com/mwenkdev/structured-vibe/internal/cliout"
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/lock"
	"github.com/mwenkdev/structured-vibe/internal/pack"
	"github.com/mwenkdev/structured-vibe/internal/paths"
	"github.com/mwenkdev/structured-vibe/internal/sync"
)

// initialVersion is the starting version for a new project pack.
const initialVersion = "0.1.0"

type initResult struct {
	ProjectRoot string   `json:"project_root"`
	PackDir     string   `json:"pack_dir"`
	PackName    string   `json:"pack_name"`
	Version     string   `json:"version"`
	Created     []string `json:"created"`
	AlreadyDone bool     `json:"already_initialized"`
	// Registered reports whether the project OpenCode config lists the
	// generated snapshot in skills.paths. It is omitted when OpenCode is not
	// among the hosts init registered (D11, R-16).
	Registered *bool `json:"snapshot_registered,omitempty"`
	// Harnesses holds one entry per declared harness (D11).
	Harnesses []initHarness `json:"harnesses"`
	// DeclaredHarnesses is the project's harnesses: list after this run.
	DeclaredHarnesses []string `json:"declared_harnesses"`
	// Migrated reports that this run recorded harnesses: [opencode] for a
	// legacy OpenCode project (H-06).
	Migrated bool `json:"migrated"`
	// HarnessesChanged reports that this run edited the harnesses: line.
	HarnessesChanged bool `json:"harnesses_changed"`
	// Synced reports that init ran sync to publish the Claude Code snapshot
	// before registering it (D3).
	Synced bool `json:"synced"`
	// Deactivated holds one entry per --remove-harness name (D12).
	Deactivated []initDeactivation `json:"deactivated"`
}

// initDeactivation is what --remove-harness undid for one harness (D12).
type initDeactivation struct {
	Name string `json:"name"`
	// Unregistered reports that this run removed the project registration.
	Unregistered bool `json:"unregistered"`
	// ConfigPath is the host file holding the registration, when known.
	ConfigPath string `json:"config_path,omitempty"`
	// SnapshotRemoved reports that this run deleted the published snapshot.
	SnapshotRemoved bool `json:"snapshot_removed"`
}

// initHarness is one declared harness's registration result.
type initHarness struct {
	Name       string `json:"name"`
	Registered bool   `json:"registered"`
	// ConfigPath is the host file holding the registration, when known.
	ConfigPath string `json:"config_path,omitempty"`
	// Pending reports that registration did not happen and the warnings
	// name the step that blocked it, such as an unpublished snapshot or a
	// missing claude executable (D3). Init still succeeds.
	Pending bool `json:"pending"`
}

func (r *initResult) PrintHuman(w io.Writer) {
	if r.AlreadyDone {
		fmt.Fprintf(w, "project pack already exists at %s\n", r.PackDir)
		r.printHarnessChange(w)
		r.printDeactivated(w)
		r.printTrustHint(w)
		return
	}
	fmt.Fprintf(w, "initialized project pack %q (%s)\n", r.PackName, r.Version)
	fmt.Fprintf(w, "  %s\n", r.PackDir)
	for _, c := range r.Created {
		fmt.Fprintf(w, "  created %s\n", c)
	}
	r.printHarnessChange(w)
	r.printDeactivated(w)
	for _, h := range r.Harnesses {
		if !h.Registered {
			continue
		}
		if h.Name == hostint.OpenCodeName {
			fmt.Fprintf(w, "  registered %s in skills.paths\n", paths.OpenCodeSkillsRelPath)
			continue
		}
		fmt.Fprintf(w, "  registered %s (%s)\n", h.Name, h.ConfigPath)
	}
	r.printTrustHint(w)
	fmt.Fprintf(w, "\nAdd skills under %s\n", filepath.Join(r.PackDir, pack.SkillsDir))
	if len(r.DeclaredHarnesses) == 0 {
		fmt.Fprintln(w, "No harness is configured yet; run \"svibe init --add-harness <name>\" "+
			"before \"svibe sync\".")
		return
	}
	fmt.Fprintf(w, "Then run \"svibe sync\" to publish them to %s.\n",
		harnessDisplayNames(r.DeclaredHarnesses))
}

// printHarnessChange reports an edit to the harnesses: line.
func (r *initResult) printHarnessChange(w io.Writer) {
	switch {
	case r.Migrated:
		fmt.Fprintf(w, "  recorded %s for the existing OpenCode setup\n",
			pack.HarnessesLine(r.DeclaredHarnesses))
	case r.HarnessesChanged && len(r.DeclaredHarnesses) == 0:
		fmt.Fprintln(w, "  removed the harnesses: line; no harness is configured")
	case r.HarnessesChanged:
		fmt.Fprintf(w, "  set %s\n", pack.HarnessesLine(r.DeclaredHarnesses))
	}
}

// printTrustHint tells the human that Claude Code loads the plugin only in a
// trusted workspace (D3, E7).
func (r *initResult) printTrustHint(w io.Writer) {
	for _, h := range r.Harnesses {
		if h.Name == hostint.ClaudeCodeName && h.Registered {
			fmt.Fprintln(w, "\nStart a new interactive Claude Code session in this repository and trust "+
				"the workspace when asked; the skills load as svibe:<skill>, for example /svibe:sv-plan.")
			return
		}
	}
}

// printDeactivated reports what --remove-harness undid.
func (r *initResult) printDeactivated(w io.Writer) {
	for _, x := range r.Deactivated {
		switch {
		case x.Unregistered && x.SnapshotRemoved:
			fmt.Fprintf(w, "  deactivated %s: removed its registration (%s) and published snapshot\n",
				x.Name, x.ConfigPath)
		case x.Unregistered:
			fmt.Fprintf(w, "  deactivated %s: removed its registration (%s)\n", x.Name, x.ConfigPath)
		case x.SnapshotRemoved:
			fmt.Fprintf(w, "  deactivated %s: removed its published snapshot\n", x.Name)
		default:
			fmt.Fprintf(w, "  %s: nothing to deactivate\n", x.Name)
		}
	}
}

// harnessDisplayNames names harnesses for people, for example "OpenCode and
// Claude Code".
func harnessDisplayNames(harnesses []string) string {
	display := map[string]string{hostint.OpenCodeName: "OpenCode", "claude-code": "Claude Code"}
	var names []string
	for _, h := range harnesses {
		if n, ok := display[h]; ok {
			names = append(names, n)
		} else {
			names = append(names, h)
		}
	}
	switch len(names) {
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	}
	return strings.Join(names[:len(names)-1], ", ") + ", and " + names[len(names)-1]
}

func runInit(e *Env, args []string) error {
	fs := newFlagSet("init", e.Stderr)
	asJSON := fs.Bool("json", false, "emit machine-readable JSON on stdout")
	var adds, removes harnessFlag
	fs.Var(&adds, "add-harness", "declare a harness for this project (repeatable)")
	fs.Var(&removes, "remove-harness", "remove a harness from this project (repeatable)")
	rest, err := parseMixed(fs, args)
	if err != nil {
		return &ExitError{Code: 2}
	}
	if len(rest) > 0 {
		fmt.Fprintln(e.Stderr, "svibe: init takes no positional arguments")
		return &ExitError{Code: 2}
	}
	if err := checkHarnessFlags(adds, removes); err != nil {
		fmt.Fprintln(e.Stderr, "svibe:", err)
		return &ExitError{Code: 2}
	}

	out := cliout.New(e.Stdout, e.Stderr, *asJSON)
	d := e.baseDiags()

	root, err := paths.ProjectRoot(e.cwd())
	if err != nil {
		// init fails outside a Git repository because there is no project
		// root to anchor to (architecture 6).
		if errors.Is(err, paths.ErrNoProject) {
			d.Errorf("init.no-project", e.cwd(),
				"not inside a git repository; svibe init requires a project root")
		} else {
			d.Errorf("init.project-root", e.cwd(), "cannot determine project root: %v", err)
		}
		out.Emit(false, d, nil)
		return Failure
	}

	packDir := paths.ProjectPackDir(root)
	manifestPath := filepath.Join(packDir, pack.ManifestName)
	packName := pack.DeriveName(filepath.Base(root))

	res := &initResult{
		ProjectRoot: root,
		PackDir:     packDir,
		PackName:    packName,
		Version:     initialVersion,
		Deactivated: []initDeactivation{},
	}

	// Nothing is written before every removed harness is locked, so a sync in
	// progress fails init with the project unchanged (D12).
	locks, ld := lockRemovedHosts(e, root, removes, harnessesInUse(root, manifestPath))
	d.Extend(ld)
	if ld.HasErrors() {
		out.Emit(false, d, nil)
		return Failure
	}
	defer locks.release()

	if _, err := os.Stat(manifestPath); err == nil {
		res.AlreadyDone = true
		declared, hd := manageHarnesses(e, root, manifestPath, adds, removes, res)
		d.Extend(hd)
		res.DeclaredHarnesses = nonNil(declared)
		if !hd.HasErrors() {
			deactivateHosts(e, root, removes, locks, res, &d)
		}
		locks.release() // prepareClaudeCode may run a sync
		// Re-running init on an existing pack still repairs host registration,
		// which is how a user recovers after editing opencode.json by hand.
		// It registers only the declared harnesses.
		prepareClaudeCode(e, root, declared, res, &d)
		registerHosts(e, root, declared, res, &d)
		if !out.Emit(!d.HasErrors(), d, res) {
			return Failure
		}
		return nil
	}

	skillsDir := filepath.Join(packDir, pack.SkillsDir)
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		d.Errorf("init.mkdir", skillsDir, "cannot create project pack directory: %v", err)
		out.Emit(false, d, nil)
		return Failure
	}
	res.Created = append(res.Created, skillsDir)

	manifest := fmt.Sprintf(""+
		"name: %s\n"+
		"version: %s\n"+
		"description: Project skills for %s\n",
		packName, initialVersion, packName)

	if err := os.WriteFile(manifestPath, []byte(manifest), 0o644); err != nil {
		d.Errorf("init.manifest", manifestPath, "cannot write manifest: %v", err)
		out.Emit(false, d, nil)
		return Failure
	}
	res.Created = append(res.Created, manifestPath)

	// Generated output is disposable build output and must not be committed.
	if changed, err := ensureGitignore(root); err != nil {
		d.Warnf("init.gitignore", filepath.Join(root, ".gitignore"),
			"cannot update .gitignore: %v", err)
	} else if changed {
		res.Created = append(res.Created, filepath.Join(root, ".gitignore"))
	}

	// Record the project's harnesses: migrate a legacy OpenCode project,
	// apply the flags, or detect a harness on PATH (D1).
	declared, hd := manageHarnesses(e, root, manifestPath, adds, removes, res)
	d.Extend(hd)
	res.DeclaredHarnesses = nonNil(declared)
	if !hd.HasErrors() {
		deactivateHosts(e, root, removes, locks, res, &d)
	}
	locks.release() // prepareClaudeCode may run a sync

	// Point each declared host at the generated snapshot; undeclared hosts
	// are not touched, so a project without OpenCode gets no opencode.json.
	// For OpenCode, existing entries are preserved: it replaces the
	// skills.paths array at the higher-precedence scope rather than merging,
	// so overwriting it would silently discard paths the user configured.
	prepareClaudeCode(e, root, declared, res, &d)
	hosts := registerHosts(e, root, declared, res, &d)

	// A sync run by init has already reported this.
	if hasHost(hosts, hostint.OpenCodeName) && !res.Synced {
		d.Extend(hostint.CheckGlobalSkillsPathsShadowed(homeDir(), root))
	}

	if !out.Emit(!d.HasErrors(), d, res) {
		return Failure
	}
	return nil
}

// registerHosts registers every declared harness and records the result.
// The top-level snapshot_registered field describes OpenCode and is omitted
// when OpenCode is not declared.
func registerHosts(e *Env, root string, declared []string, res *initResult,
	d *diag.Diagnostics) []hostint.Host {
	hosts, hd := projectHosts(e, declared)
	d.Extend(hd)
	res.Harnesses = []initHarness{}
	for _, h := range hosts {
		cfgPath, changed, rd := h.Register(root)
		d.Extend(rd)
		if changed {
			res.Created = append(res.Created, cfgPath)
		}
		// A host that registered nothing reports no config path.
		ok := !rd.HasErrors() && cfgPath != ""
		res.Harnesses = append(res.Harnesses, initHarness{
			Name: h.Name(), Registered: ok, ConfigPath: cfgPath,
			Pending: !ok && !rd.HasErrors(),
		})
		if h.Name() == hostint.OpenCodeName {
			res.Registered = &ok
		}
	}
	return hosts
}

// hostLocks holds the sync locks of the harnesses being removed, by name. A
// host that never published and is not in use has no entry.
type hostLocks map[string]*lock.Lock

// release drops every lock. Calling it again is a no-op.
func (l hostLocks) release() {
	for _, lk := range l {
		_ = lk.Release()
	}
}

// lockRemovedHosts takes the sync lock of every harness in removes, in sorted
// order like sync (D10). If one cannot be taken it releases the others and
// returns the error. A harness in inUse is locked even when it was never
// published, because a sync could be about to publish it for the first time.
func lockRemovedHosts(e *Env, root string, removes, inUse []string) (hostLocks, diag.Diagnostics) {
	var d diag.Diagnostics
	configHome, _ := paths.ConfigHome()
	names := append([]string(nil), removes...)
	sort.Strings(names)

	locks := hostLocks{}
	for _, name := range names {
		h, ok := e.lookupHost(name)
		if !ok {
			continue // deactivateHosts reports it
		}
		lk, ld := sync.LockSnapshot(h.SnapshotRoot(root, configHome), contains(inUse, name))
		d.Extend(ld)
		if ld.HasErrors() {
			locks.release()
			return nil, d
		}
		if lk != nil {
			locks[name] = lk
		}
	}
	return locks, d
}

// harnessesInUse returns the harnesses a sync of this project would publish
// to (D1). A manifest it cannot read gives none: sync cannot run either, and
// manageHarnesses reports the problem.
func harnessesInUse(root, manifestPath string) []string {
	raw, err := os.ReadFile(manifestPath)
	if err == nil {
		field, err := pack.FindHarnessesField(raw)
		if err != nil {
			return nil
		}
		if field.Present {
			return field.Values
		}
	}
	if hostint.HasLegacyEvidence(root) {
		return []string{hostint.OpenCodeName}
	}
	return nil
}

// deactivateHosts undoes each removed harness in this repository (D12): the
// host-side registration, then the published snapshot under the host's sync
// lock, which lockRemovedHosts already took. It runs after the manifest edit,
// whose legacy migration must still see the evidence that deactivation
// removes, and only when that edit succeeded, because the manifest is the
// source of truth. It works for a harness that is no longer declared, which is
// the cleanup path after a hand edit. A host-side failure is a warning from
// the host; the snapshot is still removed.
func deactivateHosts(e *Env, root string, removes []string, locks hostLocks, res *initResult,
	d *diag.Diagnostics) {
	configHome, _ := paths.ConfigHome()
	for _, name := range removes {
		h, ok := e.lookupHost(name)
		if !ok {
			d.Errorf("harness.no-host", "", "internal error: harness %q has no host implementation", name)
			continue
		}
		cfgPath, unregistered, hd := h.Deactivate(root)
		d.Extend(hd)
		removed, sd := sync.RemoveSnapshot(h.SnapshotRoot(root, configHome), h.SwapUnit(), locks[name])
		d.Extend(sd)
		x := initDeactivation{Name: name, Unregistered: unregistered, SnapshotRemoved: removed}
		if unregistered {
			x.ConfigPath = cfgPath
		}
		res.Deactivated = append(res.Deactivated, x)
	}
}

// prepareClaudeCode runs the init steps Claude Code registration needs when
// the project declares it (D3): keep .claude/settings.local.json out of Git,
// and publish the snapshot first when it is not published for this location
// yet. A sync that
// fails does not fail init; its errors become warnings that name the
// blocking step, and registration is reported pending.
func prepareClaudeCode(e *Env, root string, declared []string, res *initResult, d *diag.Diagnostics) {
	if !contains(declared, hostint.ClaudeCodeName) {
		return
	}
	gitignore := filepath.Join(root, ".gitignore")
	if changed, err := ensureLocalSettingsIgnored(root); err != nil {
		d.Warnf("init.gitignore", gitignore, "cannot update .gitignore: %v; add %s to it by hand",
			err, hostint.LocalSettingsRelPath)
	} else if changed && !contains(res.Created, gitignore) {
		res.Created = append(res.Created, gitignore)
	}

	// Publish when nothing is published yet, or when the snapshot was
	// published from before a repository move and so carries a stale name.
	if hostint.PublishedHere(root) {
		return
	}
	result, sd := syncProject(e)
	// syncProject starts from the same pre-dispatch diagnostics init already
	// carries; do not report them twice.
	if len(sd) >= len(e.pre) {
		sd = sd[len(e.pre):]
	}
	if result != nil && result.complete() && !sd.HasErrors() {
		d.Extend(sd)
		res.Synced = true
		return
	}
	for _, x := range sd {
		x.Severity = diag.SeverityWarning
		*d = append(*d, x)
	}
}

// localSettingsEntry is the .gitignore line for Claude Code's local settings.
var localSettingsEntry = "/" + hostint.LocalSettingsRelPath

// ensureLocalSettingsIgnored adds .claude/settings.local.json to .gitignore
// unless Git already ignores it (D3, E10): the file holds machine-specific
// absolute paths. When git cannot answer, the entry is added unless
// .gitignore already lists it.
func ensureLocalSettingsIgnored(root string) (bool, error) {
	cmd := exec.Command("git", "-C", root, "check-ignore", "-q", hostint.LocalSettingsRelPath)
	err := cmd.Run()
	if err == nil {
		return false, nil // already ignored
	}

	path := filepath.Join(root, ".gitignore")
	existing, rerr := os.ReadFile(path)
	if rerr != nil && !os.IsNotExist(rerr) {
		return false, rerr
	}
	var exit *exec.ExitError
	notIgnored := errors.As(err, &exit) && exit.ExitCode() == 1
	if !notIgnored {
		for _, line := range strings.Split(string(existing), "\n") {
			l := strings.TrimSpace(line)
			if l == localSettingsEntry || l == hostint.LocalSettingsRelPath {
				return false, nil
			}
		}
	}

	var b strings.Builder
	if len(existing) > 0 {
		b.Write(existing)
		if !strings.HasSuffix(string(existing), "\n") {
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	b.WriteString("# Claude Code local settings (machine-specific paths)\n")
	b.WriteString(localSettingsEntry + "\n")
	if err := atomicfile.Write(path, []byte(b.String())); err != nil {
		return false, err
	}
	return true, nil
}

func nonNil(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// gitignoreEntry is the path excluded from version control.
const gitignoreEntry = paths.ProjectDirName + "/generated/"

// ensureGitignore adds the generated-output exclusion if it is absent.
func ensureGitignore(root string) (bool, error) {
	path := filepath.Join(root, ".gitignore")

	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}

	for _, line := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(line) == gitignoreEntry {
			return false, nil
		}
	}

	var b strings.Builder
	if len(existing) > 0 {
		b.Write(existing)
		if !strings.HasSuffix(string(existing), "\n") {
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	b.WriteString("# Generated Structured Vibe host output (disposable)\n")
	b.WriteString(gitignoreEntry + "\n")

	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// homeDir returns the user home directory, or "" when unavailable.
func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}
