package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/managed"
	"github.com/mwenkdev/structured-vibe/internal/paths"
)

// admin setup/update/remove claude-code and the sync and status checks
// (multi-host spec D4, M3). Hook editing itself is covered by golden tests
// in internal/hostint.

// runAs runs svibe as the binary at svibePath, with an empty HOME unless the
// test set one.
func runAs(t *testing.T, svibePath, configHome, cwd string, m managed.Manifest, args ...string) runOutput {
	t.Helper()
	t.Setenv(paths.ConfigHomeEnv, configHome)
	var out, errw bytes.Buffer
	e := &Env{
		Stdout: &out, Stderr: &errw, Cwd: cwd, Manifest: m, SvibePath: svibePath,
		VerifyIntegration: func() diag.Diagnostics { return nil },
		LookPath:          openCodeOnPath,
	}
	err := Run(e, args)
	return runOutput{stdout: out.String(), stderr: errw.String(), err: err}
}

func emptyHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return home
}

func userSettings(home string) string { return filepath.Join(home, ".claude", "settings.json") }

func TestAdminSetupUpdateRemoveClaudeCode(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	home := emptyHome(t)
	const first, moved = "/Users/Jane Doe/bin/svibe", "/opt/svibe 2/svibe"

	got := runAs(t, first, configHome, t.TempDir(), m, "admin", "setup", "claude-code")
	if got.err != nil {
		t.Fatalf("setup: %v\n%s", got.err, got.stderr)
	}
	for _, want := range []string{"claude-code: installed " + userSettings(home), "New Claude Code sessions"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("setup output lacks %q:\n%s", want, got.stdout)
		}
	}
	if strings.Contains(got.stdout, "Restart OpenCode") {
		t.Errorf("setup claude-code mentions OpenCode:\n%s", got.stdout)
	}
	if body := readFile(t, userSettings(home)); strings.Count(body, `\"/Users/Jane Doe/bin/svibe\" hook claude-code`) != 4 {
		t.Errorf("settings:\n%s", body)
	}

	// Setup again is a no-op.
	res := adminResultOf(t, runAs(t, first, configHome, t.TempDir(), m, "admin", "setup", "claude-code", "--json").stdout)
	if tg := targetOf(t, res, "claude-code"); tg.Changed || !tg.Installed {
		t.Errorf("second setup = %+v", tg)
	}

	// Bare update after the binary moved rewrites the owned entries and
	// skips OpenCode, which was never set up.
	res = adminResultOf(t, runAs(t, moved, configHome, t.TempDir(), m, "admin", "update", "--json").stdout)
	if tg := targetOf(t, res, "claude-code"); !tg.Changed || !tg.Installed {
		t.Errorf("update claude-code = %+v", tg)
	}
	if tg := targetOf(t, res, "opencode"); !tg.Skipped {
		t.Errorf("update opencode = %+v", tg)
	}
	body := readFile(t, userSettings(home))
	if strings.Contains(body, "Jane Doe") || strings.Count(body, `\"/opt/svibe 2/svibe\" hook claude-code`) != 4 {
		t.Errorf("settings after update:\n%s", body)
	}

	// Remove: machine-wide, and no project is touched.
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [claude-code]\n")
	got = runAs(t, moved, configHome, repo, m, "admin", "remove", "claude-code")
	if got.err != nil {
		t.Fatalf("remove: %v\n%s", got.err, got.stderr)
	}
	for _, want := range []string{"claude-code: removed " + userSettings(home), "machine-wide", "svibe admin setup claude-code"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("remove output lacks %q:\n%s", want, got.stdout)
		}
	}
	if strings.Contains(readFile(t, userSettings(home)), "hook claude-code") {
		t.Error("owned entries remain")
	}
	if _, err := os.Stat(filepath.Join(repo, ".claude")); err == nil {
		t.Error("admin remove touched the project")
	}

	// Removing again is a no-op success; update does not reinstall.
	res = adminResultOf(t, runAs(t, moved, configHome, t.TempDir(), m, "admin", "remove", "claude-code", "--json").stdout)
	if tg := targetOf(t, res, "claude-code"); tg.Removed || tg.Changed {
		t.Errorf("second remove = %+v", tg)
	}
	for _, args := range [][]string{
		{"admin", "update", "--json"},
		{"admin", "update", "claude-code", "--json"},
	} {
		res = adminResultOf(t, runAs(t, moved, configHome, t.TempDir(), m, args...).stdout)
		if tg := targetOf(t, res, "claude-code"); !tg.Skipped {
			t.Errorf("%v after remove = %+v", args, tg)
		}
	}
	if strings.Contains(readFile(t, userSettings(home)), "hook claude-code") {
		t.Error("update reinstalled removed hooks")
	}
}

// TestAdminClaudeCodeRefusesUnparseableSettings: the file is left unchanged,
// the command fails, and the entries to add are printed. Update cannot tell
// whether svibe hooks are in such a file, so it must not report "not
// installed".
func TestAdminClaudeCodeRefusesUnparseableSettings(t *testing.T) {
	for _, args := range [][]string{
		{"admin", "setup", "claude-code"},
		{"admin", "update", "claude-code"},
		{"admin", "update"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) { testRefusesUnparseableSettings(t, args) })
	}
}

func testRefusesUnparseableSettings(t *testing.T, args []string) {
	t.Helper()
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	home := emptyHome(t)
	body := "{\n  // my settings\n  \"model\": \"opus\"\n}\n"
	if err := os.MkdirAll(filepath.Dir(userSettings(home)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userSettings(home), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	got := runAs(t, testSvibePath, configHome, t.TempDir(), m, args...)
	if got.err == nil {
		t.Fatalf("%v should fail", args)
	}
	if strings.Contains(got.stdout, "claude-code: not installed") {
		t.Errorf("reported as not installed:\n%s", got.stdout)
	}
	for _, want := range []string{"left unchanged", `"matcher": "Skill"`, "hook claude-code", "hostint.claude-code.settings-invalid"} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, got.stderr)
		}
	}
	if readFile(t, userSettings(home)) != body {
		t.Error("settings changed")
	}
}

// TestSyncRequiresClaudeCodeHooks: sync hard-fails for a claude-code project
// until admin setup has run (D4, 13.4), without publishing anything.
func TestSyncRequiresClaudeCodeHooks(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	emptyHome(t)
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [claude-code]\n")

	got := runAs(t, testSvibePath, configHome, repo, m, "sync")
	if got.err == nil {
		t.Fatal("sync should fail without the hooks")
	}
	if !strings.Contains(got.stderr, "svibe admin setup claude-code") || !strings.Contains(got.stderr, "hostint.missing") {
		t.Errorf("stderr:\n%s", got.stderr)
	}
	if dirExists(claudeRoot(repo)) && dirExists(filepath.Join(claudeRoot(repo), hostint.MarketplaceDirName)) {
		t.Error("a failed precondition published a snapshot")
	}

	if got := runAs(t, testSvibePath, configHome, repo, m, "admin", "setup", "claude-code"); got.err != nil {
		t.Fatalf("setup: %v\n%s", got.err, got.stderr)
	}
	if got := runAs(t, testSvibePath, configHome, repo, m, "sync"); got.err != nil {
		t.Fatalf("sync after setup: %v\n%s", got.err, got.stderr)
	}
}

// TestStatusReportsClaudeCodeHooks: missing, current, then stale after the
// binary moves.
func TestStatusReportsClaudeCodeHooks(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	emptyHome(t)
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [claude-code]\n")

	status := func(svibePath string) (string, string) {
		t.Helper()
		got := runAs(t, svibePath, configHome, repo, m, "status")
		if got.err != nil {
			t.Fatalf("status: %v\n%s", got.err, got.stderr)
		}
		return got.stdout, got.stderr
	}

	stdout, stderr := status(testSvibePath)
	if !strings.Contains(stderr, "status.claude-code.hooks-missing") ||
		!strings.Contains(stdout, `integration: not installed - run "svibe admin setup claude-code"`) {
		t.Errorf("missing:\n%s\n%s", stdout, stderr)
	}

	runAs(t, testSvibePath, configHome, repo, m, "admin", "setup", "claude-code")
	stdout, stderr = status(testSvibePath)
	if strings.Contains(stderr, "hooks-") || !strings.Contains(stdout, "integration: installed") {
		t.Errorf("current:\n%s\n%s", stdout, stderr)
	}

	_, stderr = status("/elsewhere/svibe")
	if !strings.Contains(stderr, "status.claude-code.hooks-stale") || !strings.Contains(stderr, "svibe admin update claude-code") {
		t.Errorf("stale:\n%s", stderr)
	}
}
