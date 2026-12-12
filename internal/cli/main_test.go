package cli

import (
	"errors"
	"fmt"
	"os"
	"testing"
)

// errClaudeInTests is what the claude CLI "returns" in these tests unless a
// test injects its own runner.
var errClaudeInTests = errors.New("claude CLI disabled in tests")

// TestMain stops every test from running the real claude CLI, which would
// change the machine's Claude Code configuration. Tests that exercise
// registration inject a fake through Env.ClaudeRunner.
func TestMain(m *testing.M) {
	defaultClaudeRunner = func(_ string, args ...string) ([]byte, error) {
		return nil, fmt.Errorf("%w: %v", errClaudeInTests, args)
	}
	os.Exit(m.Run())
}
