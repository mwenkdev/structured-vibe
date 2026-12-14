package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"github.com/mwenkdev/structured-vibe/internal/env"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/resolve"
)

// hookCommand is the subcommand host hooks invoke.
const hookCommand = "hook"

// runHook handles one Claude Code hook event (multi-host spec D5).
//
// The hooks fire in every Claude Code session on the machine, so the command
// never disrupts the host. It always exits 0, writes nothing to stdout except
// a single {"systemMessage": ...} object when it warns, and swallows every
// error, including an integrity failure and a panic. Only a malformed
// command line, which no installed hook produces, fails, and it exits 1 rather
// than the usual usage code 2: Claude Code treats exit 2 as a blocking error
// that can stop the prompt or feed stderr to the model.
func runHook(e *Env, args []string) (err error) {
	if len(args) != 1 || args[0] != hostint.ClaudeCodeName {
		fmt.Fprintf(e.Stderr, "svibe: usage: svibe hook %s (run by the Claude Code hooks; reads the event on stdin)\n",
			hostint.ClaudeCodeName)
		return Failure
	}
	defer func() {
		if recover() != nil {
			err = nil
		}
	}()

	// Integrity is still checked before the command runs (architecture
	// 16.2), but a failure only means no advice: it must not reach the host.
	quiet := *e
	quiet.Stderr = io.Discard
	if quiet.checkIntegrity() != nil {
		return nil
	}

	if msg := claudeCodeHook(e); msg != "" {
		_ = json.NewEncoder(e.Stdout).Encode(struct {
			SystemMessage string `json:"systemMessage"`
		}{msg})
	}
	return nil
}

// claudeCodeHook processes the payload on stdin and returns the warning to
// show the human, or "".
func claudeCodeHook(e *Env) string {
	if e.Stdin == nil {
		return ""
	}
	p, err := hostint.ParseHookPayload(e.Stdin)
	if err != nil {
		return ""
	}

	// Decide from the payload alone whether the event matters, so the common
	// case (another skill, another event) costs no file system work.
	skill, isSkill := p.Skill()
	model, isModel := p.ModelUpdate()
	if !isSkill && !isModel {
		return ""
	}
	// Without a session there is nothing to remember or dedupe against.
	if p.SessionID == "" {
		return ""
	}

	// Only a Git project whose effective harnesses include claude-code gets
	// advice or state (D5.2).
	environment := claudeCodeProject(e, p.Cwd)
	if environment == nil {
		return ""
	}

	store, ok := e.sessionStore()
	if !ok {
		return ""
	}
	if isModel {
		_ = store.Update(p.SessionID, func(s *hostint.SessionState) bool {
			s.Model = model
			return true
		})
		return ""
	}

	// Finding the model can wait for the transcript, so this copy of the
	// state may be out of date afterwards. It only decides what to advise on;
	// recording the result re-reads it.
	state := store.Load(p.SessionID)
	key := hostint.SkillModel{Skill: skill, Model: p.CurrentModel(state.Model)}
	if state.Has(key) {
		return ""
	}

	resolution, rd := resolve.Resolve(resolve.Input{Packs: environment.Packs})
	if resolution == nil || rd.HasErrors() {
		// Do not cache: the project may be fixed later in the session.
		return ""
	}
	advice := buildAdvice(resolution, environment.Registry, key.Skill, key.Model)

	// Non-warning results are cached too, as the OpenCode plugin does. A
	// warning that cannot be recorded would repeat on every load, so it is
	// dropped instead. So is one that another hook recorded meanwhile.
	recorded := false
	err = store.Update(p.SessionID, func(s *hostint.SessionState) bool {
		if s.Has(key) {
			return false
		}
		s.Handled = append(s.Handled, key)
		recorded = true
		return true
	})
	if err != nil || !recorded || !advice.Warn {
		return ""
	}
	return advice.Message
}

// claudeCodeProject loads the environment at cwd and returns it only when cwd
// is in a Git project whose effective harnesses include claude-code.
func claudeCodeProject(e *Env, cwd string) *env.Environment {
	if cwd == "" {
		return nil
	}
	environment, d := env.LoadWithOptions(cwd, env.Options{Manifest: e.manifest()})
	if environment == nil || d.HasErrors() || environment.ProjectRoot == "" {
		return nil
	}
	harnesses, hd := effectiveHarnesses(environment, harnessRequired)
	if hd.HasErrors() || !slices.Contains(harnesses, hostint.ClaudeCodeName) {
		return nil
	}
	return environment
}

// sessionStore returns the hook state store, honoring the test override.
func (e *Env) sessionStore() (hostint.SessionStore, bool) {
	if e.SessionDir != "" {
		return hostint.SessionStore{Dir: e.SessionDir}, true
	}
	dir, err := hostint.DefaultSessionDir()
	if err != nil {
		return hostint.SessionStore{}, false
	}
	return hostint.SessionStore{Dir: dir}, true
}
