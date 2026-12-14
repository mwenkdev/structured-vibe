package hostint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/paths"
)

// Claude Code registration, status, and deactivation (multi-host spec D3,
// D12, E6, E9, E11).
//
// svibe registers and removes the plugin only through the claude CLI and
// never writes Claude settings or ~/.claude/plugins/* itself. It reads the
// project's .claude/settings.local.json and queries the claude CLI to verify
// registration and installation respectively.

// ClaudeRunner runs the claude CLI with the given arguments in dir and
// returns its combined output. A missing executable is reported as an error
// wrapping exec.ErrNotFound.
type ClaudeRunner func(dir string, args ...string) ([]byte, error)

// claudeTimeout bounds one claude CLI invocation.
const claudeTimeout = 2 * time.Minute

// ExecClaude runs the real claude executable.
func ExecClaude(dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), claudeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "claude", args...)
	cmd.Dir = dir
	return cmd.CombinedOutput()
}

func (c ClaudeCode) run(dir string, args ...string) ([]byte, error) {
	if c.Runner != nil {
		return c.Runner(dir, args...)
	}
	return ExecClaude(dir, args...)
}

// LocalSettingsRelPath is the Claude Code local-scope settings file, relative
// to the project root. It holds machine-specific absolute paths (E10).
const LocalSettingsRelPath = ".claude/settings.local.json"

// ownedPathSuffix ends the source path of every svibe-owned marketplace.
var ownedPathSuffix = "/" + paths.ProjectDirName + "/generated/" + ClaudeCodeName + "/" + MarketplaceDirName

// localSettings is the part of .claude/settings.local.json svibe reads.
type localSettings struct {
	ExtraKnownMarketplaces map[string]struct {
		Source struct {
			Source string `json:"source"`
			Path   string `json:"path"`
		} `json:"source"`
	} `json:"extraKnownMarketplaces"`
	EnabledPlugins map[string]any `json:"enabledPlugins"`
}

func localSettingsPath(projectRoot string) string {
	return filepath.Join(projectRoot, filepath.FromSlash(LocalSettingsRelPath))
}

// readLocalSettings reads the project's local settings. A missing file is an
// empty one.
func readLocalSettings(projectRoot string) (localSettings, error) {
	var s localSettings
	raw, err := os.ReadFile(localSettingsPath(projectRoot))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	return s, nil
}

// ownedPath reports whether a marketplace source path is a svibe-generated
// Claude Code marketplace directory, under any parent (R-15 as amended
// 2026-12-12: after a repository move the file still names the old path).
func ownedPath(p string) bool {
	if p == "" {
		return false
	}
	clean := path.Clean(filepath.ToSlash(p))
	return strings.HasSuffix(clean, ownedPathSuffix)
}

// owned returns the svibe-owned marketplace names in the settings, sorted: a
// name with the structured-vibe- prefix whose directory source is a
// generated svibe marketplace (D3, R-15).
func (s localSettings) owned() []string {
	var out []string
	for name, m := range s.ExtraKnownMarketplaces {
		if strings.HasPrefix(name, marketplacePrefix) && ownedPath(m.Source.Path) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// pluginKey is the enabledPlugins key of the svibe plugin in a marketplace.
func pluginKey(marketplace string) string { return PluginName + "@" + marketplace }

// enabled reports whether the svibe plugin of a marketplace is enabled.
func (s localSettings) enabled(marketplace string) bool {
	v, ok := s.EnabledPlugins[pluginKey(marketplace)].(bool)
	return ok && v
}

// current reports whether the settings register name at marketplaceDir with
// the plugin enabled (D3).
func (s localSettings) current(name, marketplaceDir string) bool {
	m, ok := s.ExtraKnownMarketplaces[name]
	if !ok || m.Source.Path == "" {
		return false
	}
	return samePath(m.Source.Path, marketplaceDir) && s.enabled(name)
}

func samePath(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}

// pluginInstalled checks the machine's install state. A local settings entry
// can survive a lost install record, and the same plugin ID may be installed
// at a different scope or for another project.
func (c ClaudeCode) pluginInstalled(projectRoot, name string) (bool, error) {
	out, err := c.run(projectRoot, "plugin", "list", "--json")
	if err != nil {
		return false, errors.New(failure(err, out))
	}
	var plugins []struct {
		ID          string `json:"id"`
		Scope       string `json:"scope"`
		ProjectPath string `json:"projectPath"`
	}
	if err := json.Unmarshal(out, &plugins); err != nil {
		return false, fmt.Errorf("cannot read claude plugin list: %w", err)
	}
	if plugins == nil {
		return false, errors.New("cannot read claude plugin list: expected a JSON array")
	}
	for _, p := range plugins {
		if p.ID == pluginKey(name) && p.Scope == "local" && samePath(p.ProjectPath, projectRoot) {
			return true, nil
		}
	}
	return false, nil
}

// marketplaceDir is this project's published marketplace directory.
func marketplaceDir(projectRoot string) string {
	return filepath.Join(ClaudeCode{}.SnapshotRoot(projectRoot, ""), MarketplaceDirName)
}

// publishedName returns the marketplace name of the published snapshot, which
// is the name to register (D3). ok is false when nothing is published.
func publishedName(projectRoot string) (name string, ok bool) {
	raw, err := os.ReadFile(filepath.Join(marketplaceDir(projectRoot), ".claude-plugin", "marketplace.json"))
	if err != nil {
		return "", false
	}
	var m struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &m) != nil || m.Name == "" {
		return "", false
	}
	return m.Name, true
}

// PublishedHere reports whether the project has a published Claude Code
// snapshot whose marketplace name belongs to its current location. After a
// repository move the published name still carries the old path's hash;
// registering it would repoint that name, and the next sync would rename the
// marketplace out from under the registration, so init republishes first.
func PublishedHere(projectRoot string) bool {
	name, ok := publishedName(projectRoot)
	return ok && strings.HasSuffix(name, "-"+locationHash(marketplaceDir(projectRoot)))
}

// shellQuote quotes an argument for the manual commands svibe prints.
func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\r\n\"'$`\\&|;<>()*?[]{}#~") {
		return s
	}
	return doubleQuoteShell(s)
}

// manualCommands renders claude invocations for a human to run in dir.
func manualCommands(dir string, cmds [][]string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "in %s run:", dir)
	for _, c := range cmds {
		b.WriteString("\n    claude")
		for _, a := range c {
			b.WriteString(" " + shellQuote(filepath.ToSlash(a)))
		}
	}
	return b.String()
}

// failure describes why a claude invocation failed, briefly.
func failure(err error, output []byte) string {
	if errors.Is(err, exec.ErrNotFound) {
		return "the claude executable is not on PATH"
	}
	msg := strings.TrimSpace(string(output))
	if i := strings.LastIndex(msg, "\n"); i >= 0 {
		msg = strings.TrimSpace(msg[i+1:])
	}
	if msg == "" {
		return err.Error()
	}
	return fmt.Sprintf("%v: %s", err, msg)
}

// Register implements Host (D3): it registers the published marketplace at
// Claude Code's local scope through the claude CLI. A registration that is
// already current is left alone. A missing snapshot, a missing claude, or a
// failed command is a warning carrying the exact commands, never an error:
// pack creation succeeds regardless.
func (c ClaudeCode) Register(projectRoot string) (string, bool, diag.Diagnostics) {
	var d diag.Diagnostics
	settings := localSettingsPath(projectRoot)
	dir := marketplaceDir(projectRoot)

	name, ok := publishedName(projectRoot)
	if !ok {
		d.Warnf("hostint.claude-code.unpublished", dir,
			"the Claude Code plugin is not registered because its snapshot is not published; "+
				"run \"svibe sync\" and then \"svibe init\"")
		return "", false, d
	}

	if !PublishedHere(projectRoot) {
		d.Warnf("hostint.claude-code.moved", dir,
			"the Claude Code plugin is not registered because its snapshot was published from "+
				"another location (marketplace %s); run \"svibe sync\" and then \"svibe init\"", name)
		return "", false, d
	}

	cmds := [][]string{
		{"plugin", "marketplace", "add", dir, "--scope", "local"},
		{"plugin", "install", pluginKey(name), "--scope", "local"},
	}
	if s, err := readLocalSettings(projectRoot); err == nil && s.current(name, dir) {
		installed, err := c.pluginInstalled(projectRoot, name)
		if err != nil {
			d.Warnf("hostint.claude-code.register", projectRoot,
				"cannot verify the Claude Code plugin installation (%v); %s",
				err, manualCommands(projectRoot, cmds))
			return "", false, d
		}
		if installed {
			return settings, false, d
		}
	}
	for i, args := range cmds {
		if out, err := c.run(projectRoot, args...); err != nil {
			d.Warnf("hostint.claude-code.register", projectRoot,
				"cannot register the Claude Code plugin (%s); %s",
				failure(err, out), manualCommands(projectRoot, cmds[i:]))
			return "", false, d
		}
	}
	return settings, true, d
}

// Deactivate implements Host (D12, E11): for every svibe-owned registration,
// including stale names from before a repository move, it uninstalls the
// plugin at local scope and removes the marketplace from every scope. Only
// entries the settings file still lists are acted on, so a second run has
// nothing to do. Failures are warnings carrying the remaining commands.
func (c ClaudeCode) Deactivate(projectRoot string) (string, bool, diag.Diagnostics) {
	var d diag.Diagnostics
	settings := localSettingsPath(projectRoot)

	s, err := readLocalSettings(projectRoot)
	if err != nil {
		d.Warnf("hostint.claude-code.settings-invalid", settings,
			"cannot read Claude Code local settings: %v; remove any svibe@structured-vibe-* "+
				"plugin and structured-vibe-* marketplace by hand with \"claude plugin uninstall "+
				"<plugin> --scope local\" and \"claude plugin marketplace remove <name>\"", err)
		return "", false, d
	}

	var cmds [][]string
	for _, name := range s.owned() {
		if _, ok := s.EnabledPlugins[pluginKey(name)]; ok {
			cmds = append(cmds, []string{"plugin", "uninstall", pluginKey(name), "--scope", "local"})
		}
		// No --scope: remove the declaration from every scope (E11).
		cmds = append(cmds, []string{"plugin", "marketplace", "remove", name})
	}

	changed := false
	var failed [][]string
	var reasons []string
	for i, args := range cmds {
		out, err := c.run(projectRoot, args...)
		if err == nil {
			changed = true
			continue
		}
		reasons = append(reasons, failure(err, out))
		if errors.Is(err, exec.ErrNotFound) {
			failed = append(failed, cmds[i:]...)
			break
		}
		failed = append(failed, args)
	}
	if len(failed) > 0 {
		d.Warnf("hostint.claude-code.deactivate", projectRoot,
			"cannot fully remove the Claude Code plugin registration (%s); %s",
			strings.Join(reasons, "; "), manualCommands(projectRoot, failed))
	}
	if !changed {
		return "", false, d
	}
	return settings, true, d
}

// HasRegistration implements Host: the project's local settings hold a
// svibe-owned marketplace (D12 drift).
func (ClaudeCode) HasRegistration(projectRoot string) bool {
	if projectRoot == "" {
		return false
	}
	s, err := readLocalSettings(projectRoot)
	return err == nil && len(s.owned()) > 0
}

// Status implements Host. The user-level hooks are reported missing or not
// current (D4). Registration needs matching local settings and a local-scope
// install record; other svibe-owned entries are stale (D3). All are warnings,
// never failures.
func (c ClaudeCode) Status(projectRoot, home string) Status {
	var st Status
	c.integrationStatus(home, &st)
	if projectRoot == "" {
		return st
	}
	settings := localSettingsPath(projectRoot)
	s, err := readLocalSettings(projectRoot)
	if err != nil {
		st.Diagnostics.Warnf("status.claude-code.settings-invalid", settings,
			"cannot read Claude Code local settings, so registration is unknown: %v", err)
		return st
	}

	name, published := publishedName(projectRoot)
	if published {
		var installErr error
		if s.current(name, marketplaceDir(projectRoot)) {
			st.Registered, installErr = c.pluginInstalled(projectRoot, name)
		}
		if installErr != nil {
			st.Diagnostics.Warnf("status.claude-code.installation-unknown", projectRoot,
				"cannot verify the Claude Code plugin installation: %v", installErr)
		} else if !st.Registered {
			st.Diagnostics.Warnf("status.not-registered", settings,
				"Claude Code does not have this project's plugin %s registered and installed, so sessions "+
					"will not load the synced skills; run \"svibe init\"", pluginKey(name))
		}
	}
	for _, other := range s.owned() {
		if published && other == name {
			continue
		}
		st.Diagnostics.Warnf("status.stale-registration", settings,
			"stale Claude Code registration %s (from an older snapshot location or pack name); "+
				"run \"svibe init --remove-harness claude-code\" and then \"svibe init "+
				"--add-harness claude-code\" to replace it", other)
	}
	return st
}
