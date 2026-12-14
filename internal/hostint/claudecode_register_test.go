package hostint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint/claudefake"
)

// Claude Code registration, status, and deactivation (spec D3, D12, R-15).

// publishMarketplace writes a published marketplace for repo and returns its
// name.
func publishMarketplace(t *testing.T, repo, pack string) string {
	t.Helper()
	dir := marketplaceDir(repo)
	name := MarketplaceName(pack, dir)
	p := filepath.Join(dir, ".claude-plugin", "marketplace.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"name":"`+name+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return name
}

func writeLocalSettings(t *testing.T, repo string, v any) {
	t.Helper()
	p := localSettingsPath(repo)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(v)
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func marketplaceEntryAt(path string) map[string]any {
	return map[string]any{"source": map[string]any{"source": "directory", "path": path}}
}

func codes(d diag.Diagnostics) string {
	var out []string
	for _, x := range d {
		out = append(out, string(x.Severity)+":"+x.Code)
	}
	return strings.Join(out, ",")
}

func TestRegisterRunsTheCLIAtLocalScope(t *testing.T) {
	repo := t.TempDir()
	name := publishMarketplace(t, repo, "proj")
	fake := claudefake.New()
	cc := ClaudeCode{Runner: fake.Run}

	cfg, changed, d := cc.Register(repo)
	if len(d) > 0 || !changed || cfg != localSettingsPath(repo) {
		t.Fatalf("cfg=%q changed=%v diags=%s", cfg, changed, codes(d))
	}
	want := []string{
		repo + ": plugin marketplace add " + marketplaceDir(repo) + " --scope local",
		repo + ": plugin install svibe@" + name + " --scope local",
	}
	if strings.Join(fake.Calls, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(fake.Calls, "\n"), strings.Join(want, "\n"))
	}
	if st := cc.Status(repo, ""); !st.Registered || len(st.Diagnostics) > 0 {
		t.Errorf("status after register: %+v", st)
	}
	if !cc.HasRegistration(repo) {
		t.Error("HasRegistration should see the owned entry")
	}

	// A current registration is left alone after a read-only install check.
	fake.Calls = nil
	if _, changed, d := cc.Register(repo); changed || len(d) > 0 || strings.Join(fake.Calls, "\n") != repo+": plugin list --json" {
		t.Fatalf("re-register: changed=%v diags=%s calls=%v", changed, codes(d), fake.Calls)
	}
}

func TestRegistrationRepairsMissingInstallRecord(t *testing.T) {
	repo := t.TempDir()
	name := publishMarketplace(t, repo, "proj")
	fake := claudefake.New()
	cc := ClaudeCode{Runner: fake.Run}
	if _, changed, d := cc.Register(repo); !changed || len(d) != 0 {
		t.Fatalf("register: changed=%v diagnostics=%v", changed, d)
	}
	delete(fake.Installed[repo], pluginKey(name))
	if st := cc.Status(repo, ""); st.Registered || codes(st.Diagnostics) != "warning:status.not-registered" {
		t.Fatalf("missing install: %+v", st)
	}
	if _, changed, d := cc.Register(repo); !changed || len(d) != 0 || !fake.Installed[repo][pluginKey(name)] {
		t.Fatalf("repair: changed=%v diagnostics=%v installs=%v", changed, d, fake.Installed)
	}
	fake.Fail = "plugin list"
	if st := cc.Status(repo, ""); st.Registered || codes(st.Diagnostics) != "warning:status.claude-code.installation-unknown" {
		t.Fatalf("unverifiable install: %+v", st)
	}
}

func TestRegisterRepairsADisabledPlugin(t *testing.T) {
	repo := t.TempDir()
	name := publishMarketplace(t, repo, "proj")
	writeLocalSettings(t, repo, map[string]any{
		"extraKnownMarketplaces": map[string]any{name: marketplaceEntryAt(marketplaceDir(repo))},
		"enabledPlugins":         map[string]any{"svibe@" + name: false},
	})
	fake := claudefake.New()
	if _, changed, d := (ClaudeCode{Runner: fake.Run}).Register(repo); !changed || len(d) > 0 {
		t.Fatalf("changed=%v diags=%s", changed, codes(d))
	}
	if len(fake.Calls) != 2 {
		t.Errorf("want add and install, got %v", fake.Calls)
	}
}

func TestRegisterBeforePublishIsPending(t *testing.T) {
	repo := t.TempDir()
	fake := claudefake.New()
	cfg, changed, d := ClaudeCode{Runner: fake.Run}.Register(repo)
	if cfg != "" || changed || d.HasErrors() || codes(d) != "warning:hostint.claude-code.unpublished" {
		t.Fatalf("cfg=%q changed=%v diags=%s", cfg, changed, codes(d))
	}
	if len(fake.Calls) > 0 {
		t.Errorf("claude must not run without a snapshot: %v", fake.Calls)
	}
}

// TestRegisterWithoutClaudeWarnsWithCommands: a missing claude never fails
// init; the warning carries both exact commands.
func TestRegisterWithoutClaudeWarnsWithCommands(t *testing.T) {
	repo := t.TempDir()
	name := publishMarketplace(t, repo, "proj")
	fake := claudefake.New()
	fake.Missing = true

	cfg, changed, d := ClaudeCode{Runner: fake.Run}.Register(repo)
	if cfg != "" || changed || d.HasErrors() || len(d) != 1 {
		t.Fatalf("cfg=%q changed=%v diags=%s", cfg, changed, codes(d))
	}
	msg := d[0].Message
	for _, want := range []string{
		"not on PATH",
		"claude plugin marketplace add " + filepath.ToSlash(marketplaceDir(repo)) + " --scope local",
		"claude plugin install svibe@" + name + " --scope local",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("warning lacks %q:\n%s", want, msg)
		}
	}
}

func TestRegisterInstallFailureNamesOnlyTheRemainingCommand(t *testing.T) {
	repo := t.TempDir()
	publishMarketplace(t, repo, "proj")
	fake := claudefake.New()
	fake.Fail = "install"

	_, changed, d := ClaudeCode{Runner: fake.Run}.Register(repo)
	if changed || d.HasErrors() || len(d) != 1 {
		t.Fatalf("changed=%v diags=%s", changed, codes(d))
	}
	if strings.Contains(d[0].Message, "marketplace add") || !strings.Contains(d[0].Message, "plugin install") {
		t.Errorf("warning should name only the install step:\n%s", d[0].Message)
	}
}

// TestDeactivateRemovesEveryOwnedRegistration covers the current name, a
// stale name from a moved repository, and entries svibe does not own.
func TestDeactivateRemovesEveryOwnedRegistration(t *testing.T) {
	repo := t.TempDir()
	fake := claudefake.New()
	cc := ClaudeCode{Runner: fake.Run}
	name := publishMarketplace(t, repo, "proj")
	if _, _, d := cc.Register(repo); len(d) > 0 {
		t.Fatal(codes(d))
	}

	// A registration made before the repository moved, under its old path.
	oldDir := "/old/place/repo/.structured-vibe/generated/claude-code/marketplace"
	stale := MarketplaceName("proj", oldDir)
	fake.Global[stale] = oldDir
	raw, _ := os.ReadFile(localSettingsPath(repo))
	var all map[string]any
	_ = json.Unmarshal(raw, &all)
	known := all["extraKnownMarketplaces"].(map[string]any)
	enabled := all["enabledPlugins"].(map[string]any)
	known[stale] = marketplaceEntryAt(oldDir)
	enabled["svibe@"+stale] = true
	// Not svibe's: a foreign name, and a svibe-like name elsewhere.
	known["team-tools"] = marketplaceEntryAt("/opt/team/marketplace")
	enabled["lint@team-tools"] = true
	known["structured-vibe-imposter-00000000"] = marketplaceEntryAt("/opt/other/marketplace")
	all["model"] = "keep-me"
	writeLocalSettings(t, repo, all)

	if got := codes(cc.Status(repo, "").Diagnostics); got != "warning:status.stale-registration" {
		t.Errorf("status warnings = %s, want one stale registration", got)
	}

	fake.Calls = nil
	cfg, changed, d := cc.Deactivate(repo)
	if !changed || len(d) > 0 || cfg != localSettingsPath(repo) {
		t.Fatalf("cfg=%q changed=%v diags=%s", cfg, changed, codes(d))
	}
	joined := strings.Join(fake.Calls, "\n")
	for _, n := range []string{name, stale} {
		if !strings.Contains(joined, "plugin uninstall svibe@"+n+" --scope local") ||
			!strings.Contains(joined, "plugin marketplace remove "+n) {
			t.Errorf("%s was not uninstalled and removed:\n%s", n, joined)
		}
	}
	if strings.Contains(joined, "team-tools") || strings.Contains(joined, "imposter") {
		t.Errorf("touched an entry svibe does not own:\n%s", joined)
	}
	for _, n := range []string{name, stale} {
		if _, ok := fake.Global[n]; ok {
			t.Errorf("%s still in the machine-global list", n)
		}
	}
	if cc.HasRegistration(repo) {
		t.Error("an owned registration survived")
	}
	after := readFileT(t, localSettingsPath(repo))
	for _, keep := range []string{"team-tools", "lint@team-tools", "imposter", "keep-me"} {
		if !strings.Contains(after, keep) {
			t.Errorf("unrelated %q lost:\n%s", keep, after)
		}
	}

	// Idempotent: nothing listed, nothing run.
	fake.Calls = nil
	if _, changed, d := cc.Deactivate(repo); changed || len(d) > 0 || len(fake.Calls) > 0 {
		t.Fatalf("second run: changed=%v diags=%s calls=%v", changed, codes(d), fake.Calls)
	}
}

func TestDeactivateWithoutClaudeWarnsWithEveryCommand(t *testing.T) {
	repo := t.TempDir()
	fake := claudefake.New()
	name := publishMarketplace(t, repo, "proj")
	if _, _, d := (ClaudeCode{Runner: fake.Run}).Register(repo); len(d) > 0 {
		t.Fatal(codes(d))
	}
	fake.Missing, fake.Calls = true, nil
	_, changed, d := ClaudeCode{Runner: fake.Run}.Deactivate(repo)
	if changed || d.HasErrors() || len(d) != 1 {
		t.Fatalf("changed=%v diags=%s", changed, codes(d))
	}
	for _, want := range []string{"plugin uninstall svibe@" + name + " --scope local", "plugin marketplace remove " + name} {
		if !strings.Contains(d[0].Message, want) {
			t.Errorf("warning lacks %q:\n%s", want, d[0].Message)
		}
	}
	if len(fake.Calls) != 1 {
		t.Errorf("should stop at the first not-found, got %v", fake.Calls)
	}
}

func TestStatusReportsUnregisteredAndUnreadable(t *testing.T) {
	repo := t.TempDir()
	publishMarketplace(t, repo, "proj")
	st := ClaudeCode{}.Status(repo, "")
	if st.Registered || codes(st.Diagnostics) != "warning:status.not-registered" {
		t.Errorf("unregistered: %+v", st)
	}

	if err := os.MkdirAll(filepath.Dir(localSettingsPath(repo)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localSettingsPath(repo), []byte("{nope"), 0o644); err != nil {
		t.Fatal(err)
	}
	st = ClaudeCode{}.Status(repo, "")
	if codes(st.Diagnostics) != "warning:status.claude-code.settings-invalid" {
		t.Errorf("unreadable: %s", codes(st.Diagnostics))
	}
	if (ClaudeCode{}).HasRegistration(repo) {
		t.Error("an unreadable file has no detectable registration")
	}
}

func TestOwnedPath(t *testing.T) {
	for p, want := range map[string]bool{
		"/a/b/.structured-vibe/generated/claude-code/marketplace":   true,
		"/a/b/.structured-vibe/generated/claude-code/marketplace/":  true,
		"/a/b/.structured-vibe/generated/opencode/skills":           false,
		"/a/b/my.structured-vibe/generated/claude-code/marketplace": false,
		"/a/b/.structured-vibe/generated/claude-code/marketplace/x": false,
		"": false,
	} {
		if got := ownedPath(p); got != want {
			t.Errorf("ownedPath(%q) = %v, want %v", p, got, want)
		}
	}
	// Native separators (backslashes on Windows) match too.
	native := filepath.Join("x", ".structured-vibe", "generated", "claude-code", "marketplace")
	if !ownedPath(native) {
		t.Errorf("ownedPath(%q) = false", native)
	}
}

func readFileT(t *testing.T, p string) string {
	t.Helper()
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestRegisterRefusesASnapshotFromAnotherLocation: after a move the
// published name carries the old path's hash; registering it would repoint
// that name, so Register stops and asks for a sync.
func TestRegisterRefusesASnapshotFromAnotherLocation(t *testing.T) {
	repo := t.TempDir()
	dir := marketplaceDir(repo)
	stale := MarketplaceName("proj", "/old/place/.structured-vibe/generated/claude-code/marketplace")
	p := filepath.Join(dir, ".claude-plugin", "marketplace.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"name":"`+stale+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if PublishedHere(repo) {
		t.Fatal("a snapshot named for another location is not published here")
	}
	fake := claudefake.New()
	_, changed, d := ClaudeCode{Runner: fake.Run}.Register(repo)
	if changed || codes(d) != "warning:hostint.claude-code.moved" || len(fake.Calls) > 0 {
		t.Fatalf("changed=%v diags=%s calls=%v", changed, codes(d), fake.Calls)
	}
}
