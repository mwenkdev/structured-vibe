package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/paths"
	"github.com/mwenkdev/structured-vibe/internal/sync"
)

// Claude Code snapshot publication through the CLI (spec D2, D3, D10, M2).

func claudeRoot(repo string) string {
	return hostint.ClaudeCode{}.SnapshotRoot(repo, "")
}

func marketplaceNameIn(t *testing.T, repo string) string {
	t.Helper()
	var m struct {
		Name string `json:"name"`
	}
	raw := readFile(t, filepath.Join(claudeRoot(repo), "marketplace", ".claude-plugin", "marketplace.json"))
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	return m.Name
}

// TestClaudeCodeOnlyProjectSyncs: [claude-code] publishes the D2 layout, with
// the state file and lock outside the marketplace/ swap unit, and the former
// harness.unsupported path no longer fires anywhere.
func TestClaudeCodeOnlyProjectSyncs(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan", "sv-review")
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [claude-code]\n")

	for _, cmd := range [][]string{{"init"}, {"sync", "--json"}, {"status"}} {
		got := runHost(t, configHome, repo, m, cmd...)
		if got.err != nil {
			t.Fatalf("%v: %v\n%s", cmd, got.err, got.stderr)
		}
		if strings.Contains(got.stderr, "harness.unsupported") {
			t.Errorf("%v still reports claude-code unsupported:\n%s", cmd, got.stderr)
		}
		// Status must not suggest an admin command that does not exist yet.
		if strings.Contains(got.stdout, "admin setup claude-code") {
			t.Errorf("%v hints a nonexistent admin command:\n%s", cmd, got.stdout)
		}
	}

	root := claudeRoot(repo)
	for _, rel := range []string{
		"marketplace/.claude-plugin/marketplace.json",
		"marketplace/plugin/.claude-plugin/plugin.json",
		"marketplace/plugin/skills/sv-plan/SKILL.md",
		"marketplace/plugin/skills/sv-review/SKILL.md",
		sync.StateFileName,
		sync.LockFileName,
	} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("%s missing: %v", rel, err)
		}
	}
	for _, outside := range []string{sync.StateFileName, sync.LockFileName} {
		if _, err := os.Stat(filepath.Join(root, "marketplace", outside)); err == nil {
			t.Errorf("%s must live outside the swap unit", outside)
		}
	}
	// Nothing is written into user-owned host directories (D2).
	if _, err := os.Stat(filepath.Join(repo, ".claude")); err == nil {
		t.Error("sync wrote into .claude/")
	}
	if opencodeJSONExists(repo) || dirExists(paths.OpenCodeSnapshotDir(repo)) {
		t.Error("a Claude-Code-only project got OpenCode output")
	}
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// TestClaudeCodeSkillsAreByteIdentical: skill directories are copied
// verbatim, supporting files included; skill text is never rewritten.
func TestClaudeCodeSkillsAreByteIdentical(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [claude-code]\n")

	src := filepath.Join(paths.CoreDir(configHome), "skills", "sv-plan")
	extra := filepath.Join(src, "references", "notes.md")
	if err := os.MkdirAll(filepath.Dir(extra), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extra, []byte("see sv-review\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := runHost(t, configHome, repo, m, "sync"); got.err != nil {
		t.Fatalf("sync: %v\n%s", got.err, got.stderr)
	}
	dst := filepath.Join(claudeRoot(repo), "marketplace", "plugin", "skills", "sv-plan")
	for _, rel := range []string{"SKILL.md", "references/notes.md"} {
		want := readFile(t, filepath.Join(src, filepath.FromSlash(rel)))
		if got := readFile(t, filepath.Join(dst, filepath.FromSlash(rel))); got != want {
			t.Errorf("%s differs:\n%q\nwant\n%q", rel, got, want)
		}
	}
}

// TestBothHarnessesSyncInOneTransaction: [opencode, claude-code] publishes
// both hosts through one D10 transaction.
func TestBothHarnessesSyncInOneTransaction(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [opencode, claude-code]\n")

	got := runHost(t, configHome, repo, m, "sync", "--json")
	if got.err != nil {
		t.Fatalf("sync: %v\n%s", got.err, got.stderr)
	}
	var outcomes []string
	for _, h := range jsonResult(t, got.stdout)["harnesses"].([]any) {
		hm := h.(map[string]any)
		outcomes = append(outcomes, hm["name"].(string)+"="+hm["outcome"].(string))
	}
	if strings.Join(outcomes, ",") != "claude-code=published,opencode=published" {
		t.Errorf("outcomes = %v", outcomes)
	}

	fpOC, err := sync.ReadState(paths.OpenCodeSnapshotDir(repo))
	if err != nil {
		t.Fatal(err)
	}
	fpCC, err := sync.ReadState(claudeRoot(repo))
	if err != nil {
		t.Fatal(err)
	}
	if fpOC.Fingerprint != fpCC.Fingerprint || fpOC.SyncedAt != fpCC.SyncedAt {
		t.Errorf("hosts published from different transactions: %+v vs %+v", fpOC, fpCC)
	}
}

// TestMarketplaceNamesDifferPerRepository: two repositories, and two clones
// of the same project (same pack name), get different marketplace names (D3).
func TestMarketplaceNamesDifferPerRepository(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")

	var names []string
	for _, packName := range []string{"alpha", "beta", "alpha"} {
		repo := newRepo(t)
		if err := os.MkdirAll(paths.ProjectPackDir(repo), 0o755); err != nil {
			t.Fatal(err)
		}
		manifest := "name: " + packName + "\nversion: 0.1.0\nharnesses: [claude-code]\n"
		if err := os.WriteFile(manifestPathOf(repo), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := runHost(t, configHome, repo, m, "sync"); got.err != nil {
			t.Fatalf("sync: %v\n%s", got.err, got.stderr)
		}
		name := marketplaceNameIn(t, repo)
		want := hostint.MarketplaceName(packName, filepath.Join(claudeRoot(repo), "marketplace"))
		if name != want || !strings.HasPrefix(name, "structured-vibe-"+packName+"-") {
			t.Errorf("marketplace name = %q, want %q", name, want)
		}
		names = append(names, name)
	}
	if names[0] == names[1] || names[0] == names[2] || names[1] == names[2] {
		t.Errorf("marketplace names collide: %v", names)
	}
}

// TestStatusReportsClaudeCodeSnapshotState: missing, current, then stale.
func TestStatusReportsClaudeCodeSnapshotState(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [claude-code]\n")

	state := func() string {
		t.Helper()
		got := runHost(t, configHome, repo, m, "status", "--json")
		if got.err != nil {
			t.Fatalf("status: %v\n%s", got.err, got.stderr)
		}
		h := jsonResult(t, got.stdout)["harnesses"].([]any)[0].(map[string]any)
		if h["name"] != "claude-code" {
			t.Fatalf("harness = %v", h)
		}
		return h["state"].(string)
	}

	if s := state(); s != stateMissing {
		t.Errorf("before sync: %s", s)
	}
	runHost(t, configHome, repo, m, "sync")
	if s := state(); s != stateCurrent {
		t.Errorf("after sync: %s", s)
	}
	skill := filepath.Join(paths.CoreDir(configHome), "skills", "sv-plan", "SKILL.md")
	if err := os.WriteFile(skill, []byte(readFile(t, skill)+"\nedited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := state(); s != stateStale {
		t.Errorf("after a source edit: %s", s)
	}
}

// TestAdminDoesNotOfferClaudeCodeYet: admin's targets are unchanged until the
// Claude Code hooks exist (sv-bj8.11).
func TestAdminDoesNotOfferClaudeCodeYet(t *testing.T) {
	configHome := t.TempDir()
	got := runCLI(t, configHome, t.TempDir(), "admin", "setup", "claude-code")
	if ee, ok := got.err.(*ExitError); !ok || ee.Code != 2 {
		t.Errorf("admin setup claude-code: want a usage error, got %v\n%s", got.err, got.stderr)
	}
}
