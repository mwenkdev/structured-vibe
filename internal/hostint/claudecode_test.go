package hostint

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/pack"
	"github.com/mwenkdev/structured-vibe/internal/resolve"
)

func TestEveryValidHarnessHasAHost(t *testing.T) {
	for _, name := range pack.KnownHarnesses {
		if _, ok := Lookup(name); !ok {
			t.Errorf("valid harness %q has no host implementation", name)
		}
	}
	if len(Known()) != len(pack.KnownHarnesses) {
		t.Errorf("hosts %d, valid harnesses %d", len(Known()), len(pack.KnownHarnesses))
	}
}

func TestMarketplaceName(t *testing.T) {
	a := MarketplaceName("proj", "/repo-a/.structured-vibe/generated/claude-code/marketplace")
	b := MarketplaceName("proj", "/repo-b/.structured-vibe/generated/claude-code/marketplace")
	if a == b {
		t.Error("different paths share a name")
	}
	if a != MarketplaceName("proj", "/repo-a/.structured-vibe/generated/claude-code/marketplace/") {
		t.Error("name depends on a trailing separator")
	}
	if !strings.HasPrefix(a, "structured-vibe-proj-") || len(a) != len("structured-vibe-proj-")+8 {
		t.Errorf("name %q is not structured-vibe-<pack>-<8 hex>", a)
	}
}

// stageClaude stages a snapshot of one skill into a fresh directory.
func stageClaude(t *testing.T) (string, string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "sv-plan")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"),
		[]byte("---\nname: sv-plan\ndescription: Plan things carefully for testing.\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	swap := "/repo/.structured-vibe/generated/claude-code/marketplace"
	d := ClaudeCode{}.StageSnapshot(dir, PublishContext{
		Skills:       []resolve.Resolved{{Name: "sv-plan", Dir: src}},
		ProjectRoot:  "/repo",
		PackName:     "proj",
		SwapDir:      swap,
		SvibeVersion: "1.2.3",
	})
	if d.HasErrors() {
		t.Fatalf("stage: %+v", d.Errors())
	}
	return dir, swap
}

func TestClaudeCodeStageLayout(t *testing.T) {
	dir, swap := stageClaude(t)

	var market struct {
		Name    string `json:"name"`
		Plugins []struct {
			Name   string `json:"name"`
			Source string `json:"source"`
		} `json:"plugins"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, ".claude-plugin", "marketplace.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &market); err != nil {
		t.Fatal(err)
	}
	if market.Name != MarketplaceName("proj", swap) {
		t.Errorf("marketplace name = %q", market.Name)
	}
	if len(market.Plugins) != 1 || market.Plugins[0].Name != "svibe" || market.Plugins[0].Source != "./plugin" {
		t.Errorf("plugins = %+v, want one svibe plugin with source ./plugin", market.Plugins)
	}

	var plugin struct {
		Name, Version, Description string
	}
	raw, err = os.ReadFile(filepath.Join(dir, "plugin", ".claude-plugin", "plugin.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &plugin); err != nil {
		t.Fatal(err)
	}
	if plugin.Name != "svibe" || plugin.Version != "1.2.3" || !strings.Contains(plugin.Description, "svibe:<") {
		t.Errorf("plugin.json = %+v", plugin)
	}

	if _, err := os.Stat(filepath.Join(dir, "plugin", "skills", "sv-plan", "SKILL.md")); err != nil {
		t.Errorf("skill not staged: %v", err)
	}
}

// TestClaudeCodeManifestsPassClaudeValidate runs the real validator. It is
// opt-in so the default suite never depends on an installed claude:
// SVIBE_TEST_CLAUDE_VALIDATE=1 go test ./internal/hostint/
func TestClaudeCodeManifestsPassClaudeValidate(t *testing.T) {
	if os.Getenv("SVIBE_TEST_CLAUDE_VALIDATE") != "1" {
		t.Skip("set SVIBE_TEST_CLAUDE_VALIDATE=1 to run claude plugin validate")
	}
	claude, err := exec.LookPath("claude")
	if err != nil {
		t.Fatalf("claude not on PATH: %v", err)
	}
	dir, _ := stageClaude(t)
	for _, target := range []string{dir, filepath.Join(dir, "plugin")} {
		out, err := exec.Command(claude, "plugin", "validate", "--strict", target).CombinedOutput()
		if err != nil {
			t.Errorf("claude plugin validate --strict %s: %v\n%s", target, err, out)
		}
	}
}
