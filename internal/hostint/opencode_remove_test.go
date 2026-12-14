package hostint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/paths"
)

// OpenCode deactivation and integration removal (multi-host spec D12, D4).

func writeConfig(t *testing.T, root, name, body string) string {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUnregisterRemovesOnlyTheSnapshotEntry(t *testing.T) {
	root := t.TempDir()
	p := writeConfig(t, root, "opencode.json", `{
  "$schema": "https://opencode.ai/config.json",
  "model": "anthropic/claude-opus-5",
  "permission": { "edit": "ask" },
  "skills": { "paths": ["my-team-skills", "`+paths.OpenCodeSkillsRelPath+`", "/abs/other"], "extra": 1 }
}`)

	cfgPath, changed, d := OpenCode{}.Deactivate(root)
	if d.HasErrors() || len(d.Warnings()) > 0 || !changed || cfgPath != p {
		t.Fatalf("changed=%v path=%q diags=%+v", changed, cfgPath, d)
	}

	cfg := readConfig(t, p)
	if got := skillsPaths(t, cfg); strings.Join(got, ",") != "my-team-skills,/abs/other" {
		t.Errorf("skills.paths = %v, want the other entries in order", got)
	}
	if cfg["model"] != "anthropic/claude-opus-5" || cfg["permission"] == nil ||
		cfg["$schema"] == nil || cfg["skills"].(map[string]any)["extra"] != float64(1) {
		t.Errorf("unrelated settings lost: %v", cfg)
	}
	if (OpenCode{}).HasRegistration(root) {
		t.Error("registration still reported after deactivation")
	}

	// Idempotent.
	before, _ := os.ReadFile(p)
	if _, changed, d := (OpenCode{}).Deactivate(root); changed || len(d) > 0 {
		t.Fatalf("second run: changed=%v diags=%+v", changed, d)
	}
	after, _ := os.ReadFile(p)
	if string(before) != string(after) {
		t.Error("second run rewrote the config")
	}
}

// TestUnregisterDropsAnEmptiedPathsKey: an empty project skills.paths would
// replace the user's global entries, so the key goes rather than staying [].
func TestUnregisterDropsAnEmptiedPathsKey(t *testing.T) {
	root := t.TempDir()
	p := writeConfig(t, root, "opencode.json",
		`{"lsp": true, "skills": {"paths": ["`+paths.OpenCodeSkillsRelPath+`"]}}`)

	if _, changed, d := (OpenCode{}).Deactivate(root); !changed || len(d) > 0 {
		t.Fatalf("changed=%v diags=%+v", changed, d)
	}
	cfg := readConfig(t, p)
	if _, ok := cfg["skills"]; ok {
		t.Errorf("emptied skills object should be removed: %v", cfg)
	}
	if cfg["lsp"] != true {
		t.Error("lsp lost")
	}
}

func TestUnregisterUsesJsonc(t *testing.T) {
	root := t.TempDir()
	p := writeConfig(t, root, "opencode.jsonc", "// project config\n"+
		`{"skills": {"paths": ["`+paths.OpenCodeSkillsRelPath+`", "mine"]}}`)

	if _, changed, d := (OpenCode{}).Deactivate(root); !changed || len(d) > 0 {
		t.Fatalf("changed=%v diags=%+v", changed, d)
	}
	if got := skillsPaths(t, readConfig(t, p)); len(got) != 1 || got[0] != "mine" {
		t.Errorf("skills.paths = %v", got)
	}
	if _, err := os.Stat(filepath.Join(root, "opencode.json")); !os.IsNotExist(err) {
		t.Error("deactivation must not create opencode.json")
	}
}

func TestUnregisterWithoutConfigIsANoOp(t *testing.T) {
	root := t.TempDir()
	if _, changed, d := (OpenCode{}).Deactivate(root); changed || len(d) > 0 {
		t.Fatalf("changed=%v diags=%+v", changed, d)
	}
	if _, err := os.Stat(filepath.Join(root, "opencode.json")); !os.IsNotExist(err) {
		t.Error("deactivation must not create a config")
	}
}

// TestUnregisterRefusesUnparseableConfig: the file is left alone and the
// warning names the exact manual step.
func TestUnregisterRefusesUnparseableConfig(t *testing.T) {
	root := t.TempDir()
	broken := `{ "skills": { "paths": [ "` + paths.OpenCodeSkillsRelPath + `", oops`
	p := writeConfig(t, root, "opencode.json", broken)

	_, changed, d := OpenCode{}.Deactivate(root)
	if changed || d.HasErrors() {
		t.Fatalf("changed=%v errs=%+v", changed, d.Errors())
	}
	w := d.Warnings()
	if len(w) != 1 || w[0].Code != "hostint.config.invalid" ||
		!strings.Contains(w[0].Message, paths.OpenCodeSkillsRelPath) ||
		!strings.Contains(w[0].Message, "by hand") {
		t.Fatalf("want a manual-step warning, got %+v", w)
	}
	if raw, _ := os.ReadFile(p); string(raw) != broken {
		t.Error("the unparseable config was modified")
	}
}

func TestRemoveIntegrationDeletesOnlyThePlugin(t *testing.T) {
	home := t.TempDir()
	dir := UserPluginDir(home)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "someone-else.js")
	for _, p := range []string{InstalledPluginPath(home), other} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	path, removed, d := OpenCode{}.RemoveIntegration(home)
	if d.HasErrors() || !removed || path != InstalledPluginPath(home) {
		t.Fatalf("path=%q removed=%v errs=%+v", path, removed, d.Errors())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("svibe.js still present")
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("another plugin was touched: %v", err)
	}

	// Not installed: a no-op success.
	if _, removed, d := (OpenCode{}).RemoveIntegration(home); removed || len(d) > 0 {
		t.Fatalf("second run: removed=%v diags=%+v", removed, d)
	}
}
