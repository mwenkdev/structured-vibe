package cli

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/hostint"
)

// errClaudeInTests is what the claude CLI "returns" in these tests unless a
// test injects its own runner.
var errClaudeInTests = errors.New("claude CLI disabled in tests")

// testSvibePath is the svibe path the tests' Claude Code hooks run. It is
// never executed.
const testSvibePath = "/opt/svibe tests/bin/svibe"

// TestMain stops every test from running the real claude CLI or touching the
// real home directory, either of which would read or change the machine's
// Claude Code configuration (~/.claude/settings.json holds the user-level
// hooks). Tests that exercise registration inject a fake through
// Env.ClaudeRunner.
//
// The shared home describes a machine where "svibe admin setup claude-code"
// has run for this test binary, as runHost's VerifyIntegration describes an
// installed OpenCode. Tests about missing or stale hooks set their own HOME.
func TestMain(m *testing.M) {
	defaultClaudeRunner = func(_ string, args ...string) ([]byte, error) {
		return nil, fmt.Errorf("%w: %v", errClaudeInTests, args)
	}
	home, err := os.MkdirTemp("", "svibe-cli-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for k, v := range map[string]string{"HOME": home, "USERPROFILE": home} {
		_ = os.Setenv(k, v)
	}
	_ = os.Unsetenv(hostint.ClaudeConfigDirEnv)
	defaultSvibePath = testSvibePath
	if _, _, d := (hostint.ClaudeCode{Executable: testSvibePath}).InstallIntegration("", home); d.HasErrors() {
		fmt.Fprintln(os.Stderr, d)
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

// setupHome points HOME at a fresh directory where "svibe admin setup
// claude-code" has run, for tests that need an isolated home on a machine
// with the integration installed, and returns it.
func setupHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if _, _, d := (hostint.ClaudeCode{Executable: testSvibePath}).InstallIntegration("", home); d.HasErrors() {
		t.Fatal(d)
	}
	return home
}
