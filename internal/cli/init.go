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
	"github.com/mwenkdev/structured-vibe/internal/scope"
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
	// Harnesses holds one entry per host init registered (D11).
	Harnesses []initHarness `json:"harnesses"`
}

// initHarness is one host's registration result.
type initHarness struct {
	Name       string `json:"name"`
	Registered bool   `json:"registered"`
	// ConfigPath is the host file holding the registration, when known.
	ConfigPath string `json:"config_path,omitempty"`
}

func (r *initResult) PrintHuman(w io.Writer) {
	if r.AlreadyDone {
		fmt.Fprintf(w, "project pack already exists at %s\n", r.PackDir)
		return
	}
	fmt.Fprintf(w, "initialized project pack %q (%s)\n", r.PackName, r.Version)
	fmt.Fprintf(w, "  %s\n", r.PackDir)
	for _, c := range r.Created {
		fmt.Fprintf(w, "  created %s\n", c)
	}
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
	fmt.Fprintln(w, "Then run \"svibe sync\" to publish them to OpenCode.")
}

func runInit(e *Env, args []string) error {
	fs := newFlagSet("init", e.Stderr)
	asJSON := fs.Bool("json", false, "emit machine-readable JSON on stdout")
	rest, err := parseMixed(fs, args)
	if err != nil {
		return &ExitError{Code: 2}
	}
	if len(rest) > 0 {
		fmt.Fprintln(e.Stderr, "svibe: init takes no positional arguments")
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
	}

	if _, err := os.Stat(manifestPath); err == nil {
		res.AlreadyDone = true
		// Re-running init on an existing pack still repairs host registration,
		// which is how a user recovers after editing opencode.json by hand.
		registerHosts(e, root, res, &d)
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

	// Point each host at the generated snapshot. For OpenCode, existing
	// entries are preserved: it replaces the skills.paths array at the
	// higher-precedence scope rather than merging, so overwriting it would
	// silently discard paths the user configured.
	hosts := registerHosts(e, root, res, &d)

	if hasHost(hosts, hostint.OpenCodeName) {
		d.Extend(hostint.CheckGlobalSkillsPathsShadowed(homeDir(), root))
	}

	if !out.Emit(!d.HasErrors(), d, res) {
		return Failure
	}
	return nil
}

// initHarnesses are the hosts init registers. Until init manages the
// harnesses: line (sv-bj8.5), it registers OpenCode as it always has.
var initHarnesses = []string{hostint.OpenCodeName}

// registerHosts registers every host init acts on and records the result.
// The top-level snapshot_registered field describes OpenCode.
func registerHosts(e *Env, root string, res *initResult, d *diag.Diagnostics) []hostint.Host {
	hosts, _ := projectHosts(e, initHarnesses)
	res.Harnesses = []initHarness{}
	for _, h := range hosts {
		cfgPath, changed, rd := h.Register(root)
		d.Extend(rd)
		if changed {
			res.Created = append(res.Created, cfgPath)
		}
		ok := !rd.HasErrors()
		res.Harnesses = append(res.Harnesses, initHarness{
			Name: h.Name(), Registered: ok, ConfigPath: cfgPath,
		})
		if h.Name() == hostint.OpenCodeName {
			res.Registered = &ok
		}
	}
	// A declared harness this build cannot act on is reported, not fatal
	// (decision on sv-bj8.4: sync fails, status and init warn).
	for _, name := range declaredUnsupported(root) {
		unsupportedHarness(d, false, root, name)
	}
	return hosts
}

// declaredUnsupported returns the harnesses the project manifest declares
// that this build has no host implementation for. It is best effort: a
// manifest that does not load declares nothing here, and the commands that
// load it report why.
func declaredUnsupported(root string) []string {
	p, _ := pack.Load(paths.ProjectPackDir(root), scope.Project)
	if p == nil || !p.Manifest.HarnessesDeclared() {
		return nil
	}
	var out []string
	for _, name := range p.Manifest.Harnesses {
		if _, ok := hostint.Lookup(name); !ok {
			out = append(out, name)
		}
	}
	return out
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
