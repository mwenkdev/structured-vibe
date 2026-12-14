package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/managed"
	"github.com/mwenkdev/structured-vibe/internal/paths"
)

const pluginBody = "export default async () => ({})\n"

// newRelease writes a config root containing a shipped OpenCode integration.
func newRelease(t *testing.T, configHome string) managed.Manifest {
	t.Helper()
	dst := filepath.Join(configHome, filepath.FromSlash(hostint.ManagedPluginPath))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte(pluginBody), 0o644); err != nil {
		t.Fatal(err)
	}
	return manifestFor(t, configHome, hostint.ManagedPluginPath)
}

// targetOf returns the result for one host; bare update reports every
// administered host, in name order.
func targetOf(t *testing.T, res adminResult, host string) adminTargetInfo {
	t.Helper()
	for _, tg := range res.Targets {
		if tg.Host == host {
			return tg
		}
	}
	t.Fatalf("no %s target in %+v", host, res.Targets)
	return adminTargetInfo{}
}

func adminResultOf(t *testing.T, stdout string) adminResult {
	t.Helper()
	var env struct {
		Result adminResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("stdout not JSON: %v\n%s", err, stdout)
	}
	return env.Result
}

func TestAdminSetupInstallsPlugin(t *testing.T) {
	configHome := t.TempDir()
	m := newRelease(t, configHome)
	home := t.TempDir()
	t.Setenv("HOME", home)

	got := runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "setup", "opencode", "--json")
	if got.err != nil {
		t.Fatalf("setup failed: %v\n%s", got.err, got.stderr)
	}

	res := adminResultOf(t, got.stdout)
	if len(res.Targets) != 1 || !res.Targets[0].Installed || !res.Targets[0].Changed {
		t.Fatalf("targets = %+v", res.Targets)
	}

	installed := hostint.InstalledPluginPath(home)
	raw, err := os.ReadFile(installed)
	if err != nil {
		t.Fatalf("plugin not installed: %v", err)
	}
	if string(raw) != pluginBody {
		t.Errorf("installed content = %q", raw)
	}
}

// TestAdminSetupInstallsReadablePlugin: the host must be able to read it.
func TestAdminSetupInstallsReadablePlugin(t *testing.T) {
	configHome := t.TempDir()
	m := newRelease(t, configHome)
	home := t.TempDir()
	t.Setenv("HOME", home)

	if got := runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "setup", "opencode"); got.err != nil {
		t.Fatalf("setup failed: %v", got.err)
	}

	info, err := os.Stat(hostint.InstalledPluginPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o044 == 0 {
		t.Errorf("plugin mode %v is not group/world readable", info.Mode().Perm())
	}
}

func TestAdminSetupIsIdempotent(t *testing.T) {
	configHome := t.TempDir()
	m := newRelease(t, configHome)
	home := t.TempDir()
	t.Setenv("HOME", home)

	runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "setup", "opencode")
	got := runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "setup", "opencode", "--json")
	if got.err != nil {
		t.Fatalf("second setup failed: %v", got.err)
	}

	res := adminResultOf(t, got.stdout)
	if res.Targets[0].Changed {
		t.Error("second setup should report no change")
	}
	if !res.Targets[0].Installed {
		t.Error("plugin should still be reported installed")
	}
}

// TestAdminSetupRequiresTarget: setup is deliberate, not a spray across hosts.
func TestAdminSetupRequiresTarget(t *testing.T) {
	configHome := t.TempDir()
	m := newRelease(t, configHome)

	got := runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "setup")
	if got.err == nil {
		t.Fatal("expected setup to require a target")
	}
	if !strings.Contains(got.stderr, "requires a target host") {
		t.Errorf("stderr = %q", got.stderr)
	}
}

func TestAdminRejectsUnknownHost(t *testing.T) {
	configHome := t.TempDir()
	m := newRelease(t, configHome)

	got := runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "setup", "emacs")
	if got.err == nil {
		t.Fatal("expected an unknown host to fail")
	}
	if !strings.Contains(got.stderr, "unknown host integration") {
		t.Errorf("stderr = %q", got.stderr)
	}
}

// TestAdminUpdateRefreshesStalePlugin: the installed release owns the
// compatible integration version, whether or not the host is named.
func TestAdminUpdateRefreshesStalePlugin(t *testing.T) {
	t.Run("bare", func(t *testing.T) { testUpdateRefreshesStalePlugin(t) })
	t.Run("named", func(t *testing.T) { testUpdateRefreshesStalePlugin(t, "opencode") })
}

func testUpdateRefreshesStalePlugin(t *testing.T, targets ...string) {
	t.Helper()
	configHome := t.TempDir()
	m := newRelease(t, configHome)
	home := t.TempDir()
	t.Setenv("HOME", home)

	runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "setup", "opencode")

	// Simulate an older integration left by a previous release.
	installed := hostint.InstalledPluginPath(home)
	if err := os.WriteFile(installed, []byte("export default async () => ({}) // old\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	args := append([]string{"admin", "update", "--json"}, targets...)
	got := runCLIWithManifest(t, configHome, t.TempDir(), m, args...)
	if got.err != nil {
		t.Fatalf("update failed: %v\n%s", got.err, got.stderr)
	}

	res := adminResultOf(t, got.stdout)
	if !targetOf(t, res, "opencode").Changed {
		t.Error("update should have refreshed the stale integration")
	}

	raw, _ := os.ReadFile(installed)
	if string(raw) != pluginBody {
		t.Errorf("integration not refreshed: %q", raw)
	}
}

// TestAdminUpdateSkipsUninstalledHost: update means "bring what I have in
// line with this release", not "adopt every host svibe knows about".
func TestAdminUpdateSkipsUninstalledHost(t *testing.T) {
	configHome := t.TempDir()
	m := newRelease(t, configHome)
	home := t.TempDir()
	t.Setenv("HOME", home)

	got := runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "update", "--json")
	if got.err != nil {
		t.Fatalf("update failed: %v\n%s", got.err, got.stderr)
	}

	res := adminResultOf(t, got.stdout)
	for _, host := range []string{"claude-code", "opencode"} {
		if tg := targetOf(t, res, host); !tg.Skipped {
			t.Errorf("uninstalled host should be skipped, got %+v", tg)
		}
	}
	if _, err := os.Stat(hostint.InstalledPluginPath(home)); err == nil {
		t.Error("update must not install a host that was never set up")
	}
}

// TestAdminUpdateNamedHostSkipsWhenNotInstalled: naming a host does not turn
// update into setup (sv-bj8.15).
func TestAdminUpdateNamedHostSkipsWhenNotInstalled(t *testing.T) {
	for _, host := range []string{"opencode", "claude-code"} {
		t.Run(host, func(t *testing.T) {
			configHome := t.TempDir()
			m := newRelease(t, configHome)
			home := emptyHome(t)

			got := runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "update", host, "--json")
			if got.err != nil {
				t.Fatalf("update failed: %v\n%s", got.err, got.stderr)
			}
			res := adminResultOf(t, got.stdout)
			if len(res.Targets) != 1 || res.Targets[0] != (adminTargetInfo{Host: host, Skipped: true}) {
				t.Errorf("targets = %+v", res.Targets)
			}

			got = runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "update", host)
			for _, want := range []string{host + ": not installed, skipped", "svibe admin setup " + host} {
				if !strings.Contains(got.stdout, want) {
					t.Errorf("output lacks %q:\n%s", want, got.stdout)
				}
			}
			if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
				t.Errorf("update wrote to the home directory: %v (err=%v)", entries, err)
			}
		})
	}
}

// TestAdminUpdateReportsWhatItCannotCheck: update skips only a host that is
// known to be absent. Anything it cannot check or refresh is an error, not
// "not installed".
func TestAdminUpdateReportsWhatItCannotCheck(t *testing.T) {
	run := func(t *testing.T, args ...string) runOutput {
		t.Helper()
		configHome := t.TempDir()
		m := newRelease(t, configHome)
		got := runCLIWithManifest(t, configHome, t.TempDir(), m, append([]string{"admin", "update"}, args...)...)
		if strings.Contains(got.stdout, "opencode: not installed") {
			t.Errorf("%v reported OpenCode as not installed:\n%s", args, got.stdout)
		}
		return got
	}
	forms := [][]string{nil, {"opencode"}}

	t.Run("no home directory", func(t *testing.T) {
		t.Setenv("HOME", "")
		t.Setenv("USERPROFILE", "")
		for _, args := range append(forms, []string{"claude-code"}) {
			if got := run(t, args...); got.err == nil || !strings.Contains(got.stderr, "hostint.no-home") {
				t.Errorf("%v: want hostint.no-home, got err=%v\n%s", args, got.err, got.stderr)
			}
		}
	})

	t.Run("unreadable plugin directory", func(t *testing.T) {
		if os.Getuid() <= 0 {
			t.Skip("needs Unix permissions and a non-root user")
		}
		for _, args := range forms {
			home := emptyHome(t)
			dir := hostint.UserPluginDir(home)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(hostint.InstalledPluginPath(home), []byte("old"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			got := run(t, args...)
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if got.err == nil || !strings.Contains(got.stderr, "hostint.install") {
				t.Errorf("%v: want an install error, got err=%v\n%s", args, got.err, got.stderr)
			}
		}
	})

	t.Run("directory in place of the plugin", func(t *testing.T) {
		for _, args := range forms {
			home := emptyHome(t)
			if err := os.MkdirAll(hostint.InstalledPluginPath(home), 0o755); err != nil {
				t.Fatal(err)
			}
			if got := run(t, args...); got.err == nil {
				t.Errorf("%v should fail\n%s", args, got.stdout)
			}
		}
	})

	t.Run("empty plugin file is refreshed", func(t *testing.T) {
		for _, args := range forms {
			home := emptyHome(t)
			if err := os.MkdirAll(hostint.UserPluginDir(home), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(hostint.InstalledPluginPath(home), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			configHome := t.TempDir()
			m := newRelease(t, configHome)
			got := runCLIWithManifest(t, configHome, t.TempDir(), m, append([]string{"admin", "update"}, args...)...)
			if got.err != nil || readFile(t, hostint.InstalledPluginPath(home)) != pluginBody {
				t.Errorf("%v: not refreshed, err=%v\n%s", args, got.err, got.stderr)
			}
		}
	})
}

// TestAdminSetupFailsWithoutShippedPayload: an incomplete release cannot
// install an integration it does not have.
func TestAdminSetupFailsWithoutShippedPayload(t *testing.T) {
	configHome := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)

	got := runCLIWithManifest(t, configHome, t.TempDir(), managed.Manifest{},
		"admin", "setup", "opencode")
	if got.err == nil {
		t.Fatal("expected setup to fail without a shipped integration")
	}
	if !strings.Contains(got.stderr, "hostint.payload-missing") {
		t.Errorf("stderr = %q", got.stderr)
	}
}

func TestAdminRequiresSubcommand(t *testing.T) {
	got := runCLI(t, t.TempDir(), t.TempDir(), "admin")
	if got.err == nil {
		t.Fatal("expected admin to require a subcommand")
	}
	if !strings.Contains(got.stderr, "setup, update, or remove") {
		t.Errorf("stderr = %q", got.stderr)
	}
}

func TestAdminRejectsUnknownSubcommand(t *testing.T) {
	got := runCLI(t, t.TempDir(), t.TempDir(), "admin", "reinstall")
	if got.err == nil {
		t.Fatal("expected an unknown subcommand to fail")
	}
}

// --- admin remove (multi-host spec D4) ---------------------------------------

func TestAdminRemoveDeletesOnlyThePlugin(t *testing.T) {
	configHome := t.TempDir()
	m := newRelease(t, configHome)
	home := t.TempDir()
	t.Setenv("HOME", home)

	runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "setup", "opencode")
	other := filepath.Join(hostint.UserPluginDir(home), "other.js")
	if err := os.WriteFile(other, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A project registration and snapshot that removal must not touch.
	repo := newHarnessRepo(t)
	writeOpenCodeRegistration(t, repo)
	snap := filepath.Join(paths.OpenCodeSnapshotDir(repo), "skills")
	if err := os.MkdirAll(snap, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgBefore := readFile(t, filepath.Join(repo, "opencode.json"))

	got := runCLIWithManifest(t, configHome, repo, m, "admin", "remove", "opencode", "--json")
	if got.err != nil {
		t.Fatalf("remove failed: %v\n%s", got.err, got.stderr)
	}
	res := adminResultOf(t, got.stdout)
	if res.Action != "remove" || len(res.Targets) != 1 || !res.Targets[0].Removed ||
		res.Targets[0].Installed || res.Targets[0].Path != hostint.InstalledPluginPath(home) {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(hostint.InstalledPluginPath(home)); !os.IsNotExist(err) {
		t.Error("svibe.js still installed")
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("another plugin was removed: %v", err)
	}
	if readFile(t, filepath.Join(repo, "opencode.json")) != cfgBefore {
		t.Error("admin remove touched a project registration")
	}
	if _, err := os.Stat(snap); err != nil {
		t.Errorf("admin remove touched a project snapshot: %v", err)
	}

	// Removed integrations are not reinstalled by update, bare or named.
	for _, args := range [][]string{
		{"admin", "update", "--json"},
		{"admin", "update", "opencode", "--json"},
	} {
		up := adminResultOf(t, runCLIWithManifest(t, configHome, t.TempDir(), m, args...).stdout)
		if tg := targetOf(t, up, "opencode"); !tg.Skipped {
			t.Errorf("%v after remove should skip, got %+v", args, tg)
		}
		if _, err := os.Stat(hostint.InstalledPluginPath(home)); !os.IsNotExist(err) {
			t.Errorf("%v reinstalled a removed integration", args)
		}
	}
}

func TestAdminRemoveIsANoOpWhenNotInstalled(t *testing.T) {
	configHome := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)

	got := runCLI(t, configHome, t.TempDir(), "admin", "remove", "opencode", "--json")
	if got.err != nil {
		t.Fatalf("remove of an absent integration should succeed: %v\n%s", got.err, got.stderr)
	}
	if res := adminResultOf(t, got.stdout); res.Targets[0].Removed || res.Targets[0].Changed {
		t.Errorf("nothing should be reported removed: %+v", res.Targets[0])
	}
}

func TestAdminRemoveStatesMachineWideEffect(t *testing.T) {
	configHome := t.TempDir()
	m := newRelease(t, configHome)
	t.Setenv("HOME", t.TempDir())
	runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "setup", "opencode")

	got := runCLIWithManifest(t, configHome, t.TempDir(), m, "admin", "remove", "opencode")
	if got.err != nil {
		t.Fatalf("remove failed: %v\n%s", got.err, got.stderr)
	}
	for _, want := range []string{"opencode: removed", "machine-wide", "svibe admin setup opencode"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, got.stdout)
		}
	}
}

// TestAdminFailureIsNotReportedAsSuccess: a failed action says so, in both
// output forms, and never claims the integration is current or absent
// (sv-bj8.17).
func TestAdminFailureIsNotReportedAsSuccess(t *testing.T) {
	brokenSettings := func(t *testing.T, home string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(userSettings(home)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(userSettings(home), []byte("{ // broken\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pluginIsDirectory := func(t *testing.T, home string) {
		t.Helper()
		if err := os.MkdirAll(hostint.InstalledPluginPath(home), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	nothing := func(*testing.T, string) {}

	tests := []struct {
		name          string
		action, host  string
		bare          bool
		noPayload     bool
		arrange       func(*testing.T, string)
		wantInstalled bool // present, or svibe cannot tell
	}{
		{name: "claude setup", action: "setup", host: "claude-code", arrange: brokenSettings, wantInstalled: true},
		{name: "claude update", action: "update", host: "claude-code", arrange: brokenSettings, wantInstalled: true},
		{name: "claude bare update", action: "update", host: "claude-code", bare: true, arrange: brokenSettings, wantInstalled: true},
		{name: "claude remove", action: "remove", host: "claude-code", arrange: brokenSettings, wantInstalled: true},
		{name: "opencode setup", action: "setup", host: "opencode", arrange: pluginIsDirectory, wantInstalled: true},
		{name: "opencode setup without payload", action: "setup", host: "opencode", noPayload: true, arrange: nothing},
		{name: "opencode update", action: "update", host: "opencode", arrange: pluginIsDirectory, wantInstalled: true},
		{name: "opencode remove", action: "remove", host: "opencode", arrange: pluginIsDirectory, wantInstalled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configHome := t.TempDir()
			m := managed.Manifest{}
			if !tt.noPayload {
				m = newRelease(t, configHome)
			}
			tt.arrange(t, emptyHome(t))
			args := []string{"admin", tt.action}
			if !tt.bare {
				args = append(args, tt.host)
			}

			got := runAs(t, testSvibePath, configHome, t.TempDir(), m, args...)
			if got.err == nil {
				t.Fatalf("%v should fail:\n%s", args, got.stdout)
			}
			if want := tt.host + ": " + tt.action + " failed"; !strings.Contains(got.stdout, want) {
				t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
			}
			for _, bad := range []string{
				tt.host + ": already current", tt.host + ": installed", tt.host + ": not installed",
				tt.host + ": removed", "machine-wide", "Restart OpenCode", "New Claude Code sessions",
			} {
				if strings.Contains(got.stdout, bad) {
					t.Errorf("failure output contains %q:\n%s", bad, got.stdout)
				}
			}

			got = runAs(t, testSvibePath, configHome, t.TempDir(), m, append(args, "--json")...)
			tg := targetOf(t, adminResultOf(t, got.stdout), tt.host)
			if !tg.Failed || tg.Installed != tt.wantInstalled || tg.Changed || tg.Skipped || tg.Removed {
				t.Errorf("target = %+v, want failed with installed=%v", tg, tt.wantInstalled)
			}
		})
	}
}

// TestStatusNeedsAUsablePlugin: what update and remove treat as possibly
// installed is not installed for status unless OpenCode could load it.
func TestStatusNeedsAUsablePlugin(t *testing.T) {
	for name, arrange := range map[string]func(path string) error{
		"empty file": func(p string) error { return os.WriteFile(p, nil, 0o644) },
		"directory":  func(p string) error { return os.Mkdir(p, 0o755) },
	} {
		t.Run(name, func(t *testing.T) {
			home := emptyHome(t)
			if err := os.MkdirAll(hostint.UserPluginDir(home), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := arrange(hostint.InstalledPluginPath(home)); err != nil {
				t.Fatal(err)
			}
			if st := (hostint.OpenCode{}).Status("", home); st.IntegrationInstalled {
				t.Errorf("status reports an unusable plugin as installed: %+v", st)
			}
		})
	}
}

func TestAdminRemoveRequiresAKnownTarget(t *testing.T) {
	for _, args := range [][]string{{"admin", "remove"}, {"admin", "remove", "nonsense"}} {
		got := runCLI(t, t.TempDir(), t.TempDir(), args...)
		if exit, ok := got.err.(*ExitError); !ok || exit.Code != 2 {
			t.Errorf("%v: want usage error, got %v", args, got.err)
		}
	}
}
