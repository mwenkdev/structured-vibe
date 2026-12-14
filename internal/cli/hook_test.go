package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/managed"
	"github.com/mwenkdev/structured-vibe/internal/paths"
)

// svibe hook claude-code (multi-host spec D5, D6). Payloads come from the
// captured fixtures in internal/hostint/testdata/claudecode.

const claudeRegistry = `
version: 1
models:
  claude-haiku-5-5:
    tier: C
    aliases:
      - claude-haiku-5-5
  claude-opus-5-5:
    tier: A
    aliases:
      - claude-opus-5-5
`

type hookEnv struct {
	configHome string
	manifest   managed.Manifest
	repo       string
	sessions   string
}

// newHookEnv is a Claude Code project whose core holds sv-plan (tier A) and
// sv-review (no recommendation), with a registry naming haiku C and opus A.
func newHookEnv(t *testing.T, harnesses string) hookEnv {
	t.Helper()
	configHome := t.TempDir()
	m := newInstallation(t, configHome, map[string]string{"sv-plan": "A", "sv-review": ""})
	if err := os.WriteFile(filepath.Join(configHome, filepath.FromSlash(managed.ModelRegistryPath)),
		[]byte(claudeRegistry), 0o644); err != nil {
		t.Fatal(err)
	}
	var rel []string
	for k := range m {
		rel = append(rel, k)
	}
	// Most payloads name a transcript that never appears; do not wait the
	// production second for each.
	old := hostint.TranscriptWait
	hostint.TranscriptWait = 20 * time.Millisecond
	t.Cleanup(func() { hostint.TranscriptWait = old })

	repo := newRepo(t)
	if harnesses != "" {
		writeProjectManifest(t, repo, "harnesses: "+harnesses+"\n")
	}
	return hookEnv{
		configHome: configHome,
		manifest:   manifestFor(t, configHome, rel...),
		repo:       repo,
		sessions:   filepath.Join(t.TempDir(), "sessions"),
	}
}

// payload loads a captured fixture and overrides fields.
func payload(t *testing.T, name string, set map[string]any) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "hostint", "testdata", "claudecode", name))
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	for k, v := range set {
		if v == nil {
			delete(obj, k)
			continue
		}
		obj[k] = v
	}
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func transcriptFixture(name string) string {
	abs, _ := filepath.Abs(filepath.Join("..", "hostint", "testdata", "claudecode", name))
	return abs
}

// at fills in the fields every payload in a test shares: the project, a
// transcript that does not exist unless the test names one, and a session.
func (h hookEnv) at(t *testing.T, set map[string]any) map[string]any {
	t.Helper()
	full := map[string]any{
		"cwd":             h.repo,
		"session_id":      "session-1",
		"transcript_path": filepath.Join(t.TempDir(), "absent.jsonl"),
	}
	for k, v := range set {
		full[k] = v
	}
	return full
}

func (h hookEnv) run(t *testing.T, stdin string) runOutput {
	t.Helper()
	t.Setenv(paths.ConfigHomeEnv, h.configHome)
	var out, errw bytes.Buffer
	e := &Env{
		Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errw,
		Cwd: t.TempDir(), Manifest: h.manifest, SessionDir: h.sessions,
	}
	err := Run(e, []string{"hook", "claude-code"})
	return runOutput{stdout: out.String(), stderr: errw.String(), err: err}
}

// warning asserts the hook exited 0 and returns its systemMessage, or "" when
// stdout was empty. Anything else on stdout fails the test.
func warning(t *testing.T, got runOutput) string {
	t.Helper()
	if got.err != nil {
		t.Fatalf("hook exited with %v\n%s", got.err, got.stderr)
	}
	if got.stdout == "" {
		return ""
	}
	dec := json.NewDecoder(strings.NewReader(got.stdout))
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		t.Fatalf("stdout is not JSON: %q", got.stdout)
	}
	if dec.More() {
		t.Fatalf("stdout holds more than one object: %q", got.stdout)
	}
	msg, ok := obj["systemMessage"].(string)
	if len(obj) != 1 || !ok || msg == "" {
		t.Fatalf("stdout is not a single systemMessage object: %q", got.stdout)
	}
	return msg
}

func (h hookEnv) noState(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(h.sessions); err == nil {
		t.Error("the hook wrote session state")
	}
}

// TestHookWarnsOncePerSkillAndModel walks the M3 scenario: a tier-A skill
// under haiku warns once, the repeat is silent, and after /model opus the
// skill is re-evaluated.
func TestHookWarnsOncePerSkillAndModel(t *testing.T) {
	h := newHookEnv(t, "[claude-code]")

	start := payload(t, "session_start_interactive.json", h.at(t, nil))
	if msg := warning(t, h.run(t, start)); msg != "" {
		t.Fatalf("SessionStart warned: %q", msg)
	}

	load := payload(t, "post_tool_use_skill.json", h.at(t, nil))
	msg := warning(t, h.run(t, load))
	if !strings.Contains(msg, `"sv-plan"`) || !strings.Contains(msg, "tier A") ||
		!strings.Contains(msg, "claude-haiku-5-5") || !strings.Contains(msg, "tier C") {
		t.Fatalf("first load: %q", msg)
	}
	if msg := warning(t, h.run(t, load)); msg != "" {
		t.Errorf("second load under the same model warned again: %q", msg)
	}
	// A typed /svibe:sv-plan under the same model is the same (skill, model).
	typed := payload(t, "user_prompt_expansion.json", h.at(t, nil))
	if msg := warning(t, h.run(t, typed)); msg != "" {
		t.Errorf("typed load after a tool load warned again: %q", msg)
	}

	sw := payload(t, "post_model_switch.json", h.at(t, nil))
	if msg := warning(t, h.run(t, sw)); msg != "" {
		t.Fatalf("PostModelSwitch warned: %q", msg)
	}
	// Opus meets tier A, so re-evaluation is silent; back on haiku it is
	// already handled.
	if msg := warning(t, h.run(t, load)); msg != "" {
		t.Errorf("load under opus warned: %q", msg)
	}
	state := readState(t, h)
	if state.Model != "claude-opus-5-5" {
		t.Errorf("state model = %q", state.Model)
	}
	want := []string{"sv-plan/claude-haiku-5-5", "sv-plan/claude-opus-5-5"}
	if got := handledKeys(state); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("handled = %v, want %v", got, want)
	}
}

// start runs the hook on another goroutine, as a separate hook process would
// overlap, and returns a function that waits for its output. The caller must
// have set the config home already.
func (h hookEnv) start(stdin, cwd string) (wait func() runOutput) {
	var out, errw bytes.Buffer
	done := make(chan error, 1)
	go func() {
		e := &Env{
			Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errw,
			Cwd: cwd, Manifest: h.manifest, SessionDir: h.sessions,
		}
		done <- Run(e, []string{"hook", "claude-code"})
	}()
	return func() runOutput {
		err := <-done
		return runOutput{stdout: out.String(), stderr: errw.String(), err: err}
	}
}

// TestHookParallelSkillLoads: the model can load several skills in one turn,
// so their hooks overlap. Every (skill, model) key must survive, and a skill
// loaded twice at once warns once (sv-bj8.16).
func TestHookParallelSkillLoads(t *testing.T) {
	h := newHookEnv(t, "[claude-code]")
	t.Setenv(paths.ConfigHomeEnv, h.configHome)
	store := hostint.SessionStore{Dir: h.sessions}
	if err := store.Save("session-1", hostint.SessionState{Model: "claude-haiku-5-5"}); err != nil {
		t.Fatal(err)
	}

	// Skills svibe does not know are handled, and so recorded, all the same.
	skills := []string{"sv-plan", "sv-plan", "sv-review", "a", "b", "c", "d", "e"}
	cwd := t.TempDir()
	var waits []func() runOutput
	for _, skill := range skills {
		waits = append(waits, h.start(payload(t, "post_tool_use_skill.json", h.at(t, map[string]any{
			"tool_input": map[string]any{"skill": "svibe:" + skill},
		})), cwd))
	}
	planWarnings := 0
	for i, wait := range waits {
		if msg := warning(t, wait()); msg != "" && skills[i] == "sv-plan" {
			planWarnings++
		}
	}
	if planWarnings != 1 {
		t.Errorf("sv-plan warned %d times, want 1", planWarnings)
	}

	state := store.Load("session-1")
	for _, skill := range skills {
		if !state.Has(hostint.SkillModel{Skill: skill, Model: "claude-haiku-5-5"}) {
			t.Errorf("lost %s; state = %+v", skill, state)
		}
	}
	if want := len(skills) - 1; len(state.Handled) != want || state.Model != "claude-haiku-5-5" {
		t.Errorf("want %d keys and the model kept, got %+v", want, state)
	}
}

// TestHookModelSwitchDuringSkillLoad: a model update that lands while a skill
// hook waits for its transcript record is kept, and so is the skill's key.
func TestHookModelSwitchDuringSkillLoad(t *testing.T) {
	h := newHookEnv(t, "[claude-code]")
	t.Setenv(paths.ConfigHomeEnv, h.configHome)
	hostint.TranscriptWait = 300 * time.Millisecond // restored by newHookEnv
	store := hostint.SessionStore{Dir: h.sessions}
	if err := store.Save("session-1", hostint.SessionState{Model: "claude-haiku-5-5"}); err != nil {
		t.Fatal(err)
	}

	cwd := t.TempDir()
	load := h.start(payload(t, "post_tool_use_skill.json", h.at(t, nil)), cwd)
	time.Sleep(100 * time.Millisecond)
	warning(t, h.start(payload(t, "post_model_switch.json",
		h.at(t, map[string]any{"to_model": "claude-opus-5-5"})), cwd)())
	warning(t, load())

	state := store.Load("session-1")
	if state.Model != "claude-opus-5-5" {
		t.Errorf("the model switch was lost: %+v", state)
	}
	if len(state.Handled) != 1 {
		t.Errorf("want one handled key, got %+v", state)
	}
}

// TestHookReevaluatesAfterSwitchToLowerTier: the switch matters even when the
// new model is the one that warns.
func TestHookReevaluatesAfterSwitchToLowerTier(t *testing.T) {
	h := newHookEnv(t, "[claude-code]")
	start := payload(t, "session_start_interactive.json", h.at(t, map[string]any{"model": "claude-opus-5-5"}))
	load := payload(t, "post_tool_use_skill.json", h.at(t, nil))
	sw := payload(t, "post_model_switch.json", h.at(t, map[string]any{"to_model": "claude-haiku-5-5"}))

	warning(t, h.run(t, start))
	if msg := warning(t, h.run(t, load)); msg != "" {
		t.Fatalf("opus warned: %q", msg)
	}
	warning(t, h.run(t, sw))
	if msg := warning(t, h.run(t, load)); !strings.Contains(msg, "tier C") {
		t.Errorf("load after switching to haiku: %q", msg)
	}
}

func TestHookTypedSlashCommandWarns(t *testing.T) {
	h := newHookEnv(t, "[claude-code]")
	warning(t, h.run(t, payload(t, "session_start_interactive.json", h.at(t, nil))))
	msg := warning(t, h.run(t, payload(t, "user_prompt_expansion.json", h.at(t, nil))))
	if !strings.Contains(msg, `"sv-plan"`) || !strings.Contains(msg, "tier C") {
		t.Errorf("typed /svibe:sv-plan: %q", msg)
	}
}

// TestHookModelFromTranscript: at PostToolUse the transcript beats session
// state, and a trailing <synthetic> record does not hide the real model.
func TestHookModelFromTranscript(t *testing.T) {
	for _, tr := range []string{"transcript_post_tool_use.jsonl", "transcript_synthetic.jsonl"} {
		h := newHookEnv(t, "[claude-code]")
		warning(t, h.run(t, payload(t, "session_start_interactive.json",
			h.at(t, map[string]any{"model": "claude-opus-5-5"}))))
		load := payload(t, "post_tool_use_skill.json",
			h.at(t, map[string]any{"transcript_path": transcriptFixture(tr)}))
		if msg := warning(t, h.run(t, load)); !strings.Contains(msg, "claude-haiku-5-5") || !strings.Contains(msg, "tier C") {
			t.Errorf("%s: %q", tr, msg)
		}
	}
}

// TestHookExpansionPrefersState: at UserPromptExpansion the transcript only
// reflects the previous turn, so session state wins; without state the
// transcript is the fallback.
func TestHookExpansionPrefersState(t *testing.T) {
	tr := transcriptFixture("transcript_post_tool_use.jsonl") // haiku

	h := newHookEnv(t, "[claude-code]")
	warning(t, h.run(t, payload(t, "session_start_interactive.json",
		h.at(t, map[string]any{"model": "claude-opus-5-5"}))))
	typed := payload(t, "user_prompt_expansion.json", h.at(t, map[string]any{"transcript_path": tr}))
	if msg := warning(t, h.run(t, typed)); msg != "" {
		t.Errorf("state says opus, but warned: %q", msg)
	}

	h = newHookEnv(t, "[claude-code]")
	typed = payload(t, "user_prompt_expansion.json", h.at(t, map[string]any{"transcript_path": tr}))
	if msg := warning(t, h.run(t, typed)); !strings.Contains(msg, "claude-haiku-5-5") {
		t.Errorf("no state, transcript fallback: %q", msg)
	}
}

// TestHookUnknownModelWarns: no transcript and no state give the standard
// unknown-model warning, once.
func TestHookUnknownModelWarns(t *testing.T) {
	h := newHookEnv(t, "[claude-code]")
	load := payload(t, "post_tool_use_skill.json", h.at(t, nil))
	msg := warning(t, h.run(t, load))
	if !strings.Contains(msg, "registry") || !strings.Contains(msg, `"sv-plan"`) {
		t.Errorf("unknown model: %q", msg)
	}
	if msg := warning(t, h.run(t, load)); msg != "" {
		t.Errorf("unknown model warned twice: %q", msg)
	}
}

// TestHookSilentCases: non-svibe skills, non-plugin commands, skills without
// a recommendation, and unknown skills print nothing.
func TestHookSilentCases(t *testing.T) {
	h := newHookEnv(t, "[claude-code]")
	for name, in := range map[string]string{
		"other plugin skill": payload(t, "post_tool_use_skill.json",
			h.at(t, map[string]any{"tool_input": map[string]any{"skill": "beads:ready"}})),
		"user skill": payload(t, "post_tool_use_skill.json",
			h.at(t, map[string]any{"tool_input": map[string]any{"skill": "sv-plan"}})),
		"non-plugin slash command": payload(t, "user_prompt_expansion.json",
			h.at(t, map[string]any{"command_source": "projectSettings"})),
		"headless SessionStart": payload(t, "session_start_headless.json", h.at(t, nil)),
	} {
		if msg := warning(t, h.run(t, in)); msg != "" {
			t.Errorf("%s warned: %q", name, msg)
		}
	}
	h.noState(t)

	for name, skill := range map[string]string{"no recommendation": "svibe:sv-review", "unknown skill": "svibe:nope"} {
		in := payload(t, "post_tool_use_skill.json", h.at(t, map[string]any{"tool_input": map[string]any{"skill": skill}}))
		if msg := warning(t, h.run(t, in)); msg != "" {
			t.Errorf("%s warned: %q", name, msg)
		}
	}
}

// TestHookOutsideClaudeCodeProjects: a project whose harnesses do not include
// claude-code, a project with no harness, and a directory outside Git get no
// output and no state, even for a skill that would warn.
func TestHookOutsideClaudeCodeProjects(t *testing.T) {
	for name, harnesses := range map[string]string{"opencode only": "[opencode]", "no harness": ""} {
		h := newHookEnv(t, harnesses)
		if harnesses == "" {
			if err := os.MkdirAll(paths.ProjectPackDir(h.repo), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, in := range []string{
			payload(t, "session_start_interactive.json", h.at(t, nil)),
			payload(t, "post_tool_use_skill.json", h.at(t, nil)),
			payload(t, "user_prompt_expansion.json", h.at(t, nil)),
		} {
			if msg := warning(t, h.run(t, in)); msg != "" {
				t.Errorf("%s: warned %q", name, msg)
			}
		}
		h.noState(t)
	}

	h := newHookEnv(t, "[claude-code]")
	outside := t.TempDir()
	for _, in := range []string{
		payload(t, "session_start_interactive.json", h.at(t, map[string]any{"cwd": outside})),
		payload(t, "post_tool_use_skill.json", h.at(t, map[string]any{"cwd": outside})),
		payload(t, "post_tool_use_skill.json", h.at(t, map[string]any{"cwd": nil})),
	} {
		if msg := warning(t, h.run(t, in)); msg != "" {
			t.Errorf("outside Git: warned %q", msg)
		}
	}
	h.noState(t)
}

// TestHookSwallowsFailures: malformed input, a missing transcript, an
// unwritable state directory, a broken installation, and no stdin all exit 0
// with nothing on stdout.
func TestHookSwallowsFailures(t *testing.T) {
	h := newHookEnv(t, "[claude-code]")
	for _, in := range []string{"", "not json", "[1,2]", `{"hook_event_name":`, strings.Repeat("x", 1<<16)} {
		got := h.run(t, in)
		if msg := warning(t, got); msg != "" {
			t.Errorf("%.20q: warned %q", in, msg)
		}
	}

	// Unwritable state directory: the warning cannot be recorded, so it is
	// dropped rather than repeated on every load.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	blocked := h
	blocked.sessions = filepath.Join(file, "sessions")
	load := payload(t, "post_tool_use_skill.json", blocked.at(t, nil))
	if msg := warning(t, blocked.run(t, load)); msg != "" {
		t.Errorf("unwritable state dir: warned %q", msg)
	}

	// A missing managed file fails integrity before other commands run; the
	// hook stays silent and exits 0, with nothing on stderr either.
	broken := newHookEnv(t, "[claude-code]")
	broken.manifest = managed.Manifest{"core/skills/gone/SKILL.md": "0000"}
	for k, v := range h.manifest {
		broken.manifest[k] = v
	}
	got := broken.run(t, payload(t, "post_tool_use_skill.json", broken.at(t, nil)))
	if msg := warning(t, got); msg != "" || got.stderr != "" {
		t.Errorf("broken install: stdout %q, stderr %q", got.stdout, got.stderr)
	}
	broken.noState(t)

	t.Setenv(paths.ConfigHomeEnv, h.configHome)
	var out bytes.Buffer
	if err := Run(&Env{Stdout: &out, Stderr: &out, Manifest: h.manifest, SessionDir: h.sessions},
		[]string{"hook", "claude-code"}); err != nil || out.Len() != 0 {
		t.Errorf("no stdin: %v, %q", err, out.String())
	}
}

func TestHookUsage(t *testing.T) {
	for _, args := range [][]string{{"hook"}, {"hook", "opencode"}, {"hook", "claude-code", "extra"}, {"hook", "--help"}} {
		got := runCLI(t, t.TempDir(), t.TempDir(), args...)
		// Never 2, which Claude Code treats as a blocking error.
		if ee, ok := got.err.(*ExitError); !ok || ee.Code != 1 {
			t.Errorf("%v: want exit 1, got %v", args, got.err)
		}
		if !strings.Contains(got.stderr, "usage: svibe hook claude-code") || got.stdout != "" {
			t.Errorf("%v: stdout %q, stderr %q", args, got.stdout, got.stderr)
		}
	}
}

func readState(t *testing.T, h hookEnv) hostint.SessionState {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(h.sessions, "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("state files = %v, %v", files, err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var st hostint.SessionState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func handledKeys(st hostint.SessionState) []string {
	var out []string
	for _, h := range st.Handled {
		out = append(out, h.Skill+"/"+h.Model)
	}
	return out
}
