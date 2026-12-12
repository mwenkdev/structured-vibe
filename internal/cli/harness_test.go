package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/pack"
	"github.com/mwenkdev/structured-vibe/internal/paths"
)

// Effective harnesses, migration warning and multi-host output (spec D1,
// D11, H-07, H-08).

// expectNoneConfigured asserts a command failed with harness.none-configured
// as its only error.
func expectNoneConfigured(t *testing.T, cmd string, got runOutput) {
	t.Helper()
	if got.err == nil {
		t.Errorf("%s should fail with no harness configured", cmd)
		return
	}
	if !strings.Contains(got.stderr, "(harness.none-configured)") {
		t.Errorf("%s: want harness.none-configured, stderr:\n%s", cmd, got.stderr)
	}
	if n := strings.Count(got.stderr, "error:"); n != 1 {
		t.Errorf("%s: want harness.none-configured as the only error, got %d:\n%s",
			cmd, n, got.stderr)
	}
}

// writeProjectManifest writes the project pack manifest with extra lines and
// returns its path.
func writeProjectManifest(t *testing.T, repo, extra string) string {
	t.Helper()
	dir := paths.ProjectPackDir(repo)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, pack.ManifestName)
	if err := os.WriteFile(p, []byte("name: proj\nversion: 0.1.0\n"+extra), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// newHarnessRepo is a Git repository whose project declares OpenCode.
func newHarnessRepo(t *testing.T) string {
	t.Helper()
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [opencode]\n")
	return repo
}

// writeOpenCodeRegistration writes a project opencode.json that lists the
// svibe snapshot, the legacy registration evidence.
func writeOpenCodeRegistration(t *testing.T, repo string) {
	t.Helper()
	body := `{"skills": {"paths": ["` + paths.OpenCodeSkillsRelPath + `"]}}` + "\n"
	if err := os.WriteFile(filepath.Join(repo, "opencode.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// jsonResult decodes the envelope's result as a generic map.
func jsonResult(t *testing.T, stdout string) map[string]any {
	t.Helper()
	var env struct {
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("stdout not JSON: %v\n%s", err, stdout)
	}
	return env.Result
}

func harnessNames(t *testing.T, result map[string]any) []string {
	t.Helper()
	list, ok := result["harnesses"].([]any)
	if !ok {
		t.Fatalf("result has no harnesses array: %v", result)
	}
	var out []string
	for _, h := range list {
		out = append(out, h.(map[string]any)["name"].(string))
	}
	return out
}

// --- effective harnesses ----------------------------------------------------

// TestNoHarnessFailsProjectCommands: a Git repository with no harness line
// and no OpenCode evidence fails every project command, with or without a
// project pack.
func TestNoHarnessFailsProjectCommands(t *testing.T) {
	commands := [][]string{
		{"sync"}, {"status"}, {"resolve"}, {"validate"},
		{"advise", "--skill", "sv-plan", "--model", "x"},
	}
	for _, withPack := range []bool{false, true} {
		configHome := t.TempDir()
		m := newCore(t, configHome, "sv-plan")
		repo := newRepo(t)
		if withPack {
			writeProjectManifest(t, repo, "")
		}
		for _, args := range commands {
			expectNoneConfigured(t, strings.Join(args, " "),
				runHost(t, configHome, repo, m, args...))
		}
		if _, err := os.Stat(filepath.Join(paths.OpenCodeSnapshotDir(repo), "skills")); err == nil {
			t.Error("a failed sync published an OpenCode snapshot")
		}
	}
}

// TestExemptCommandsRunWithoutHarness: init, admin, version, help and
// validate of a single pack never need a harness.
func TestExemptCommandsRunWithoutHarness(t *testing.T) {
	configHome := t.TempDir()
	m := newRelease(t, configHome)
	repo := newRepo(t)
	t.Setenv("HOME", t.TempDir())

	packRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(packRoot, pack.ManifestName),
		[]byte("name: lone\nversion: 0.1.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"version"}, {"help"}, {"admin", "setup", "opencode"}, {"admin", "update"},
		{"validate", packRoot}, {"init"},
	} {
		if got := runHost(t, configHome, repo, m, args...); got.err != nil {
			t.Errorf("%v must run without a harness: %v\n%s", args, got.err, got.stderr)
		}
	}
}

// TestExplicitHarnessLineIsUsedAsIs: a declared line wins with no evidence
// and no registration, and no migration warning is emitted.
func TestExplicitHarnessLineIsUsedAsIs(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newHarnessRepo(t)

	got := runHost(t, configHome, repo, m, "sync", "--json")
	if got.err != nil {
		t.Fatalf("sync: %v\n%s", got.err, got.stderr)
	}
	if names := harnessNames(t, jsonResult(t, got.stdout)); strings.Join(names, ",") != "opencode" {
		t.Errorf("harnesses = %v", names)
	}
	if strings.Contains(got.stderr, "harness.migration-needed") {
		t.Errorf("a declared project must not get the migration warning:\n%s", got.stderr)
	}
	for _, cmd := range []string{"resolve", "validate"} {
		if got := runHost(t, configHome, repo, m, cmd); got.err != nil {
			t.Errorf("%s: %v\n%s", cmd, got.err, got.stderr)
		}
	}
}

// TestLegacyEvidenceYieldsOpenCode covers both kinds of evidence, with and
// without a project pack, and the migration warning (H-07).
func TestLegacyEvidenceYieldsOpenCode(t *testing.T) {
	cases := []struct {
		name     string
		withPack bool
		setup    func(t *testing.T, repo string)
	}{
		{"opencode.json registration, no pack", false, writeOpenCodeRegistration},
		{"opencode.json registration, pack without line", true, writeOpenCodeRegistration},
		{"published skills/ swap unit", true, func(t *testing.T, repo string) {
			if err := os.MkdirAll(filepath.Join(paths.OpenCodeSnapshotDir(repo), "skills"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			configHome := t.TempDir()
			m := newCore(t, configHome, "sv-plan")
			repo := newRepo(t)
			manifest := filepath.Join(paths.ProjectPackDir(repo), pack.ManifestName)
			if tc.withPack {
				manifest = writeProjectManifest(t, repo, "")
			}
			tc.setup(t, repo)
			before, _ := os.ReadFile(manifest)

			for _, cmd := range []string{"sync", "status"} {
				got := runHost(t, configHome, repo, m, cmd, "--json")
				if got.err != nil {
					t.Fatalf("%s: %v\n%s", cmd, got.err, got.stderr)
				}
				if !strings.Contains(got.stderr, "harness.migration-needed") {
					t.Errorf("%s: want harness.migration-needed:\n%s", cmd, got.stderr)
				}
				if names := harnessNames(t, jsonResult(t, got.stdout)); strings.Join(names, ",") != "opencode" {
					t.Errorf("%s: harnesses = %v", cmd, names)
				}
			}

			// Sync still published OpenCode.
			if _, err := os.Stat(filepath.Join(snapshotSkills(repo), "sv-plan", "SKILL.md")); err != nil {
				t.Errorf("legacy project not published: %v", err)
			}
			// Neither command wrote the manifest (H-07).
			after, _ := os.ReadFile(manifest)
			if string(before) != string(after) {
				t.Errorf("manifest changed:\nbefore %q\nafter  %q", before, after)
			}

			// The other project commands work without the warning.
			for _, cmd := range []string{"resolve", "validate"} {
				got := runHost(t, configHome, repo, m, cmd)
				if got.err != nil {
					t.Errorf("%s: %v\n%s", cmd, got.err, got.stderr)
				}
				if strings.Contains(got.stderr, "harness.migration-needed") {
					t.Errorf("%s must not emit the migration warning", cmd)
				}
			}
		})
	}
}

// TestLockOnlyRootIsNotEvidence: a snapshot root holding only a lock file is
// not a published snapshot (R-11).
func TestLockOnlyRootIsNotEvidence(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	root := paths.OpenCodeSnapshotDir(repo)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".svibe-sync.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	expectNoneConfigured(t, "status", runHost(t, configHome, repo, m, "status"))
}

// TestHarnessFieldDoesNotChangeFingerprint: recording the field on a synced
// legacy project does not make its snapshot stale.
func TestHarnessFieldDoesNotChangeFingerprint(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	manifest := writeProjectManifest(t, repo, "")
	writeOpenCodeRegistration(t, repo)

	if got := runHost(t, configHome, repo, m, "sync"); got.err != nil {
		t.Fatalf("sync: %v\n%s", got.err, got.stderr)
	}
	if err := os.WriteFile(manifest, []byte(readFile(t, manifest)+"harnesses: [opencode]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := runHost(t, configHome, repo, m, "status", "--json")
	if got.err != nil {
		t.Fatalf("status: %v\n%s", got.err, got.stderr)
	}
	if state := statusState(t, got.stdout); state != stateCurrent {
		t.Errorf("state = %q after adding harnesses:, want current", state)
	}
}

// TestInvalidHarnessFieldFailsProjectCommands: a project manifest with an
// invalid field is a validation error for every project command.
func TestInvalidHarnessFieldFailsProjectCommands(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: []\n")

	got := runHost(t, configHome, repo, m, "validate")
	if got.err == nil || !strings.Contains(got.stderr, "pack.harnesses.empty") {
		t.Errorf("validate: want pack.harnesses.empty, err=%v\n%s", got.err, got.stderr)
	}
}

// --- configured-project coverage moved from the no-harness tests -------------

// TestStatusMissingWithDeclaredHarness: a configured project that has not
// synced reports missing.
func TestStatusMissingWithDeclaredHarness(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newHarnessRepo(t)

	got := runHost(t, configHome, repo, m, "status", "--json")
	if got.err != nil {
		t.Fatalf("status: %v\n%s", got.err, got.stderr)
	}
	if state := statusState(t, got.stdout); state != stateMissing {
		t.Errorf("state = %q, want %q", state, stateMissing)
	}
}

// TestStatusWarnsWhenDeclaredSnapshotNotRegistered: a synced snapshot the
// host is not pointed at is invisible, so status warns.
func TestStatusWarnsWhenDeclaredSnapshotNotRegistered(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newHarnessRepo(t) // declared, but never registered by init

	if got := runHost(t, configHome, repo, m, "sync"); got.err != nil {
		t.Fatalf("sync: %v\n%s", got.err, got.stderr)
	}
	got := runHost(t, configHome, repo, m, "status", "--json")
	if got.err != nil {
		t.Fatalf("status: %v\n%s", got.err, got.stderr)
	}
	if !strings.Contains(got.stderr, "status.not-registered") {
		t.Errorf("expected a not-registered warning, stderr = %q", got.stderr)
	}
}

// --- unsupported harness (decision on sv-bj8.4) ------------------------------

// TestUnsupportedHarnessFailsSyncAndWarnsInStatus: a valid harness this build
// does not implement fails sync before anything is published; status warns.
func TestUnsupportedHarnessFailsSyncAndWarnsInStatus(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [opencode, claude-code]\n")

	got := runHost(t, configHome, repo, m, "sync")
	if got.err == nil || !strings.Contains(got.stderr, "(harness.unsupported)") {
		t.Fatalf("sync: want harness.unsupported, err=%v\n%s", got.err, got.stderr)
	}
	if !strings.Contains(got.stderr, "claude-code") {
		t.Errorf("the error must name the harness:\n%s", got.stderr)
	}
	if _, err := os.Stat(snapshotSkills(repo)); err == nil {
		t.Error("OpenCode was published although another declared harness is unsupported")
	}

	got = runHost(t, configHome, repo, m, "status", "--json")
	if got.err != nil {
		t.Fatalf("status must only warn: %v\n%s", got.err, got.stderr)
	}
	if !strings.Contains(got.stderr, "harness.unsupported") {
		t.Errorf("status: want harness.unsupported warning:\n%s", got.stderr)
	}
	var states []string
	for _, h := range jsonResult(t, got.stdout)["harnesses"].([]any) {
		hm := h.(map[string]any)
		states = append(states, hm["name"].(string)+"="+hm["state"].(string))
	}
	if strings.Join(states, ",") != "opencode=missing,claude-code=unsupported" {
		t.Errorf("harness states = %v", states)
	}
}

// --- output (D11) ------------------------------------------------------------

// legacyTopLevel are the top-level keys today's OpenCode output carries.
var legacyTopLevel = map[string][]string{
	"sync": {"snapshot_root", "skills_dir", "skill_count", "fingerprint", "synced_at",
		"restart_required"},
	"status": {"project_root", "config_home", "snapshot_root", "state", "skill_count",
		"fingerprint", "synced_at", "synced_fingerprint", "svibe_version", "version_drift",
		"snapshot_rel_path", "integration_installed", "integration_path", "snapshot_registered"},
	"init": {"project_root", "pack_dir", "pack_name", "version", "created",
		"already_initialized", "snapshot_registered"},
}

// TestLegacyProjectOutputKeepsTopLevelFields: a legacy OpenCode project keeps
// every existing top-level field and value, plus the additive array.
func TestLegacyProjectOutputKeepsTopLevelFields(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	t.Setenv("HOME", t.TempDir())

	initOut := runHost(t, configHome, repo, m, "init", "--json")
	syncOut := runHost(t, configHome, repo, m, "sync", "--json")
	statusOut := runHost(t, configHome, repo, m, "status", "--json")

	for cmd, got := range map[string]runOutput{"init": initOut, "sync": syncOut, "status": statusOut} {
		if got.err != nil {
			t.Fatalf("%s: %v\n%s", cmd, got.err, got.stderr)
		}
		r := jsonResult(t, got.stdout)
		for _, k := range legacyTopLevel[cmd] {
			if _, ok := r[k]; !ok {
				t.Errorf("%s: top-level %q missing", cmd, k)
			}
		}
		if names := harnessNames(t, r); strings.Join(names, ",") != "opencode" {
			t.Errorf("%s: harnesses = %v", cmd, names)
		}
	}

	s := jsonResult(t, syncOut.stdout)
	h := s["harnesses"].([]any)[0].(map[string]any)
	if h["outcome"] != "published" || h["swap_dir"] != s["skills_dir"] || s["restart_required"] != true {
		t.Errorf("sync values: top=%v harness=%v", s, h)
	}
	st := jsonResult(t, statusOut.stdout)
	if st["state"] != stateCurrent || st["snapshot_registered"] != true || st["integration_installed"] != false {
		t.Errorf("status top-level values changed: %v", st)
	}
	if jsonResult(t, initOut.stdout)["snapshot_registered"] != true {
		t.Errorf("init snapshot_registered changed: %s", initOut.stdout)
	}

	// Human output for an OpenCode-only project keeps today's lines.
	human := runHost(t, configHome, repo, m, "status")
	if !strings.Contains(human.stdout, "\nsnapshot:    current\n") || strings.Contains(human.stdout, "harness:") {
		t.Errorf("OpenCode-only human status changed:\n%s", human.stdout)
	}
}

// openCodeSpecific are the top-level fields omitted when OpenCode is not an
// effective harness (D11, R-16).
var openCodeSpecific = []string{
	"state", "snapshot_root", "skills_dir", "snapshot_registered",
	"integration_installed", "restart_required",
}

// TestNonOpenCodeProjectOmitsOpenCodeFields uses the fake host as the only
// host, so OpenCode is not effective.
func TestNonOpenCodeProjectOmitsOpenCodeFields(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [opencode]\n") // satisfies the harness check
	hosts := []hostint.Host{fakeHost{}}

	for _, cmd := range []string{"init", "sync", "status"} {
		got := runHosts(t, configHome, repo, m, hosts, cmd, "--json")
		if got.err != nil {
			t.Fatalf("%s: %v\n%s", cmd, got.err, got.stderr)
		}
		r := jsonResult(t, got.stdout)
		for _, k := range openCodeSpecific {
			if _, ok := r[k]; ok {
				t.Errorf("%s: OpenCode field %q present although OpenCode is not effective: %v",
					cmd, k, r[k])
			}
		}
		if names := harnessNames(t, r); strings.Join(names, ",") != fakeHostName {
			t.Errorf("%s: harnesses = %v", cmd, names)
		}
	}
}

// TestInitWarnsAboutUnsupportedHarness: init reports a declared harness this
// build does not implement, without failing (decision on sv-bj8.4).
func TestInitWarnsAboutUnsupportedHarness(t *testing.T) {
	for _, line := range []string{"harnesses: [claude-code]\n", "harnesses: [opencode, claude-code]\n"} {
		configHome := t.TempDir()
		m := newCore(t, configHome, "sv-plan")
		repo := newRepo(t)
		writeProjectManifest(t, repo, line)

		got := runHost(t, configHome, repo, m, "init", "--json")
		if got.err != nil {
			t.Fatalf("%q: init must only warn: %v\n%s", line, got.err, got.stderr)
		}
		if !strings.Contains(got.stderr, "(harness.unsupported)") || !strings.Contains(got.stderr, "claude-code") {
			t.Errorf("%q: want a harness.unsupported warning naming claude-code:\n%s", line, got.stderr)
		}
	}

	// A project declaring only supported harnesses gets no such warning.
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	got := runHost(t, configHome, newHarnessRepo(t), m, "init")
	if strings.Contains(got.stderr, "harness.unsupported") {
		t.Errorf("unexpected harness.unsupported warning:\n%s", got.stderr)
	}
}
