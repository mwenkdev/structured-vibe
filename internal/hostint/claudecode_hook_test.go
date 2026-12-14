package hostint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mwenkdev/structured-vibe/internal/lock"
)

// Hook payload parsing, model sources, and session state (multi-host spec D5,
// D6). Fixtures are described in testdata/claudecode/README.md.

func fixture(name string) string { return filepath.Join("testdata", "claudecode", name) }

func loadPayload(t *testing.T, name string) HookPayload {
	t.Helper()
	f, err := os.Open(fixture(name))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	p, err := ParseHookPayload(f)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return p
}

func TestParseCapturedPayloads(t *testing.T) {
	post := loadPayload(t, "post_tool_use_skill.json")
	if post.Event != EventPostToolUse || post.ToolName != "Skill" || post.ToolSkill != "svibe:sv-plan" {
		t.Errorf("PostToolUse = %+v", post)
	}
	if post.SessionID == "" || post.Cwd != "/repo" || !strings.HasSuffix(post.TranscriptPath, ".jsonl") {
		t.Errorf("PostToolUse common fields = %+v", post)
	}
	if s, ok := post.Skill(); !ok || s != "sv-plan" {
		t.Errorf("PostToolUse skill = %q, %v", s, ok)
	}

	exp := loadPayload(t, "user_prompt_expansion.json")
	if s, ok := exp.Skill(); !ok || s != "sv-plan" {
		t.Errorf("UserPromptExpansion skill = %q, %v (%+v)", s, ok, exp)
	}

	if m, ok := loadPayload(t, "session_start_interactive.json").ModelUpdate(); !ok || m != "claude-haiku-5-5" {
		t.Errorf("interactive SessionStart model = %q, %v", m, ok)
	}
	if m, ok := loadPayload(t, "post_model_switch.json").ModelUpdate(); !ok || m != "claude-opus-5-5" {
		t.Errorf("PostModelSwitch model = %q, %v", m, ok)
	}
	// Headless SessionStart carries no model (E3).
	if _, ok := loadPayload(t, "session_start_headless.json").ModelUpdate(); ok {
		t.Error("headless SessionStart should report no model")
	}
}

func TestParseRejectsNonObjects(t *testing.T) {
	for _, in := range []string{"", "not json", "[]", "null", `"x"`, `{"session_id":`} {
		if _, err := ParseHookPayload(strings.NewReader(in)); err == nil {
			t.Errorf("%q parsed", in)
		}
	}
}

// TestParseIsLenient: a field of an unexpected type reads as empty instead of
// failing the payload.
func TestParseIsLenient(t *testing.T) {
	p, err := ParseHookPayload(strings.NewReader(
		`{"hook_event_name":"PostToolUse","tool_name":"Skill","tool_input":"oops","model":{"id":1},"session_id":"s"}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.ToolSkill != "" || p.Model != "" || p.SessionID != "s" {
		t.Errorf("payload = %+v", p)
	}
}

// TestSkillIgnoresOtherSources: only svibe plugin skills are acted on (D5.4).
func TestSkillIgnoresOtherSources(t *testing.T) {
	cases := []struct {
		name string
		p    HookPayload
		want string
	}{
		{"skill tool, svibe", HookPayload{Event: EventPostToolUse, ToolName: "Skill", ToolSkill: "svibe:sv-plan"}, "sv-plan"},
		{"skill tool, other plugin", HookPayload{Event: EventPostToolUse, ToolName: "Skill", ToolSkill: "other:sv-plan"}, ""},
		{"skill tool, user skill", HookPayload{Event: EventPostToolUse, ToolName: "Skill", ToolSkill: "sv-plan"}, ""},
		{"skill tool, bare namespace", HookPayload{Event: EventPostToolUse, ToolName: "Skill", ToolSkill: "svibe:"}, ""},
		{"other tool", HookPayload{Event: EventPostToolUse, ToolName: "Read", ToolSkill: "svibe:sv-plan"}, ""},
		{"plugin slash command", HookPayload{Event: EventUserPromptExpansion, ExpansionType: "slash_command", CommandName: "svibe:sv-plan", CommandSource: "plugin"}, "sv-plan"},
		{"non-plugin slash command", HookPayload{Event: EventUserPromptExpansion, ExpansionType: "slash_command", CommandName: "svibe:sv-plan", CommandSource: "projectSettings"}, ""},
		{"other plugin's slash command", HookPayload{Event: EventUserPromptExpansion, ExpansionType: "slash_command", CommandName: "beads:ready", CommandSource: "plugin"}, ""},
		{"other expansion type", HookPayload{Event: EventUserPromptExpansion, ExpansionType: "file", CommandName: "svibe:sv-plan", CommandSource: "plugin"}, ""},
		{"pre tool use", HookPayload{Event: "PreToolUse", ToolName: "Skill", ToolSkill: "svibe:sv-plan"}, ""},
	}
	for _, c := range cases {
		got, ok := c.p.Skill()
		if got != c.want || ok != (c.want != "") {
			t.Errorf("%s: Skill() = %q, %v; want %q", c.name, got, ok, c.want)
		}
	}
}

func TestTranscriptModel(t *testing.T) {
	if m := TranscriptModel(fixture("transcript_post_tool_use.jsonl")); m != "claude-haiku-5-5" {
		t.Errorf("captured transcript: %q", m)
	}
	// Synthetic, empty-model, and unparseable lines after the real record
	// are skipped (R-09).
	if m := TranscriptModel(fixture("transcript_synthetic.jsonl")); m != "claude-haiku-5-5" {
		t.Errorf("synthetic transcript: %q", m)
	}
	if m := TranscriptModel(filepath.Join(t.TempDir(), "missing.jsonl")); m != "" {
		t.Errorf("missing transcript: %q", m)
	}
	if m := TranscriptModel(""); m != "" {
		t.Errorf("no transcript path: %q", m)
	}

	// A final line without a newline is read, and a user record that merely
	// mentions "assistant" is not an assistant record.
	p := filepath.Join(t.TempDir(), "t.jsonl")
	body := `{"type":"assistant","message":{"model":"claude-sonnet-5-5"}}` + "\n" +
		`{"type":"user","message":{"model":"x","content":"assistant"}}` + "\n" +
		`{"type":"assistant","message":{"model":"claude-opus-5-5"}}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if m := TranscriptModel(p); m != "claude-opus-5-5" {
		t.Errorf("unterminated last line: %q", m)
	}
}

// capturedToolUseID is the Skill call in the captured transcript and payload.
const capturedToolUseID = "toolu_016MKX6eedGC2oMqh1B7vKYH"

func TestParseToolUseID(t *testing.T) {
	if id := loadPayload(t, "post_tool_use_skill.json").ToolUseID; id != capturedToolUseID {
		t.Errorf("tool_use_id = %q", id)
	}
}

func TestToolUseModelFindsTheCallRecord(t *testing.T) {
	for _, f := range []string{"transcript_post_tool_use.jsonl", "transcript_synthetic.jsonl"} {
		if m := ToolUseModel(fixture(f), capturedToolUseID, 0); m != "claude-haiku-5-5" {
			t.Errorf("%s: %q", f, m)
		}
	}
	if m := ToolUseModel(fixture("transcript_post_tool_use.jsonl"), "toolu_other", 0); m != "" {
		t.Errorf("unknown id: %q", m)
	}
	if m := ToolUseModel(fixture("transcript_post_tool_use.jsonl"), "", time.Second); m != "" {
		t.Errorf("no id: %q", m)
	}
}

// appendLater writes lines to path after delay, as Claude Code does after
// PostToolUse starts (E4). A first chunk without its newline models a record
// caught half-written.
func appendLater(t *testing.T, path string, delay time.Duration, chunks ...string) {
	t.Helper()
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() {
		defer close(done)
		time.Sleep(delay)
		f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = f.Close() }()
		for _, c := range chunks {
			if _, err := f.WriteString(c); err != nil {
				t.Error(err)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
}

const previousTurn = `{"type":"assistant","message":{"model":"claude-haiku-5-5","content":[{"type":"text","text":"hi"}]}}` + "\n"

func callRecord(model, id string) string {
	return `{"type":"assistant","message":{"model":"` + model + `","content":[{"type":"tool_use","id":"` + id + `","name":"Skill"}]}}` + "\n"
}

// TestToolUseModelWaitsForTheRecord: at hook time the transcript holds only
// the previous turn (haiku); the call's record (sonnet) arrives later, partly
// written at first.
func TestToolUseModelWaitsForTheRecord(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(previousTurn), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := callRecord("claude-sonnet-5-5", "toolu_1")
	appendLater(t, p, 60*time.Millisecond, rec[:30], rec[30:])
	if m := ToolUseModel(p, "toolu_1", 2*time.Second); m != "claude-sonnet-5-5" {
		t.Errorf("model = %q", m)
	}
}

// TestToolUseModelWaitsForTheFile: a new session's transcript may not exist
// yet when the hook starts.
func TestToolUseModelWaitsForTheFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	appendLater(t, p, 60*time.Millisecond, callRecord("claude-sonnet-5-5", "toolu_1"))
	if m := ToolUseModel(p, "toolu_1", 2*time.Second); m != "claude-sonnet-5-5" {
		t.Errorf("model = %q", m)
	}
}

// TestToolUseModelGivesUp: when the record never arrives, the wait is bounded
// and the previous turn's model is not used.
func TestToolUseModelGivesUp(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(previousTurn), 0o644); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if m := ToolUseModel(p, "toolu_1", 100*time.Millisecond); m != "" {
		t.Errorf("model = %q", m)
	}
	if el := time.Since(start); el < 100*time.Millisecond || el > time.Second {
		t.Errorf("waited %v", el)
	}
	if m := ToolUseModel(filepath.Join(t.TempDir(), "missing"), "toolu_1", 50*time.Millisecond); m != "" {
		t.Errorf("missing file: %q", m)
	}
}

func TestToolUseModelSkipsSynthetic(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(p, []byte(callRecord("<synthetic>", "toolu_1")), 0o644); err != nil {
		t.Fatal(err)
	}
	if m := ToolUseModel(p, "toolu_1", time.Second); m != "" {
		t.Errorf("model = %q", m)
	}
}

// TestCurrentModelPrecedence: the D5.5 source order for each event.
func TestCurrentModelPrecedence(t *testing.T) {
	old := TranscriptWait
	TranscriptWait = 50 * time.Millisecond
	t.Cleanup(func() { TranscriptWait = old })

	transcript := fixture("transcript_post_tool_use.jsonl") // claude-haiku-5-5
	missing := filepath.Join(t.TempDir(), "missing.jsonl")
	const state = "claude-opus-5-5"

	cases := []struct {
		name       string
		event      string
		transcript string
		toolUseID  string
		state      string
		want       string
	}{
		{"post: call record wins", EventPostToolUse, transcript, capturedToolUseID, state, "claude-haiku-5-5"},
		{"post: state when the record is absent", EventPostToolUse, transcript, "toolu_other", state, state},
		{"post: state when no transcript", EventPostToolUse, missing, capturedToolUseID, state, state},
		{"post: unknown, never the previous turn", EventPostToolUse, transcript, "toolu_other", "", ""},
		{"expansion: state wins", EventUserPromptExpansion, transcript, "", state, state},
		{"expansion: transcript when no state", EventUserPromptExpansion, transcript, "", "", "claude-haiku-5-5"},
		{"expansion: unknown", EventUserPromptExpansion, missing, "", "", ""},
	}
	for _, c := range cases {
		p := HookPayload{Event: c.event, TranscriptPath: c.transcript, ToolUseID: c.toolUseID}
		if got := p.CurrentModel(c.state); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSessionStoreRoundTrip(t *testing.T) {
	s := SessionStore{Dir: filepath.Join(t.TempDir(), "sessions")}
	if st := s.Load("abc"); st.Model != "" || len(st.Handled) != 0 {
		t.Errorf("missing state = %+v", st)
	}
	want := SessionState{Model: "m", Handled: []SkillModel{{"sv-plan", "m"}}}
	if err := s.Save("abc", want); err != nil {
		t.Fatal(err)
	}
	got := s.Load("abc")
	if got.Model != "m" || !got.Has(SkillModel{"sv-plan", "m"}) || got.Has(SkillModel{"sv-plan", "n"}) {
		t.Errorf("round trip = %+v", got)
	}
	if st := s.Load("other"); st.Model != "" {
		t.Errorf("sessions share state: %+v", st)
	}
}

func TestSessionStoreCorruptReadsEmpty(t *testing.T) {
	dir := t.TempDir()
	s := SessionStore{Dir: dir}
	if err := os.WriteFile(filepath.Join(dir, sessionFile("abc")), []byte("{garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if st := s.Load("abc"); st.Model != "" || len(st.Handled) != 0 {
		t.Errorf("corrupt state = %+v", st)
	}
}

// TestSessionIDCannotEscape: the file name is a hash, so a hostile session
// ID cannot name a path outside the directory (R-08).
func TestSessionIDCannotEscape(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "sessions")
	s := SessionStore{Dir: dir}
	for _, id := range []string{"../escape", "../../etc/passwd", "a/b", `..\x`, "/abs", ""} {
		if err := s.Save(id, SessionState{Model: "m"}); err != nil {
			t.Fatalf("%q: %v", id, err)
		}
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "sessions" {
		t.Errorf("parent holds %v", entries)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.IsDir() || !ownedSessionFile(f.Name()) {
			t.Errorf("unexpected entry %q", f.Name())
		}
	}
}

// TestSessionStorePrunes: files older than 7 days go on the next write;
// newer ones and files svibe does not own stay.
func TestSessionStorePrunes(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	s := SessionStore{Dir: dir, Now: func() time.Time { return now }}

	old := filepath.Join(dir, sessionFile("old"))
	fresh := filepath.Join(dir, sessionFile("fresh"))
	oldTmp := filepath.Join(dir, "."+sessionFile("crashed")+".tmp-123")
	foreign := filepath.Join(dir, "notes.txt")
	for _, p := range []string{old, fresh, oldTmp, foreign} {
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	aged := now.Add(-SessionTTL - time.Hour)
	for _, p := range []string{old, oldTmp, foreign} {
		if err := os.Chtimes(p, aged, aged); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(fresh, now.Add(-SessionTTL+time.Hour), now.Add(-SessionTTL+time.Hour)); err != nil {
		t.Fatal(err)
	}

	if err := s.Save("current", SessionState{Model: "m"}); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{old: false, oldTmp: false, fresh: true, foreign: true,
		filepath.Join(dir, sessionFile("current")): true} {
		_, err := os.Stat(p)
		if exists := err == nil; exists != want {
			t.Errorf("%s exists = %v, want %v", filepath.Base(p), exists, want)
		}
	}
}

// TestSessionUpdateDoesNotWaitForever: a lock that stays held delays a hook
// by a bounded time, and its change is still saved. The lock file is not a
// session file, so pruning leaves it alone.
func TestSessionUpdateDoesNotWaitForever(t *testing.T) {
	s := SessionStore{Dir: t.TempDir()}
	old := SessionLockWait
	SessionLockWait = 50 * time.Millisecond
	t.Cleanup(func() { SessionLockWait = old })

	lockPath := filepath.Join(s.Dir, sessionLockName)
	held, err := lock.Acquire(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	aged := time.Now().Add(-2 * SessionTTL)
	if err := os.Chtimes(lockPath, aged, aged); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	err = s.Update("abc", func(st *SessionState) bool { st.Model = "m"; return true })
	if took := time.Since(start); err != nil || took < SessionLockWait || took > 5*time.Second {
		t.Errorf("err=%v after %v", err, took)
	}
	if got := s.Load("abc"); got.Model != "m" {
		t.Errorf("state = %+v", got)
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Errorf("pruning removed the lock file: %v", err)
	}
}

func TestSessionStoreUnwritableDir(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := SessionStore{Dir: filepath.Join(file, "sessions")}
	if err := s.Save("abc", SessionState{Model: "m"}); err == nil {
		t.Error("save under a file should fail")
	}
	if st := s.Load("abc"); st.Model != "" {
		t.Errorf("state = %+v", st)
	}
}
