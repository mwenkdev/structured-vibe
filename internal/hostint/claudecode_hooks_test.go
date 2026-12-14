package hostint

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// User-level hook editing in ~/.claude/settings.json (multi-host spec D4,
// R-07). Golden files live in testdata/claudecode/settings; regenerate them
// with "go test ./internal/hostint -run Golden -update" and review the diff.

var update = flag.Bool("update", false, "rewrite golden files")

// The svibe paths contain spaces on purpose (D4).
const (
	svibeAt    = "/Users/Jane Doe/bin/svibe"
	svibeMoved = "/opt/new home/svibe"
)

func settingsFixture(name string) string {
	return filepath.Join("testdata", "claudecode", "settings", name)
}

// homeWith creates a home whose ~/.claude/settings.json holds the named
// fixture, or nothing when name is "".
func homeWith(t *testing.T, name string) (home, settings string) {
	t.Helper()
	t.Setenv(ClaudeConfigDirEnv, "")
	home = t.TempDir()
	settings = filepath.Join(home, ".claude", "settings.json")
	if name == "" {
		return home, settings
	}
	raw, err := os.ReadFile(settingsFixture(name))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settings, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return home, settings
}

func golden(t *testing.T, path, name string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(settingsFixture(name), got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(settingsFixture(name))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs from golden:\n%s", name, got)
	}
}

// decoded parses JSON keeping numbers exact, for semantic comparison.
func decoded(t *testing.T, raw []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	return v
}

// stripOwned removes svibe-owned hook entries from a decoded settings value,
// dropping containers that become empty, so files can be compared on
// everything svibe does not own.
func stripOwned(v any) any {
	top, ok := v.(map[string]any)
	if !ok {
		return v
	}
	hooks, ok := top["hooks"].(map[string]any)
	if !ok {
		return v
	}
	for event, gv := range hooks {
		groups, _ := gv.([]any)
		var keptGroups []any
		touched := false
		for _, g := range groups {
			gm := g.(map[string]any)
			entries, _ := gm["hooks"].([]any)
			var kept []any
			for _, e := range entries {
				cmd, _ := e.(map[string]any)["command"].(string)
				if OwnedHookCommand(cmd) {
					touched = true
					continue
				}
				kept = append(kept, e)
			}
			if len(kept) == len(entries) {
				keptGroups = append(keptGroups, g)
				continue
			}
			if len(kept) > 0 {
				gm["hooks"] = kept
				keptGroups = append(keptGroups, gm)
			}
		}
		if !touched {
			continue
		}
		if len(keptGroups) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = keptGroups
		}
	}
	if len(hooks) == 0 {
		delete(top, "hooks")
	}
	return top
}

func ownedCommands(t *testing.T, settings string) map[string]string {
	t.Helper()
	s, err := readUserSettings(settings)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, o := range s.owned {
		out[o.Event+"/"+o.Matcher] = o.Command
	}
	return out
}

// TestGoldenSetupUpdateRemove walks setup, update after a binary move, and
// remove on a settings file with unrelated keys and hooks, an older svibe
// entry sharing a matcher group with a foreign hook, and a numeric value
// beyond float64 precision.
func TestGoldenSetupUpdateRemove(t *testing.T) {
	home, settings := homeWith(t, "before.json")
	before, _ := os.ReadFile(settings)
	unrelated := stripOwned(decoded(t, before))

	// Setup: exactly the four owned entries, everything else preserved.
	p, changed, d := ClaudeCode{Executable: svibeAt}.InstallIntegration("", home)
	if d.HasErrors() || !changed || p != settings {
		t.Fatalf("setup: %v %v %v", p, changed, d)
	}
	golden(t, settings, "after_setup.json")
	cmd := `"/Users/Jane Doe/bin/svibe" hook claude-code`
	want := map[string]string{
		"SessionStart/": cmd, "PostModelSwitch/": cmd, "UserPromptExpansion/": cmd, "PostToolUse/Skill": cmd,
	}
	if got := ownedCommands(t, settings); !reflect.DeepEqual(got, want) {
		t.Errorf("owned after setup = %v", got)
	}
	after, _ := os.ReadFile(settings)
	if !reflect.DeepEqual(stripOwned(decoded(t, after)), unrelated) {
		t.Error("setup changed unrelated content")
	}
	if !bytes.Contains(after, []byte("99999999999999999999")) || !bytes.Contains(after, []byte("<&>")) ||
		!bytes.Contains(after, []byte("status.sh && echo ok")) {
		t.Errorf("setup re-encoded unrelated values:\n%s", after)
	}

	// Setup again: already current, file untouched.
	if _, changed, d := (ClaudeCode{Executable: svibeAt}).InstallIntegration("", home); changed || d.HasErrors() {
		t.Errorf("second setup: changed=%v %v", changed, d)
	}
	if again, _ := os.ReadFile(settings); !bytes.Equal(again, after) {
		t.Error("a current setup rewrote the file")
	}

	// Update after the binary moved: only owned entries change.
	if _, changed, d := (ClaudeCode{Executable: svibeMoved}).InstallIntegration("", home); !changed || d.HasErrors() {
		t.Fatalf("update: changed=%v %v", changed, d)
	}
	golden(t, settings, "after_update.json")
	moved := `"/opt/new home/svibe" hook claude-code`
	for k, v := range ownedCommands(t, settings) {
		if v != moved {
			t.Errorf("%s = %q after update", k, v)
		}
	}
	updated, _ := os.ReadFile(settings)
	if !reflect.DeepEqual(stripOwned(decoded(t, updated)), unrelated) {
		t.Error("update changed unrelated content")
	}

	// Remove: exactly the owned entries go.
	p, removed, d := ClaudeCode{Executable: svibeMoved}.RemoveIntegration(home)
	if d.HasErrors() || !removed || p != settings {
		t.Fatalf("remove: %v %v %v", p, removed, d)
	}
	golden(t, settings, "after_remove.json")
	gone, _ := os.ReadFile(settings)
	if got := ownedCommands(t, settings); len(got) != 0 {
		t.Errorf("owned after remove = %v", got)
	}
	if !reflect.DeepEqual(decoded(t, gone), unrelated) {
		t.Errorf("remove changed unrelated content:\n%s", gone)
	}

	// Remove again: no-op success, file untouched.
	if _, removed, d := (ClaudeCode{}).RemoveIntegration(home); removed || d.HasErrors() {
		t.Errorf("second remove: removed=%v %v", removed, d)
	}
	if again, _ := os.ReadFile(settings); !bytes.Equal(again, gone) {
		t.Error("a no-op remove rewrote the file")
	}
}

// TestSetupIntoMissingFileAndRemoveLeavesNoHooksKey: setup creates the file;
// removing everything svibe added leaves no empty hooks object behind.
func TestSetupIntoMissingFileAndRemoveLeavesNoHooksKey(t *testing.T) {
	home, settings := homeWith(t, "")
	if _, changed, d := (ClaudeCode{Executable: svibeAt}).InstallIntegration("", home); !changed || d.HasErrors() {
		t.Fatalf("setup: %v %v", changed, d)
	}
	if len(ownedCommands(t, settings)) != 4 {
		t.Errorf("owned = %v", ownedCommands(t, settings))
	}
	if _, removed, d := (ClaudeCode{}).RemoveIntegration(home); !removed || d.HasErrors() {
		t.Fatalf("remove: %v %v", removed, d)
	}
	if got := strings.TrimSpace(readText(t, settings)); got != "{}" {
		t.Errorf("after remove: %s", got)
	}
}

func readText(t *testing.T, p string) string {
	t.Helper()
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestUnparseableSettingsRefused: setup and remove leave an unparseable file
// byte-for-byte unchanged, and setup prints the entries to add by hand.
func TestUnparseableSettingsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"syntax":        `{"model": "opus",`,
		"comment":       "{\n  // a comment\n  \"model\": \"opus\"\n}\n",
		"not an object": `["hooks"]`,
		"hooks a list":  `{"hooks": []}`,
		"groups object": `{"hooks": {"Stop": {"hooks": []}}}`,
		"entries obj":   `{"hooks": {"Stop": [{"hooks": {"type": "command"}}]}}`,
	} {
		home, settings := homeWith(t, "")
		if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(settings, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}

		_, changed, d := ClaudeCode{Executable: svibeAt}.InstallIntegration("", home)
		if changed || !d.HasErrors() {
			t.Errorf("%s: setup changed=%v, diags %v", name, changed, d)
		}
		msg := d.Sorted()[0].Message
		for _, want := range []string{`\"/Users/Jane Doe/bin/svibe\" hook claude-code`, `"PostToolUse"`, `"matcher": "Skill"`, "UserPromptExpansion"} {
			if !strings.Contains(msg, want) {
				t.Errorf("%s: message lacks %q:\n%s", name, want, msg)
			}
		}
		if _, removed, d := (ClaudeCode{}).RemoveIntegration(home); removed || !d.HasErrors() {
			t.Errorf("%s: remove removed=%v, diags %v", name, removed, d)
		}
		if readText(t, settings) != body {
			t.Errorf("%s: file changed", name)
		}
	}
}

func TestOwnedHookCommand(t *testing.T) {
	for cmd, want := range map[string]bool{
		`"/usr/local/bin/svibe" hook claude-code`:             true,
		`"/Users/Jane Doe/bin/svibe" hook claude-code`:        true,
		`"C:/Program Files/svibe/svibe.exe" hook claude-code`: true,
		`"C:\Program Files\svibe\svibe.exe" hook claude-code`: true,
		`/usr/local/bin/svibe hook claude-code`:               true,
		`svibe hook claude-code`:                              true,
		`  svibe   hook   claude-code  `:                      true,
		`svibe hook opencode`:                                 false,
		`svibe hook claude-code --extra`:                      false,
		`svibe hook`:                                          false,
		`svibe`:                                               false,
		`"/bin/svibe"hook claude-code`:                        false,
		`"/bin/svibe hook claude-code`:                        false,
		`/bin/svibe-dev hook claude-code`:                     false,
		`/bin/notsvibe hook claude-code`:                      false,
		`SVIBE_CONFIG_HOME=/x svibe hook claude-code`:         false,
		`bash -c 'svibe hook claude-code'`:                    false,
		`svibe hook claude-code && rm -rf /`:                  false,
		``:                                                    false,
	} {
		if got := OwnedHookCommand(cmd); got != want {
			t.Errorf("OwnedHookCommand(%q) = %v, want %v", cmd, got, want)
		}
	}
	if c := HookCommand(`C:\Program Files\svibe\svibe.exe`); !OwnedHookCommand(c) {
		t.Errorf("HookCommand output not owned: %s", c)
	}
}

func TestHookCommandRunsLiteralExecutablePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture is a POSIX shell script")
	}
	shell, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("Bash not installed")
	}
	dir := filepath.Join(t.TempDir(), "path with spaces $SVIBE_TEST \"quotes\" \\ and `ticks`")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "svibe")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	command := HookCommand(path)
	if !OwnedHookCommand(command) {
		t.Fatalf("generated hook is not owned: %q", command)
	}
	out, err := exec.Command(shell, "-c", command).CombinedOutput()
	if err != nil || string(out) != "hook\nclaude-code\n" {
		t.Fatalf("hook invocation: %v\n%s", err, out)
	}
}

// TestSetupRefusesAnUnrecognizableExecutable: an entry svibe would not
// recognize as its own is never written.
func TestSetupRefusesAnUnrecognizableExecutable(t *testing.T) {
	home, settings := homeWith(t, "")
	_, changed, d := ClaudeCode{Executable: "/tmp/go-build/svibe.test"}.InstallIntegration("", home)
	if changed || !d.HasErrors() {
		t.Errorf("changed=%v %v", changed, d)
	}
	if _, err := os.Stat(settings); err == nil {
		t.Error("settings written")
	}
}

// TestSetupWritesThroughDanglingSymlink: the link stays and its missing target
// is created, but not the directories leading to it.
func TestSetupWritesThroughDanglingSymlink(t *testing.T) {
	tests := []struct {
		name string
		// link is where settings.json points, given the dotfiles directory.
		link    func(dotfiles string) string
		via     string // an intermediate link in dotfiles, to settings.json there
		wantErr bool
	}{
		{name: "absolute", link: func(d string) string { return filepath.Join(d, "settings.json") }},
		{name: "relative", link: func(string) string { return filepath.Join("..", "dotfiles", "settings.json") }},
		{name: "chained", link: func(d string) string { return filepath.Join(d, "via.json") }, via: "via.json"},
		{name: "missing directory", link: func(d string) string { return filepath.Join(d, "gone", "settings.json") }, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(ClaudeConfigDirEnv, "")
			home := t.TempDir()
			dotfiles := filepath.Join(home, "dotfiles")
			settings := UserSettingsPath(home)
			for _, dir := range []string{dotfiles, filepath.Dir(settings)} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tt.via != "" {
				if err := os.Symlink("settings.json", filepath.Join(dotfiles, tt.via)); err != nil {
					t.Skip("symlinks unavailable:", err)
				}
			}
			if err := os.Symlink(tt.link(dotfiles), settings); err != nil {
				t.Skip("symlinks unavailable:", err)
			}

			cc := ClaudeCode{Executable: svibeMoved}
			_, changed, d := cc.InstallIntegration("", home)
			if d.HasErrors() != tt.wantErr || changed == tt.wantErr {
				t.Fatalf("changed=%v diagnostics=%v", changed, d)
			}
			if got, err := os.Readlink(settings); err != nil || got != tt.link(dotfiles) {
				t.Errorf("the link was replaced: %q, %v", got, err)
			}
			if tt.wantErr {
				if _, err := os.Stat(filepath.Join(dotfiles, "gone")); !os.IsNotExist(err) {
					t.Errorf("setup created the target's directory: %v", err)
				}
				return
			}
			if info, err := os.Lstat(filepath.Join(dotfiles, "settings.json")); err != nil || !info.Mode().IsRegular() {
				t.Errorf("the target was not created: %v", err)
			}
			if d := cc.VerifyIntegration(home); d.HasErrors() {
				t.Errorf("hooks not readable through the link: %v", d)
			}
		})
	}
}

// TestSetupWritesThroughSymlink: a settings file managed as a symlink (by a
// dotfiles tool, say) stays a symlink.
func TestSetupWritesThroughSymlink(t *testing.T) {
	home, settings := homeWith(t, "")
	target := filepath.Join(t.TempDir(), "dotfiles-settings.json")
	if err := os.WriteFile(target, []byte(`{"model": "opus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, settings); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if _, _, d := (ClaudeCode{Executable: svibeAt}).InstallIntegration("", home); d.HasErrors() {
		t.Fatal(d)
	}
	if info, err := os.Lstat(settings); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("settings.json is no longer a symlink: %v", err)
	}
	if !strings.Contains(readText(t, target), "hook claude-code") || !strings.Contains(readText(t, target), "opus") {
		t.Errorf("target = %s", readText(t, target))
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode().Perm())
	}
}

func TestClaudeConfigDirIsHonored(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(ClaudeConfigDirEnv, dir)
	if got := UserSettingsPath("/home/x"); got != filepath.Join(dir, "settings.json") {
		t.Errorf("path = %s", got)
	}
	t.Setenv(ClaudeConfigDirEnv, "")
	if got := UserSettingsPath("/home/x"); got != filepath.Join("/home/x", ".claude", "settings.json") {
		t.Errorf("path = %s", got)
	}
	if got := UserSettingsPath(""); got != "" {
		t.Errorf("no home: %s", got)
	}
}

// TestVerifyAndStatus: sync verification fails only when owned entries are
// missing; status warns when missing or not current.
func TestVerifyAndStatus(t *testing.T) {
	codes := func(st Status) string {
		var c []string
		for _, x := range st.Diagnostics.Sorted() {
			c = append(c, x.Code)
		}
		return strings.Join(c, ",")
	}
	cc := ClaudeCode{Executable: svibeAt}

	home, settings := homeWith(t, "before.json") // one stale owned entry only
	if d := cc.VerifyIntegration(home); !d.HasErrors() || !strings.Contains(d.Sorted()[0].Message, "admin setup claude-code") {
		t.Errorf("partial hooks should fail verification: %v", d)
	}
	if st := cc.Status("", home); st.IntegrationInstalled || codes(st) != "status.claude-code.hooks-missing" ||
		st.IntegrationPath != settings {
		t.Errorf("partial status = %+v", st)
	}
	if !cc.IntegrationInstalled(home) {
		t.Error("an owned entry is present, so remove and update must treat it as installed")
	}

	if _, _, d := cc.InstallIntegration("", home); d.HasErrors() {
		t.Fatal(d)
	}
	if d := cc.VerifyIntegration(home); d.HasErrors() {
		t.Errorf("installed hooks fail verification: %v", d)
	}
	if st := cc.Status("", home); !st.IntegrationInstalled || codes(st) != "" {
		t.Errorf("current status = %+v", st)
	}

	moved := ClaudeCode{Executable: svibeMoved}
	if d := moved.VerifyIntegration(home); d.HasErrors() {
		t.Errorf("an outdated path is a status warning, not a sync failure: %v", d)
	}
	if st := moved.Status("", home); !st.IntegrationInstalled || codes(st) != "status.claude-code.hooks-stale" {
		t.Errorf("stale status = %+v", st)
	}

	empty, _ := homeWith(t, "")
	if d := cc.VerifyIntegration(empty); !d.HasErrors() {
		t.Error("no settings file should fail verification")
	}
	if cc.IntegrationInstalled(empty) {
		t.Error("nothing installed")
	}
}

// TestDuplicateOwnedEntriesAreNotCurrent: a hand-copied extra svibe entry
// makes the set inexact, and setup collapses it to one per event.
func TestDuplicateOwnedEntriesAreNotCurrent(t *testing.T) {
	home, settings := homeWith(t, "")
	cc := ClaudeCode{Executable: svibeAt}
	if _, _, d := cc.InstallIntegration("", home); d.HasErrors() {
		t.Fatal(d)
	}
	s, err := readUserSettings(settings)
	if err != nil {
		t.Fatal(err)
	}
	var stop []map[string]any
	stop = append(stop, desiredGroup(hookSpec{Event: "Stop"}, HookCommand(svibeAt)))
	s.hooks["Stop"] = mustMarshal(stop)
	if err := s.write(s.hooks); err != nil {
		t.Fatal(err)
	}
	if st := cc.Status("", home); len(st.Diagnostics) != 1 {
		t.Errorf("status = %+v", st)
	}
	if _, changed, d := cc.InstallIntegration("", home); !changed || d.HasErrors() {
		t.Fatalf("update: %v %v", changed, d)
	}
	if got := ownedCommands(t, settings); len(got) != 4 || got["Stop/"] != "" {
		t.Errorf("owned = %v", got)
	}
}
