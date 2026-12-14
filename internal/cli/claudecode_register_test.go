package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/hostint/claudefake"
	"github.com/mwenkdev/structured-vibe/internal/managed"
	"github.com/mwenkdev/structured-vibe/internal/paths"
	"github.com/mwenkdev/structured-vibe/internal/sync"
)

// Claude Code registration through init, removal, and status (spec D3, D12,
// M2), against a fake claude CLI.

// runClaude runs a command with the given fake claude. verify, when non-nil,
// replaces the OpenCode integration check.
func runClaude(t *testing.T, configHome, repo string, m managed.Manifest, fake *claudefake.Claude,
	verify func() diag.Diagnostics, args ...string) runOutput {
	t.Helper()
	t.Setenv(paths.ConfigHomeEnv, configHome)
	if verify == nil {
		verify = func() diag.Diagnostics { return nil }
	}
	var out, errw strings.Builder
	e := &Env{
		Stdout: &out, Stderr: &errw, Cwd: repo, Manifest: m,
		VerifyIntegration: verify, LookPath: lookup(), ClaudeRunner: fake.Run,
	}
	err := Run(e, args)
	return runOutput{stdout: out.String(), stderr: errw.String(), err: err}
}

type claudeInitJSON struct {
	DeclaredHarnesses []string `json:"declared_harnesses"`
	Synced            bool     `json:"synced"`
	Harnesses         []struct {
		Name       string `json:"name"`
		Registered bool   `json:"registered"`
		Pending    bool   `json:"pending"`
	} `json:"harnesses"`
}

func parseClaudeInit(t *testing.T, got runOutput) (claudeInitJSON, []string) {
	t.Helper()
	if got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	var env struct {
		Result claudeInitJSON `json:"result"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &env); err != nil {
		t.Fatalf("stdout not JSON: %v\n%s", err, got.stdout)
	}
	return env.Result, warningCodes(t, got.stdout)
}

func TestInitAddClaudeCodeSyncsAndRegisters(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	fake := claudefake.New()

	r, warns := parseClaudeInit(t, runClaude(t, configHome, repo, m, fake, nil,
		"init", "--add-harness", "claude-code", "--json"))
	if strings.Join(r.DeclaredHarnesses, ",") != "claude-code" || !r.Synced {
		t.Fatalf("result = %+v", r)
	}
	if len(r.Harnesses) != 1 || !r.Harnesses[0].Registered || r.Harnesses[0].Pending {
		t.Fatalf("harnesses = %+v (warnings %v)", r.Harnesses, warns)
	}
	if !sync.Published(claudeRoot(repo), "marketplace") {
		t.Error("init did not publish the Claude Code snapshot")
	}
	name := marketplaceNameIn(t, repo)
	if got, ok := fake.Global[name]; !ok || got != filepath.Join(claudeRoot(repo), "marketplace") {
		t.Errorf("machine-global marketplace %s = %q", name, got)
	}
	if opencodeJSONExists(repo) {
		t.Error("a Claude-Code-only project got opencode.json")
	}
	if gi := readFile(t, filepath.Join(repo, ".gitignore")); !strings.Contains(gi, "/.claude/settings.local.json") {
		t.Errorf(".gitignore lacks the local settings entry:\n%s", gi)
	}

	// Status sees the current registration and no drift.
	st := runClaude(t, configHome, repo, m, fake, nil, "status", "--json")
	if st.err != nil {
		t.Fatalf("status: %v\n%s", st.err, st.stderr)
	}
	hs := jsonResult(t, st.stdout)["harnesses"].([]any)
	if reg := hs[0].(map[string]any)["registered"]; reg != true {
		t.Errorf("status registered = %v", reg)
	}
	if w := strings.Join(warningCodes(t, st.stdout), ","); strings.Contains(w, "registration") {
		t.Errorf("unexpected registration warnings: %s", w)
	}

	// Re-running init verifies the install without changing it.
	fake.Calls = nil
	again := runClaude(t, configHome, repo, m, fake, nil, "init")
	if again.err != nil || strings.Join(fake.Calls, "\n") != repo+": plugin list --json" {
		t.Fatalf("re-init: err=%v calls=%v\n%s", again.err, fake.Calls, again.stderr)
	}
	if !strings.Contains(again.stdout, "trust the workspace") {
		t.Errorf("init should explain workspace trust:\n%s", again.stdout)
	}
	if n := strings.Count(readFile(t, filepath.Join(repo, ".gitignore")), "settings.local.json"); n != 1 {
		t.Errorf("gitignore entry written %d times", n)
	}
}

// TestInitWithoutClaudeStillSucceeds: the manual commands are printed and
// registration is pending (D3, M2).
func TestInitWithoutClaudeStillSucceeds(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	fake := claudefake.New()
	fake.Missing = true

	got := runClaude(t, configHome, repo, m, fake, nil, "init", "--add-harness", "claude-code")
	if got.err != nil {
		t.Fatalf("init must succeed without claude: %v\n%s", got.err, got.stderr)
	}
	for _, want := range []string{"not on PATH", "claude plugin marketplace add", "claude plugin install svibe@structured-vibe-"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, got.stderr)
		}
	}
	r, _ := parseClaudeInit(t, runClaude(t, configHome, repo, m, fake, nil, "init", "--json"))
	if !r.Harnesses[0].Pending || r.Harnesses[0].Registered {
		t.Errorf("registration should be pending: %+v", r.Harnesses)
	}
}

// TestInitPendingWhenSyncFails: a sync blocked by another host's missing
// integration does not fail init; the blocking step is named and Claude Code
// registration is pending.
func TestInitPendingWhenSyncFails(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	fake := claudefake.New()
	missing := func() diag.Diagnostics {
		var d diag.Diagnostics
		d.Errorf("hostint.missing", "", "OpenCode integration is not installed; run \"svibe admin setup opencode\"")
		return d
	}

	got := runClaude(t, configHome, repo, m, fake, missing,
		"init", "--add-harness", "opencode", "--add-harness", "claude-code", "--json")
	r, warns := parseClaudeInit(t, got)
	w := strings.Join(warns, ",")
	if r.Synced || !strings.Contains(w, "hostint.missing") || !strings.Contains(w, "hostint.claude-code.unpublished") {
		t.Fatalf("synced=%v warnings=%s", r.Synced, w)
	}
	for _, h := range r.Harnesses {
		if h.Name == hostint.ClaudeCodeName && (!h.Pending || h.Registered) {
			t.Errorf("claude-code should be pending: %+v", h)
		}
	}
	if len(fake.Calls) > 0 {
		t.Errorf("claude ran without a published snapshot: %v", fake.Calls)
	}
}

// TestInitLeavesAnIgnoredLocalSettingsAlone uses real git: a repository that
// already ignores .claude/ gets no extra entry.
func TestInitLeavesAnIgnoredLocalSettingsAlone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := t.TempDir()
	setupHome(t)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".claude/\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := runClaude(t, configHome, repo, m, claudefake.New(), nil, "init", "--add-harness", "claude-code"); got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	if gi := readFile(t, filepath.Join(repo, ".gitignore")); strings.Contains(gi, "settings.local.json") {
		t.Errorf("already-ignored file got an entry:\n%s", gi)
	}

	// Not ignored: the entry is added, and git then ignores it.
	repo2 := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", repo2).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if got := runClaude(t, configHome, repo2, m, claudefake.New(), nil, "init", "--add-harness", "claude-code"); got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	if err := exec.Command("git", "-C", repo2, "check-ignore", "-q", ".claude/settings.local.json").Run(); err != nil {
		t.Errorf("git does not ignore the local settings after init: %v", err)
	}
}

// TestRemoveClaudeCodeHarness covers deactivation, the last-harness off
// state, and drift after a hand edit.
func TestRemoveClaudeCodeHarness(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	fake := claudefake.New()
	run := func(args ...string) runOutput { return runClaude(t, configHome, repo, m, fake, nil, args...) }

	if got := run("init", "--add-harness", "opencode", "--add-harness", "claude-code"); got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	name := marketplaceNameIn(t, repo)

	// Hand edit: claude-code dropped from the manifest, still registered.
	manifest := manifestPathOf(repo)
	raw := strings.Replace(readFile(t, manifest), "harnesses: [opencode, claude-code]", "harnesses: [opencode]", 1)
	if err := os.WriteFile(manifest, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	st := run("status", "--json")
	w := strings.Join(warningCodes(t, st.stdout), ",")
	if !strings.Contains(w, "status.undeclared-registration") || !strings.Contains(w, "status.undeclared-snapshot") {
		t.Errorf("drift not reported: %s", w)
	}

	deact := parseDeactivated(t, run("init", "--remove-harness", "claude-code", "--json"))
	if len(deact) != 1 || deact[0] != (deactivatedJSON{"claude-code", true, true}) {
		t.Fatalf("deactivated = %+v", deact)
	}
	if _, ok := fake.Global[name]; ok {
		t.Error("marketplace still in the machine-global list")
	}
	if (hostint.ClaudeCode{}).HasRegistration(repo) {
		t.Errorf("svibe entry left in settings.local.json:\n%s",
			readFile(t, filepath.Join(repo, ".claude", "settings.local.json")))
	}
	if sync.Published(claudeRoot(repo), "marketplace") {
		t.Error("the Claude Code snapshot survived")
	}
	if !sync.Published(paths.OpenCodeSnapshotDir(repo), sync.SkillsDirName) {
		t.Error("the OpenCode snapshot was touched")
	}
	st = run("status", "--json")
	if w := strings.Join(warningCodes(t, st.stdout), ","); strings.Contains(w, "undeclared") {
		t.Errorf("drift remains: %s", w)
	}
}

func TestRemoveLastHarnessClaudeCode(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	fake := claudefake.New()
	run := func(args ...string) runOutput { return runClaude(t, configHome, repo, m, fake, nil, args...) }

	if got := run("init", "--add-harness", "claude-code"); got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	if got := run("init", "--remove-harness", "claude-code"); got.err != nil {
		t.Fatalf("remove: %v\n%s", got.err, got.stderr)
	}
	if values, present := declared(t, repo); !present || len(values) != 0 {
		t.Error("removing the last harness must write harnesses: []")
	}
	if len(fake.Global) != 0 {
		t.Errorf("machine-global marketplaces left: %v", fake.Global)
	}
	for _, cmd := range []string{"sync", "status", "resolve"} {
		expectNoneConfigured(t, cmd, run(cmd))
	}
}

func TestStatusReportsDriftWithoutAnEffectiveHarness(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	fake := claudefake.New()
	run := func(args ...string) runOutput { return runClaude(t, configHome, repo, m, fake, nil, args...) }
	if got := run("init", "--add-harness", "claude-code"); got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	writeProjectManifest(t, repo, "") // hand edit leaving both artifacts behind
	got := run("status", "--json")
	expectNoneConfigured(t, "status", got)
	for _, want := range []string{"status.undeclared-registration", "status.undeclared-snapshot", "svibe init --remove-harness claude-code"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("status missing %q:\n%s", want, got.stderr)
		}
	}
}

// TestStatusReportsStaleClaudeRegistration: a registration left from before
// a repository move is reported, not treated as current.
func TestStatusReportsStaleClaudeRegistration(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	setupHome(t)
	fake := claudefake.New()
	if got := runClaude(t, configHome, repo, m, fake, nil, "init", "--add-harness", "claude-code"); got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	p := filepath.Join(repo, ".claude", "settings.local.json")
	var s map[string]any
	if err := json.Unmarshal([]byte(readFile(t, p)), &s); err != nil {
		t.Fatal(err)
	}
	old := "/moved/from/.structured-vibe/generated/claude-code/marketplace"
	s["extraKnownMarketplaces"].(map[string]any)["structured-vibe-proj-0badc0de"] =
		map[string]any{"source": map[string]any{"source": "directory", "path": old}}
	raw, _ := json.Marshal(s)
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	st := runClaude(t, configHome, repo, m, fake, nil, "status", "--json")
	if w := strings.Join(warningCodes(t, st.stdout), ","); w != "status.stale-registration" {
		t.Errorf("warnings = %s, want only the stale registration", w)
	}
}

// TestMovedRepositoryReregistersAndRemovesBoth: init after a move
// republishes under the new location's name, registers it, reports the old
// registration as stale, and --remove-harness cleans up both (D3, D12, R-15).
func TestMovedRepositoryReregistersAndRemovesBoth(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	parent := t.TempDir()
	repo := filepath.Join(parent, "proj")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	setupHome(t)
	fake := claudefake.New()

	if got := runClaude(t, configHome, repo, m, fake, nil, "init", "--add-harness", "claude-code"); got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	oldName := marketplaceNameIn(t, repo)

	moved := filepath.Join(parent, "proj-moved")
	if err := os.Rename(repo, moved); err != nil {
		t.Fatal(err)
	}
	r, _ := parseClaudeInit(t, runClaude(t, configHome, moved, m, fake, nil, "init", "--json"))
	newName := marketplaceNameIn(t, moved)
	if !r.Synced || newName == oldName || !r.Harnesses[0].Registered {
		t.Fatalf("synced=%v old=%s new=%s harnesses=%+v", r.Synced, oldName, newName, r.Harnesses)
	}
	if fake.Global[oldName] == fake.Global[newName] {
		t.Error("the old name was repointed instead of a new name being registered")
	}
	st := runClaude(t, configHome, moved, m, fake, nil, "status", "--json")
	if w := strings.Join(warningCodes(t, st.stdout), ","); w != "status.stale-registration" {
		t.Errorf("status warnings = %s, want only the stale registration", w)
	}

	if got := runClaude(t, configHome, moved, m, fake, nil, "init", "--remove-harness", "claude-code"); got.err != nil {
		t.Fatalf("remove: %v\n%s", got.err, got.stderr)
	}
	if len(fake.Global) != 0 {
		t.Errorf("machine-global marketplaces left: %v", fake.Global)
	}
}
