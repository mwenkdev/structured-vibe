package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/managed"
	"github.com/mwenkdev/structured-vibe/internal/pack"
	"github.com/mwenkdev/structured-vibe/internal/paths"
)

// svibe init harness management (spec D1, H-02, H-03, H-06, R-10).

// lookup describes which executables are installed.
func lookup(installed ...string) func(string) (string, error) {
	return func(file string) (string, error) {
		for _, x := range installed {
			if x == file {
				return "/usr/bin/" + file, nil
			}
		}
		return "", exec.ErrNotFound
	}
}

// runInitWith runs a command with an explicit executable lookup. A nil
// lookup uses the real PATH.
func runInitWith(t *testing.T, configHome, repo string, m managed.Manifest,
	look func(string) (string, error), args ...string) runOutput {
	t.Helper()
	t.Setenv(paths.ConfigHomeEnv, configHome)
	var out, errw bytes.Buffer
	e := &Env{
		Stdout: &out, Stderr: &errw, Cwd: repo, Manifest: m, LookPath: look,
		VerifyIntegration: func() diag.Diagnostics { return nil },
	}
	err := Run(e, args)
	return runOutput{stdout: out.String(), stderr: errw.String(), err: err}
}

type initJSON struct {
	OK     bool `json:"ok"`
	Result struct {
		DeclaredHarnesses []string `json:"declared_harnesses"`
		Migrated          bool     `json:"migrated"`
		HarnessesChanged  bool     `json:"harnesses_changed"`
		Harnesses         []struct {
			Name       string `json:"name"`
			Registered bool   `json:"registered"`
		} `json:"harnesses"`
	} `json:"result"`
}

func parseInit(t *testing.T, got runOutput) initJSON {
	t.Helper()
	if got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	var r initJSON
	if err := json.Unmarshal([]byte(got.stdout), &r); err != nil {
		t.Fatalf("stdout not JSON: %v\n%s", err, got.stdout)
	}
	return r
}

func manifestPathOf(repo string) string {
	return filepath.Join(paths.ProjectPackDir(repo), pack.ManifestName)
}

// declared reads the harnesses: line through the real manifest parser.
func declared(t *testing.T, repo string) ([]string, bool) {
	t.Helper()
	f, err := pack.FindHarnessesField([]byte(readFile(t, manifestPathOf(repo))))
	if err != nil {
		t.Fatal(err)
	}
	return f.Values, f.Present
}

func opencodeJSONExists(repo string) bool {
	_, err := os.Stat(filepath.Join(repo, "opencode.json"))
	return err == nil
}

// commentedManifest has comments and an unusual key order; only a harnesses
// line may ever be added to it.
const commentedManifest = "# Project skills\n" +
	"version: 0.1.0 # bump on release\n\n" +
	"description: \"Skills: for this repo\"\n" +
	"name: proj\n" +
	"# end\n"

// --- legacy migration (H-06) -------------------------------------------------

func TestInitMigratesLegacyProject(t *testing.T) {
	evidence := map[string]func(t *testing.T, repo string){
		"opencode.json registration": writeOpenCodeRegistration,
		"published skills/ swap unit": func(t *testing.T, repo string) {
			if err := os.MkdirAll(filepath.Join(paths.OpenCodeSnapshotDir(repo), "skills"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
	}
	flagSets := map[string][]string{
		"no flags":                  nil,
		"--add-harness claude-code": {"--add-harness", "claude-code"},
	}
	for evName, setup := range evidence {
		for flagName, flags := range flagSets {
			t.Run(evName+", "+flagName, func(t *testing.T) {
				configHome := t.TempDir()
				m := newCore(t, configHome, "sv-plan")
				repo := newRepo(t)
				writeProjectManifest(t, repo, "")
				if err := os.WriteFile(manifestPathOf(repo), []byte(commentedManifest), 0o644); err != nil {
					t.Fatal(err)
				}
				setup(t, repo)

				// Nothing is installed, so detection could not explain the result.
				args := append([]string{"init", "--json"}, flags...)
				r := parseInit(t, runInitWith(t, configHome, repo, m, lookup(), args...))
				if !r.Result.Migrated {
					t.Error("migration not reported")
				}

				want := "harnesses: [opencode]\n"
				if flags != nil {
					want = "harnesses: [opencode, claude-code]\n"
				}
				if got := readFile(t, manifestPathOf(repo)); got != commentedManifest+want {
					t.Errorf("manifest:\n%q\nwant:\n%q", got, commentedManifest+want)
				}

				// A second init changes nothing.
				before := readFile(t, manifestPathOf(repo))
				r2 := parseInit(t, runInitWith(t, configHome, repo, m, lookup(), "init", "--json"))
				if r2.Result.Migrated || r2.Result.HarnessesChanged {
					t.Errorf("second init edited again: %+v", r2.Result)
				}
				if after := readFile(t, manifestPathOf(repo)); after != before {
					t.Errorf("second init changed the manifest:\n%q", after)
				}
			})
		}
	}
}

// TestFirstInitWithCommittedOpenCodeConfigMigrates: a fresh clone whose
// committed opencode.json lists the snapshot path records [opencode].
func TestFirstInitWithCommittedOpenCodeConfigMigrates(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	writeOpenCodeRegistration(t, repo)

	r := parseInit(t, runInitWith(t, configHome, repo, m, lookup("claude"), "init", "--json"))
	if !r.Result.Migrated {
		t.Error("migration not reported")
	}
	if got, _ := declared(t, repo); strings.Join(got, ",") != "opencode" {
		t.Errorf("declared = %v, want [opencode] (migration beats detection)", got)
	}
}

// --- flags (H-02, H-03) ------------------------------------------------------

func TestAddHarnessWithoutEvidenceStartsFromEmpty(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)

	r := parseInit(t, runInitWith(t, configHome, repo, m, lookup("opencode"),
		"init", "--json", "--add-harness", "claude-code"))
	if strings.Join(r.Result.DeclaredHarnesses, ",") != "claude-code" || r.Result.Migrated {
		t.Errorf("result = %+v, want [claude-code] without migration", r.Result)
	}
	if got, _ := declared(t, repo); strings.Join(got, ",") != "claude-code" {
		t.Errorf("manifest declares %v", got)
	}
}

func TestHarnessFlagsAreRepeatableAndEditTheList(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)

	runInitWith(t, configHome, repo, m, lookup(), "init",
		"--add-harness", "opencode", "--add-harness", "claude-code")
	if got, _ := declared(t, repo); strings.Join(got, ",") != "opencode,claude-code" {
		t.Fatalf("after adding both: %v", got)
	}

	// Removing one keeps the other.
	runInitWith(t, configHome, repo, m, lookup(), "init", "--remove-harness", "opencode")
	if got, _ := declared(t, repo); strings.Join(got, ",") != "claude-code" {
		t.Errorf("after removing opencode: %v", got)
	}

	// Removing an undeclared harness is a no-op success.
	before := readFile(t, manifestPathOf(repo))
	if got := runInitWith(t, configHome, repo, m, lookup(), "init", "--remove-harness", "opencode"); got.err != nil {
		t.Fatalf("removing an undeclared harness: %v\n%s", got.err, got.stderr)
	}
	if readFile(t, manifestPathOf(repo)) != before {
		t.Error("removing an undeclared harness edited the manifest")
	}

	// Removing the last one explicitly records an empty list.
	r := parseInit(t, runInitWith(t, configHome, repo, m, lookup(), "init", "--json",
		"--remove-harness", "claude-code"))
	if values, present := declared(t, repo); !present || len(values) != 0 {
		t.Errorf("expected explicit off after removing the last harness:\n%s",
			readFile(t, manifestPathOf(repo)))
	}
	if len(r.Result.DeclaredHarnesses) != 0 || !r.Result.HarnessesChanged {
		t.Errorf("result = %+v", r.Result)
	}
}

func TestHarnessFlagUsageErrors(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)

	for _, args := range [][]string{
		{"init", "--add-harness", "opencode", "--remove-harness", "opencode"},
		{"init", "--add-harness", "codex"},
		{"init", "--remove-harness", "codex"},
	} {
		got := runInitWith(t, configHome, repo, m, lookup("opencode"), args...)
		ee, ok := got.err.(*ExitError)
		if !ok || ee.Code != 2 {
			t.Errorf("%v: want a usage error (exit 2), got %v\n%s", args, got.err, got.stderr)
		}
		if _, err := os.Stat(paths.ProjectPackDir(repo)); err == nil {
			t.Errorf("%v: a usage error must not create the pack", args)
		}
	}
}

// --- no-flag detection (H-03) ------------------------------------------------

func TestNoFlagDetectionOrder(t *testing.T) {
	cases := []struct {
		installed []string
		want      string
	}{
		{[]string{"opencode", "claude"}, "opencode"},
		{[]string{"opencode"}, "opencode"},
		{[]string{"claude"}, "claude-code"},
		{nil, ""},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.installed, "+"), func(t *testing.T) {
			configHome := t.TempDir()
			m := newCore(t, configHome, "sv-plan")
			repo := newRepo(t)

			got := runInitWith(t, configHome, repo, m, lookup(tc.installed...), "init")
			if got.err != nil {
				t.Fatalf("init: %v\n%s", got.err, got.stderr)
			}
			values, present := declared(t, repo)
			if tc.want == "" {
				if present {
					t.Errorf("no harness installed, but a line was written: %v", values)
				}
				if !strings.Contains(got.stderr, "harness.none-detected") {
					t.Errorf("want harness.none-detected warning:\n%s", got.stderr)
				}
				expectNoneConfigured(t, "sync", runHost(t, configHome, repo, m, "sync"))
				return
			}
			if strings.Join(values, ",") != tc.want {
				t.Errorf("declared = %v, want [%s]", values, tc.want)
			}
		})
	}
}

// TestNoFlagDetectionUsesRealPath runs detection through exec.LookPath with a
// controlled PATH.
func TestNoFlagDetectionUsesRealPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake executables are POSIX shell scripts")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	if got := runInitWith(t, configHome, repo, m, nil, "init"); got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	if got, _ := declared(t, repo); strings.Join(got, ",") != "claude-code" {
		t.Errorf("declared = %v, want [claude-code] from PATH", got)
	}
}

func TestNoFlagInitLeavesAnExistingLineAlone(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [claude-code]\n")
	before := readFile(t, manifestPathOf(repo))

	runInitWith(t, configHome, repo, m, lookup("opencode"), "init")
	if readFile(t, manifestPathOf(repo)) != before {
		t.Error("no-flag init edited an existing harnesses: line")
	}
}

// --- manifest editing (R-10) -------------------------------------------------

func TestInitRefusesAnUneditableLine(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [opencode] # pinned\n")
	before := readFile(t, manifestPathOf(repo))

	got := runInitWith(t, configHome, repo, m, lookup(), "init", "--add-harness", "claude-code")
	if got.err == nil || !strings.Contains(got.stderr, "init.harnesses.uneditable") {
		t.Fatalf("want init.harnesses.uneditable, err=%v\n%s", got.err, got.stderr)
	}
	if !strings.Contains(got.stderr, "harnesses: [opencode, claude-code]") {
		t.Errorf("the error must give the line to write:\n%s", got.stderr)
	}
	if readFile(t, manifestPathOf(repo)) != before {
		t.Error("an uneditable manifest was rewritten")
	}
}

// --- host-specific steps only for declared harnesses (human requirement) -----

func TestClaudeCodeOnlyProjectGetsNoOpenCodeConfig(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	home := t.TempDir()
	t.Setenv("HOME", home)
	// A global skills.paths that the shadow check would report.
	global := filepath.Join(home, ".config", "opencode", "opencode.json")
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte(`{"skills":{"paths":["~/skills"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	for name, args := range map[string][]string{
		"--add-harness claude-code": {"init", "--json", "--add-harness", "claude-code"},
		"detected claude":           {"init", "--json"},
	} {
		t.Run(name, func(t *testing.T) {
			repo := newRepo(t)
			got := runInitWith(t, configHome, repo, m, lookup("claude"), args...)
			r := parseInit(t, got)
			if opencodeJSONExists(repo) {
				t.Error("a Claude-Code-only project got an opencode.json")
			}
			// This is the pack-creating run, the one that would run the shadow
			// check if OpenCode were declared.
			if strings.Contains(got.stderr, "hostint.global-skills-shadowed") {
				t.Error("global-shadow warning for a project without OpenCode")
			}
			// Registration through the claude CLI is sv-bj8.9; until then the
			// declared harness is reported but not registered.
			if len(r.Result.Harnesses) != 1 || r.Result.Harnesses[0].Name != "claude-code" ||
				r.Result.Harnesses[0].Registered {
				t.Errorf("harnesses = %+v, want claude-code, not registered", r.Result.Harnesses)
			}
		})
	}
}

func TestNoDetectedHarnessGetsNoOpenCodeConfig(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	runInitWith(t, configHome, repo, m, lookup(), "init")
	if opencodeJSONExists(repo) {
		t.Error("init with no harness wrote an opencode.json")
	}
}

// TestReinitLeavesOpenCodeConfigOfUndeclaredHostAlone: an existing
// opencode.json is not edited when OpenCode is not declared.
func TestReinitLeavesOpenCodeConfigOfUndeclaredHostAlone(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	writeProjectManifest(t, repo, "harnesses: [claude-code]\n")
	cfg := filepath.Join(repo, "opencode.json")
	body := `{"skills": {"paths": ["./other"]}}` + "\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	runInitWith(t, configHome, repo, m, lookup("opencode"), "init")
	if readFile(t, cfg) != body {
		t.Errorf("opencode.json edited for a project that does not declare OpenCode:\n%s", readFile(t, cfg))
	}
}

func TestDeclaredOpenCodeIsRegistered(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	r := parseInit(t, runInitWith(t, configHome, repo, m, lookup(),
		"init", "--json", "--add-harness", "opencode"))
	if !opencodeJSONExists(repo) || len(r.Result.Harnesses) != 1 || !r.Result.Harnesses[0].Registered {
		t.Errorf("OpenCode not registered: %+v", r.Result)
	}
}

// --- human output ------------------------------------------------------------

func TestInitHintNamesTheHarnesses(t *testing.T) {
	cases := []struct {
		look func(string) (string, error)
		args []string
		want string
	}{
		{lookup("opencode"), nil, "publish them to OpenCode."},
		{lookup(), []string{"--add-harness", "claude-code"}, "publish them to Claude Code."},
		{lookup(), []string{"--add-harness", "opencode", "--add-harness", "claude-code"},
			"publish them to OpenCode and Claude Code."},
		{lookup(), nil, "No harness is configured yet"},
	}
	for _, tc := range cases {
		configHome := t.TempDir()
		m := newCore(t, configHome, "sv-plan")
		got := runInitWith(t, configHome, newRepo(t), m, tc.look, append([]string{"init"}, tc.args...)...)
		if !strings.Contains(got.stdout, tc.want) {
			t.Errorf("%v: want %q in:\n%s", tc.args, tc.want, got.stdout)
		}
	}
}
