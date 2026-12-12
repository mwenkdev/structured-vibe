package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mwenkdev/structured-vibe/internal/cliout"
	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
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
}

func (r *initResult) PrintHuman(w io.Writer) {
	if r.AlreadyDone {
		fmt.Fprintf(w, "project pack already exists at %s\n", r.PackDir)
		r.printHarnessChange(w)
		r.printDeactivated(w)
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

	if _, err := os.Stat(manifestPath); err == nil {
		res.AlreadyDone = true
		declared, hd := manageHarnesses(e, root, manifestPath, adds, removes, res)
		d.Extend(hd)
		res.DeclaredHarnesses = nonNil(declared)
		if !hd.HasErrors() {
			deactivateHosts(root, removes, res, &d)
		}
		// Re-running init on an existing pack still repairs host registration,
		// which is how a user recovers after editing opencode.json by hand.
		// It registers only the declared harnesses.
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
		deactivateHosts(root, removes, res, &d)
	}

	// Point each declared host at the generated snapshot; undeclared hosts
	// are not touched, so a project without OpenCode gets no opencode.json.
	// For OpenCode, existing entries are preserved: it replaces the
	// skills.paths array at the higher-precedence scope rather than merging,
	// so overwriting it would silently discard paths the user configured.
	hosts := registerHosts(e, root, declared, res, &d)

	if hasHost(hosts, hostint.OpenCodeName) {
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
		})
		if h.Name() == hostint.OpenCodeName {
			res.Registered = &ok
		}
	}
	return hosts
}

// deactivateHosts undoes each removed harness in this repository (D12): the
// host-side registration, then the published snapshot under the host's sync
// lock. It runs after the manifest edit, whose legacy migration must still
// see the evidence that deactivation removes, and only when that edit
// succeeded, because the manifest is the source of truth. It works for a
// harness that is no longer declared, which is the cleanup path after a hand
// edit. A host-side failure is a warning from the host; the snapshot is still
// removed.
func deactivateHosts(root string, removes []string, res *initResult, d *diag.Diagnostics) {
	configHome, _ := paths.ConfigHome()
	for _, name := range removes {
		h, ok := hostint.Lookup(name)
		if !ok {
			d.Errorf("harness.no-host", "", "internal error: harness %q has no host implementation", name)
			continue
		}
		cfgPath, unregistered, hd := h.Deactivate(root)
		d.Extend(hd)
		removed, sd := sync.RemoveSnapshot(h.SnapshotRoot(root, configHome), h.SwapUnit())
		d.Extend(sd)
		x := initDeactivation{Name: name, Unregistered: unregistered, SnapshotRemoved: removed}
		if unregistered {
			x.ConfigPath = cfgPath
		}
		res.Deactivated = append(res.Deactivated, x)
	}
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
