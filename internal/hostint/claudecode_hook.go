package hostint

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// Claude Code hook events (multi-host spec D4, D5). The user-level hooks
// installed by admin run "svibe hook claude-code", which hands each payload to
// ParseHookPayload. Everything here is parsing; the advice decision stays in
// the advise logic (12.4).

// Hook event names svibe acts on.
const (
	EventSessionStart        = "SessionStart"
	EventPostModelSwitch     = "PostModelSwitch"
	EventUserPromptExpansion = "UserPromptExpansion"
	EventPostToolUse         = "PostToolUse"
)

// skillNamespace prefixes every skill the svibe plugin provides (D2).
const skillNamespace = PluginName + ":"

// maxHookPayload bounds how much of stdin is read. Hook payloads are small;
// a PostToolUse payload also carries the tool response, which for a Skill
// load is a short status object.
const maxHookPayload = 8 << 20

// HookPayload is the subset of a Claude Code hook payload svibe reads.
type HookPayload struct {
	SessionID      string
	TranscriptPath string
	Cwd            string
	Event          string

	// Model is SessionStart.model (interactive sessions only, E3).
	Model string
	// ToModel is PostModelSwitch.to_model (E3).
	ToModel string

	// ToolName, ToolSkill, and ToolUseID come from PostToolUse (E1, E4).
	ToolName  string
	ToolSkill string
	ToolUseID string

	// ExpansionType, CommandName, and CommandSource come from
	// UserPromptExpansion (E1).
	ExpansionType string
	CommandName   string
	CommandSource string
}

// ErrHookPayload reports stdin that is not a hook payload object.
var ErrHookPayload = errors.New("not a hook payload")

// ParseHookPayload reads one hook payload.
//
// Fields are read leniently: a field of an unexpected type reads as empty
// rather than failing the whole payload, because the payload format belongs
// to the host and may grow.
func ParseHookPayload(r io.Reader) (HookPayload, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxHookPayload))
	if err != nil {
		return HookPayload{}, err
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return HookPayload{}, ErrHookPayload
	}
	p := HookPayload{
		SessionID:      str(obj["session_id"]),
		TranscriptPath: str(obj["transcript_path"]),
		Cwd:            str(obj["cwd"]),
		Event:          str(obj["hook_event_name"]),
		Model:          str(obj["model"]),
		ToModel:        str(obj["to_model"]),
		ToolName:       str(obj["tool_name"]),
		ToolUseID:      str(obj["tool_use_id"]),
		ExpansionType:  str(obj["expansion_type"]),
		CommandName:    str(obj["command_name"]),
		CommandSource:  str(obj["command_source"]),
	}
	var input map[string]json.RawMessage
	if json.Unmarshal(obj["tool_input"], &input) == nil {
		p.ToolSkill = str(input["skill"])
	}
	return p, nil
}

// str decodes a JSON string, or returns "" for anything else.
func str(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// Skill returns the svibe skill this event loads, without its namespace
// (D5.4). Skills from other plugins, user skills, and non-plugin slash
// commands are not svibe-managed and report false.
func (p HookPayload) Skill() (string, bool) {
	var name string
	switch p.Event {
	case EventPostToolUse:
		if p.ToolName != "Skill" {
			return "", false
		}
		name = p.ToolSkill
	case EventUserPromptExpansion:
		if p.ExpansionType != "slash_command" || p.CommandSource != "plugin" {
			return "", false
		}
		name = p.CommandName
	default:
		return "", false
	}
	skill, ok := strings.CutPrefix(name, skillNamespace)
	if !ok || skill == "" {
		return "", false
	}
	return skill, true
}

// ModelUpdate returns the model this event reports as current, from
// SessionStart.model or PostModelSwitch.to_model (D5.3). A headless
// SessionStart carries no model and reports false (E3).
func (p HookPayload) ModelUpdate() (string, bool) {
	var m string
	switch p.Event {
	case EventSessionStart:
		m = p.Model
	case EventPostModelSwitch:
		m = p.ToModel
	}
	return m, m != ""
}

// TranscriptWait bounds how long PostToolUse waits for the transcript record
// of the call it reports. The record is written just after the hook starts:
// 57-104 ms in probes (E4).
var TranscriptWait = time.Second

// transcriptPoll is how often the transcript is re-read while waiting.
const transcriptPoll = 10 * time.Millisecond

// CurrentModel returns the model to advise against, in the D5.5 order for
// the event, or "" when no source knows it. sessionModel is the model the
// session state recorded.
//
// At PostToolUse the model that issued the call is the one on the
// transcript record holding that tool_use_id, which appears shortly after
// the hook starts (E4). An earlier record is never used: after a model
// change it names the previous model. At UserPromptExpansion the prompt has
// not run yet, so session state is preferred and the transcript's last record
// is only a fallback.
func (p HookPayload) CurrentModel(sessionModel string) string {
	switch p.Event {
	case EventPostToolUse:
		if m := ToolUseModel(p.TranscriptPath, p.ToolUseID, TranscriptWait); m != "" {
			return m
		}
		return sessionModel
	case EventUserPromptExpansion:
		if sessionModel != "" {
			return sessionModel
		}
		return TranscriptModel(p.TranscriptPath)
	}
	return ""
}

// ToolUseModel returns message.model from the assistant record whose
// content holds a tool_use block with id toolUseID, reading the transcript as
// it grows for at most wait. It returns "" when the record does not appear in
// time, the file cannot be read, or the record's model is empty or
// <synthetic>.
func ToolUseModel(path, toolUseID string, wait time.Duration) string {
	if path == "" || toolUseID == "" {
		return ""
	}
	deadline := time.Now().Add(wait)
	var f *os.File
	for {
		var err error
		if f, err = os.Open(path); err == nil {
			break
		}
		if !time.Now().Before(deadline) {
			return ""
		}
		time.Sleep(transcriptPoll)
	}
	defer func() { _ = f.Close() }()

	// The reader picks up where it stopped, so each poll reads only what the
	// host appended. A line still being written is kept until it completes.
	r := bufio.NewReader(f)
	var partial []byte
	for {
		chunk, err := r.ReadBytes('\n')
		partial = append(partial, chunk...)
		if err == nil {
			if m, ok := toolUseRecord(partial, toolUseID); ok {
				return m
			}
			partial = partial[:0]
			continue
		}
		if err != io.EOF || !time.Now().Before(deadline) {
			// A final line without a newline may still be complete.
			m, _ := toolUseRecord(partial, toolUseID)
			return m
		}
		time.Sleep(transcriptPoll)
	}
}

// toolUseRecord reports whether line is the assistant record holding the
// tool_use block toolUseID, and its usable model.
func toolUseRecord(line []byte, toolUseID string) (string, bool) {
	if !bytes.Contains(line, []byte(toolUseID)) || !bytes.Contains(line, assistantMarker) {
		return "", false
	}
	var rec struct {
		Type    string `json:"type"`
		Message struct {
			Model   string `json:"model"`
			Content []struct {
				Type string `json:"type"`
				ID   string `json:"id"`
			} `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &rec) != nil || rec.Type != "assistant" {
		return "", false
	}
	for _, c := range rec.Message.Content {
		if c.Type == "tool_use" && c.ID == toolUseID {
			if rec.Message.Model == syntheticModel {
				return "", true
			}
			return rec.Message.Model, true
		}
	}
	return "", false
}

// syntheticModel marks transcript records Claude Code writes itself rather
// than receiving from a model (R-09).
const syntheticModel = "<synthetic>"

// TranscriptModel returns message.model from the last assistant record in a
// Claude Code transcript, or "" when there is none or the file cannot be
// read.
//
// The transcript format is undocumented, so the reader is deliberately
// narrow: it reads only records with type "assistant" and their
// message.model, skips records whose model is empty or <synthetic>, and
// ignores lines that do not parse.
func TranscriptModel(path string) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()

	var last string
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if m := assistantModel(line); m != "" {
			last = m
		}
		if err != nil {
			return last
		}
	}
}

// assistantMarker is a cheap prefilter: most transcript lines are not
// assistant records, and some are large.
var assistantMarker = []byte(`"assistant"`)

func assistantModel(line []byte) string {
	if !bytes.Contains(line, assistantMarker) {
		return ""
	}
	var rec struct {
		Type    string `json:"type"`
		Message struct {
			Model string `json:"model"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &rec) != nil || rec.Type != "assistant" {
		return ""
	}
	if rec.Message.Model == syntheticModel {
		return ""
	}
	return rec.Message.Model
}
