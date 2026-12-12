package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/managed"
	"github.com/mwenkdev/structured-vibe/internal/paths"
	"github.com/mwenkdev/structured-vibe/internal/sync"
)

// fakeHost is a test-only second host. It publishes a flat "units"
// directory, registers by writing a marker file, and can be told to fail
// verification.
type fakeHost struct {
	failVerify bool
}

const fakeHostName = "zz-fake"

func (fakeHost) Name() string { return fakeHostName }

func (fakeHost) SnapshotRoot(projectRoot, _ string) string {
	return filepath.Join(paths.GeneratedDir(projectRoot), fakeHostName)
}

func (fakeHost) SwapUnit() string { return "units" }

func (fakeHost) StageSnapshot(dir string, ctx hostint.PublishContext) diag.Diagnostics {
	var d diag.Diagnostics
	for _, s := range ctx.Skills {
		if err := os.WriteFile(filepath.Join(dir, s.Name), []byte(s.Name), 0o644); err != nil {
			d.Errorf("fake.stage", dir, "%v", err)
		}
	}
	return d
}

func (f fakeHost) VerifyIntegration(string) diag.Diagnostics {
	var d diag.Diagnostics
	if f.failVerify {
		d.Errorf("fake.missing", "", "fake integration not installed")
	}
	return d
}

func (fakeHost) InstallIntegration(string, string) (string, bool, diag.Diagnostics) {
	return "", false, nil
}

func (fakeHost) IntegrationInstalled(string) bool { return true }

func (fakeHost) Register(projectRoot string) (string, bool, diag.Diagnostics) {
	p := filepath.Join(projectRoot, "fake-registration")
	if _, err := os.Stat(p); err == nil {
		return p, false, nil
	}
	var d diag.Diagnostics
	if err := os.WriteFile(p, []byte("registered\n"), 0o644); err != nil {
		d.Errorf("fake.register", p, "%v", err)
	}
	return p, true, d
}

func (fakeHost) RemoveIntegration(string) (string, bool, diag.Diagnostics) {
	return "", false, nil
}

func (fakeHost) Deactivate(projectRoot string) (string, bool, diag.Diagnostics) {
	p := filepath.Join(projectRoot, "fake-registration")
	err := os.Remove(p)
	return p, err == nil, nil
}

func (fakeHost) HasRegistration(projectRoot string) bool {
	_, err := os.Stat(filepath.Join(projectRoot, "fake-registration"))
	return err == nil
}

func (fakeHost) Status(string, string) hostint.Status {
	var st hostint.Status
	st.Diagnostics.Warnf("fake.status", "", "fake host status line")
	return st
}

var _ hostint.Host = fakeHost{}

func runHosts(t *testing.T, configHome, cwd string, m managed.Manifest, hosts []hostint.Host, args ...string) runOutput {
	t.Helper()
	t.Setenv(paths.ConfigHomeEnv, configHome)

	var out, errw strings.Builder
	e := &Env{
		Stdout: &out, Stderr: &errw, Cwd: cwd, Manifest: m,
		VerifyIntegration: func() diag.Diagnostics { return diag.Diagnostics{} },
		Hosts:             hosts,
		LookPath:          openCodeOnPath,
	}
	err := Run(e, args)
	return runOutput{stdout: out.String(), stderr: errw.String(), err: err}
}

// TestProjectCommandsIterateHosts: init registers, sync publishes, and status
// consults every project host through the host interface.
func TestProjectCommandsIterateHosts(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	hosts := []hostint.Host{fakeHost{}, hostint.OpenCode{}}

	if got := runHosts(t, configHome, repo, m, hosts, "init"); got.err != nil {
		t.Fatalf("init: %v\n%s", got.err, got.stderr)
	}
	if _, err := os.Stat(filepath.Join(repo, "fake-registration")); err != nil {
		t.Errorf("init did not register the fake host: %v", err)
	}

	if got := runHosts(t, configHome, repo, m, hosts, "sync"); got.err != nil {
		t.Fatalf("sync: %v\n%s", got.err, got.stderr)
	}
	fakeRoot := fakeHost{}.SnapshotRoot(repo, "")
	if _, err := os.Stat(filepath.Join(fakeRoot, "units", "sv-plan")); err != nil {
		t.Errorf("sync did not publish the fake host: %v", err)
	}
	if st, err := sync.ReadState(fakeRoot); err != nil || st.Fingerprint == "" {
		t.Errorf("fake host state = %+v, %v", st, err)
	}
	if _, err := os.Stat(filepath.Join(snapshotSkills(repo), "sv-plan", "SKILL.md")); err != nil {
		t.Errorf("sync did not publish OpenCode: %v", err)
	}

	got := runHosts(t, configHome, repo, m, hosts, "status")
	if got.err != nil {
		t.Fatalf("status: %v\n%s", got.err, got.stderr)
	}
	if !strings.Contains(got.stderr, "fake.status") {
		t.Errorf("status did not consult the fake host:\n%s", got.stderr)
	}
	// A project with a harness besides OpenCode gets one block per harness
	// (D11).
	if !strings.Contains(got.stdout, "harness:     opencode\n  snapshot:  current") {
		t.Errorf("OpenCode harness block missing or not current:\n%s", got.stdout)
	}
}

// TestSyncHostVerificationFailureTouchesNoHost: one host's failed
// verification aborts the sync before any host is published.
func TestSyncHostVerificationFailureTouchesNoHost(t *testing.T) {
	configHome := t.TempDir()
	m := newCore(t, configHome, "sv-plan")
	repo := newRepo(t)
	hosts := []hostint.Host{hostint.OpenCode{}, fakeHost{failVerify: true}}

	runHosts(t, configHome, repo, m, hosts, "init")
	got := runHosts(t, configHome, repo, m, hosts, "sync")
	if got.err == nil {
		t.Fatal("sync should fail when any host's verification fails")
	}
	if !strings.Contains(got.stderr, "fake.missing") {
		t.Errorf("stderr = %q", got.stderr)
	}
	if _, err := os.Stat(snapshotSkills(repo)); err == nil {
		t.Error("OpenCode was published although another host failed verification")
	}
	if _, err := os.Stat(filepath.Join(fakeHost{}.SnapshotRoot(repo, ""), "units")); err == nil {
		t.Error("the failing host was published")
	}
}
