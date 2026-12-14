package hostint

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/mwenkdev/structured-vibe/internal/atomicfile"
	"github.com/mwenkdev/structured-vibe/internal/diag"
)

// User-level hook entries in Claude Code's settings.json (multi-host spec
// D4). svibe owns exactly the hook entries whose command runs
// "svibe hook claude-code" (R-07); every other key, event, matcher group, and
// hook in the file is preserved. The file is read, merged in memory, and
// written through a temporary file and rename. An unparseable file is never
// edited.

// ClaudeConfigDirEnv relocates Claude Code's user configuration directory,
// and with it settings.json.
const ClaudeConfigDirEnv = "CLAUDE_CONFIG_DIR"

// hookSpec is one svibe-owned hook entry: the event and its matcher ("" for
// every occurrence of the event).
type hookSpec struct {
	Event   string
	Matcher string
}

// desiredHooks is the D4 event set, in the order setup writes them.
var desiredHooks = []hookSpec{
	{EventSessionStart, ""},
	{EventPostModelSwitch, ""},
	{EventUserPromptExpansion, ""},
	{EventPostToolUse, "Skill"},
}

// UserSettingsPath is Claude Code's user settings file:
// $CLAUDE_CONFIG_DIR/settings.json when that is set, otherwise
// <home>/.claude/settings.json. It is "" when neither is known.
func UserSettingsPath(home string) string {
	if dir := os.Getenv(ClaudeConfigDirEnv); dir != "" {
		return filepath.Join(dir, "settings.json")
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "settings.json")
}

// HookCommand is the command svibe installs: a literal shell argument for
// the executable path, followed by "hook claude-code" (R-07).
func HookCommand(executable string) string {
	return doubleQuoteShell(filepath.ToSlash(executable)) + " hook " + ClaudeCodeName
}

// The hook uses Claude Code's default Bash shell, including Git Bash on
// Windows. Double-quoted Bash words still need these four characters escaped.
var shellEscapes = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`")

func doubleQuoteShell(arg string) string {
	return `"` + shellEscapes.Replace(arg) + `"`
}

// quotedHookExecutable reads the first double-quoted word without expanding
// it. Unescaped backslashes before ordinary characters are left alone, so
// ownership also recognizes older Windows-style hook paths.
func quotedHookExecutable(s string) (exe, rest string, ok bool) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '"':
			return b.String(), s[i+1:], true
		case '\\':
			if i+1 < len(s) && strings.ContainsRune("\\\"$`", rune(s[i+1])) {
				i++
			}
		}
		b.WriteByte(s[i])
	}
	return "", "", false
}

// OwnedHookCommand reports whether a hook command is svibe-owned: a
// double-quoted or bare first token whose basename is svibe or svibe.exe,
// followed by exactly "hook claude-code" (R-07).
func OwnedHookCommand(command string) bool {
	s := strings.TrimSpace(command)
	var exe, rest string
	if strings.HasPrefix(s, `"`) {
		var ok bool
		exe, rest, ok = quotedHookExecutable(s)
		if !ok {
			return false
		}
		if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
			return false
		}
	} else {
		i := strings.IndexAny(s, " \t")
		if i < 0 {
			return false
		}
		exe, rest = s[:i], s[i:]
	}
	// Either separator, whatever the platform the file was written on.
	base := path.Base(strings.ReplaceAll(exe, `\`, "/"))
	if base != "svibe" && base != "svibe.exe" {
		return false
	}
	f := strings.Fields(rest)
	return len(f) == 2 && f[0] == "hook" && f[1] == ClaudeCodeName
}

// hookEntry is one hook inside a matcher group. Only the fields svibe reads;
// the entry itself is kept as raw JSON.
type hookEntry struct {
	Type    string `json:"type"`
	Command string `json:"command"`
}

// ownedEntry is a svibe-owned hook found in the file.
type ownedEntry struct {
	Event   string
	Matcher string
	Command string
	Type    string
	// Extra reports that the entry has fields beyond type and command, so it
	// is not exactly what setup writes.
	Extra bool
}

// userSettings is a parsed settings.json, kept as raw JSON wherever svibe
// does not need to look.
type userSettings struct {
	path string
	top  map[string]json.RawMessage
	// hooks is the "hooks" object, or nil when the key is absent.
	hooks map[string]json.RawMessage
	// owned are the svibe-owned entries, in file order.
	owned []ownedEntry
}

// errSettingsShape reports a settings file svibe will not edit.
var errSettingsShape = errors.New("unexpected settings structure")

// readUserSettings parses the settings file. A missing file reads as empty.
func readUserSettings(p string) (*userSettings, error) {
	s := &userSettings{path: p, top: map[string]json.RawMessage{}}
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s.top); err != nil || s.top == nil {
		if err == nil {
			err = fmt.Errorf("%w: not a JSON object", errSettingsShape)
		}
		return nil, err
	}
	rawHooks, ok := s.top["hooks"]
	if !ok {
		return s, nil
	}
	if err := json.Unmarshal(rawHooks, &s.hooks); err != nil || s.hooks == nil {
		return nil, fmt.Errorf("%w: \"hooks\" is not an object", errSettingsShape)
	}
	for event, rawGroups := range s.hooks {
		groups, err := parseGroups(rawGroups)
		if err != nil {
			return nil, fmt.Errorf("%w: hooks.%s: %v", errSettingsShape, event, err)
		}
		for _, g := range groups {
			matcher := str(g["matcher"])
			entries, err := parseEntries(g["hooks"])
			if err != nil {
				return nil, fmt.Errorf("%w: hooks.%s: %v", errSettingsShape, event, err)
			}
			for _, raw := range entries {
				var h hookEntry
				if json.Unmarshal(raw, &h) != nil || !OwnedHookCommand(h.Command) {
					continue
				}
				var fields map[string]json.RawMessage
				_ = json.Unmarshal(raw, &fields)
				s.owned = append(s.owned, ownedEntry{
					Event: event, Matcher: matcher, Command: h.Command, Type: h.Type,
					Extra: len(fields) != 2,
				})
			}
		}
	}
	return s, nil
}

func parseGroups(raw json.RawMessage) ([]map[string]json.RawMessage, error) {
	var groups []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &groups); err != nil {
		return nil, errors.New("not a list of matcher groups")
	}
	return groups, nil
}

func parseEntries(raw json.RawMessage) ([]json.RawMessage, error) {
	if raw == nil {
		return nil, nil
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, errors.New("a matcher group's \"hooks\" is not a list")
	}
	return entries, nil
}

// current reports whether the owned entries are exactly the desired set for
// command: one per desired event and matcher, nothing else (D4).
func (s *userSettings) current(command string) bool {
	if len(s.owned) != len(desiredHooks) {
		return false
	}
	for _, want := range desiredHooks {
		n := 0
		for _, o := range s.owned {
			if o.Event == want.Event && o.Matcher == want.Matcher &&
				o.Command == command && o.Type == "command" && !o.Extra {
				n++
			}
		}
		if n != 1 {
			return false
		}
	}
	return true
}

// missing returns the desired events that have no owned entry with the
// right matcher, whatever its command.
func (s *userSettings) missing() []string {
	var out []string
	for _, want := range desiredHooks {
		found := false
		for _, o := range s.owned {
			if o.Event == want.Event && o.Matcher == want.Matcher {
				found = true
				break
			}
		}
		if !found {
			out = append(out, want.Event)
		}
	}
	return out
}

// withoutOwned returns the hooks object with every owned entry removed.
// Matcher groups, events, and the hooks object itself are dropped only when
// removing owned entries emptied them; anything that was already empty stays.
func (s *userSettings) withoutOwned() (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	for event, rawGroups := range s.hooks {
		groups, err := parseGroups(rawGroups)
		if err != nil {
			return nil, err
		}
		var kept []map[string]json.RawMessage
		touched := false
		for _, g := range groups {
			entries, err := parseEntries(g["hooks"])
			if err != nil {
				return nil, err
			}
			var keep []json.RawMessage
			for _, raw := range entries {
				var h hookEntry
				if json.Unmarshal(raw, &h) == nil && OwnedHookCommand(h.Command) {
					continue
				}
				keep = append(keep, raw)
			}
			if len(keep) == len(entries) {
				kept = append(kept, g)
				continue
			}
			touched = true
			if len(keep) == 0 {
				continue
			}
			ng := make(map[string]json.RawMessage, len(g))
			for k, v := range g {
				ng[k] = v
			}
			ng["hooks"] = mustMarshal(keep)
			kept = append(kept, ng)
		}
		switch {
		case !touched:
			out[event] = rawGroups
		case len(kept) > 0:
			out[event] = mustMarshal(kept)
		}
	}
	return out, nil
}

// desiredGroup is the matcher group setup appends for one spec.
func desiredGroup(spec hookSpec, command string) map[string]any {
	g := map[string]any{
		"hooks": []hookEntry{{Type: "command", Command: command}},
	}
	if spec.Matcher != "" {
		g["matcher"] = spec.Matcher
	}
	return g
}

// manualHooks is the hooks object to add by hand when svibe will not edit
// the file.
func manualHooks(command string) string {
	hooks := map[string][]map[string]any{}
	for _, spec := range desiredHooks {
		hooks[spec.Event] = append(hooks[spec.Event], desiredGroup(spec, command))
	}
	raw, _ := encodeJSON(map[string]any{"hooks": hooks})
	return strings.TrimSpace(string(raw))
}

// write replaces the file with top, whose hooks object is hooks (nil drops
// the key).
func (s *userSettings) write(hooks map[string]json.RawMessage) error {
	top := make(map[string]json.RawMessage, len(s.top)+1)
	for k, v := range s.top {
		top[k] = v
	}
	if hooks == nil {
		delete(top, "hooks")
	} else {
		top["hooks"] = mustMarshal(hooks)
	}
	raw, err := encodeJSON(top)
	if err != nil {
		return err
	}
	// Write through a symlink (a dotfiles manager's link, say) rather than
	// replacing the link with a regular file.
	target, err := followLinks(s.path)
	if err != nil {
		return err
	}
	if target == s.path {
		if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
			return err
		}
	}
	return atomicfile.Write(target, raw)
}

// maxLinks bounds a chain of symlinks, like the limit operating systems use.
const maxLinks = 40

// followLinks returns the file p refers to. Unlike filepath.EvalSymlinks it
// also resolves a link whose final target does not exist yet. The directory
// of a link's target must exist: creating it could hide that a dotfiles
// directory is not mounted or checked out.
func followLinks(p string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(p); !errors.Is(err, os.ErrNotExist) {
		return resolved, err
	}
	for i := 0; i < maxLinks; i++ {
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return p, nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return p, nil
		}
		link, err := os.Readlink(p)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(link) {
			// Not filepath.Join, which would drop ".." lexically before the
			// directories in front of it are resolved.
			dir, _ := filepath.Split(p)
			link = dir + link
		}
		dir, base := filepath.Split(link)
		if dir, err = filepath.EvalSymlinks(dir); err != nil {
			return "", fmt.Errorf("the symlink %s points into a missing or unreadable directory: %w", p, err)
		}
		p = filepath.Join(dir, base)
	}
	return "", fmt.Errorf("too many symlinks at %s", p)
}

// encodeJSON indents with two spaces and does not HTML-escape, so commands
// such as "a && b" in unrelated hooks stay as the user wrote them.
func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func mustMarshal(v any) json.RawMessage {
	raw, err := encodeJSON(v)
	if err != nil {
		panic(err) // only svibe-built values reach here
	}
	return json.RawMessage(bytes.TrimSpace(raw))
}

// refuse is the diagnostic for a settings file svibe will not edit: it names
// the problem and prints the entries to add by hand.
func refuse(d *diag.Diagnostics, p string, err error, command string) {
	d.Errorf("hostint.claude-code.settings-invalid", p,
		"cannot edit Claude Code settings (%v); the file was left unchanged. Add these "+
			"entries to its \"hooks\" object by hand, then run the command again:\n%s",
		err, manualHooks(command))
}

// executable returns the svibe path the hooks should run.
func (c ClaudeCode) executable() (string, error) {
	if c.Executable != "" {
		return c.Executable, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.Abs(exe)
}

// VerifyIntegration implements Host. Sync hard-fails for a claude-code
// project when the svibe-owned hooks are missing (D4, 13.4); an outdated
// command path is a status warning, not a sync failure.
func (c ClaudeCode) VerifyIntegration(home string) diag.Diagnostics {
	var d diag.Diagnostics
	p := UserSettingsPath(home)
	if p == "" {
		d.Errorf("hostint.no-home", "",
			"cannot determine the home directory, so the Claude Code hooks cannot be verified")
		return d
	}
	s, err := readUserSettings(p)
	if err != nil {
		d.Errorf("hostint.claude-code.settings-invalid", p,
			"cannot read Claude Code settings, so the svibe hooks cannot be verified: %v", err)
		return d
	}
	if missing := s.missing(); len(missing) > 0 {
		d.Errorf("hostint.missing", p,
			"the Claude Code integration is not installed (no svibe hook for %s); run "+
				"\"svibe admin setup claude-code\"", strings.Join(missing, ", "))
	}
	return d
}

// InstallIntegration implements Host: it writes the D4 hook entries, leaving
// the file untouched when the owned entries are already exactly current.
func (c ClaudeCode) InstallIntegration(_, home string) (string, bool, diag.Diagnostics) {
	var d diag.Diagnostics
	p := UserSettingsPath(home)
	if p == "" {
		d.Errorf("hostint.no-home", "", "cannot determine the home directory")
		return "", false, d
	}
	exe, err := c.executable()
	if err != nil {
		d.Errorf("hostint.claude-code.executable", "", "cannot determine the svibe executable path: %v", err)
		return p, false, d
	}
	command := HookCommand(exe)
	// An entry svibe cannot recognize as its own would be duplicated by
	// every later update and never removed (R-07).
	if !OwnedHookCommand(command) {
		d.Errorf("hostint.claude-code.executable", exe,
			"the svibe executable must be named svibe (or svibe.exe on Windows) for its "+
				"Claude Code hooks to be recognized; run this command from the installed svibe")
		return p, false, d
	}

	s, err := readUserSettings(p)
	if err != nil {
		refuse(&d, p, err, command)
		return p, false, d
	}
	if s.current(command) {
		return p, false, d
	}
	hooks, err := s.withoutOwned()
	if err != nil {
		refuse(&d, p, err, command)
		return p, false, d
	}
	for _, spec := range desiredHooks {
		var groups []json.RawMessage
		if raw, ok := hooks[spec.Event]; ok {
			_ = json.Unmarshal(raw, &groups)
		}
		groups = append(groups, mustMarshal(desiredGroup(spec, command)))
		hooks[spec.Event] = mustMarshal(groups)
	}
	if err := s.write(hooks); err != nil {
		d.Errorf("hostint.claude-code.write", p, "cannot write Claude Code settings: %v", err)
		return p, false, d
	}
	return p, true, d
}

// IntegrationInstalled implements Host: any svibe-owned hook is present, or
// svibe cannot locate or read the settings file to tell.
func (c ClaudeCode) IntegrationInstalled(home string) bool {
	p := UserSettingsPath(home)
	if p == "" {
		return true
	}
	s, err := readUserSettings(p)
	return err != nil || len(s.owned) > 0
}

// RemoveIntegration implements Host: it deletes exactly the svibe-owned hook
// entries and nothing else (D4, H-04). A file with none is left untouched.
func (c ClaudeCode) RemoveIntegration(home string) (string, bool, diag.Diagnostics) {
	var d diag.Diagnostics
	p := UserSettingsPath(home)
	if p == "" {
		d.Errorf("hostint.no-home", "", "cannot determine the home directory")
		return "", false, d
	}
	s, err := readUserSettings(p)
	if err != nil {
		d.Errorf("hostint.claude-code.settings-invalid", p,
			"cannot edit Claude Code settings (%v); the file was left unchanged. Remove every "+
				"hook whose command runs \"svibe hook claude-code\" by hand", err)
		return p, false, d
	}
	if len(s.owned) == 0 {
		return p, false, d
	}
	hooks, err := s.withoutOwned()
	if err != nil {
		d.Errorf("hostint.claude-code.settings-invalid", p, "cannot edit Claude Code settings: %v", err)
		return p, false, d
	}
	if len(hooks) == 0 {
		hooks = nil
	}
	if err := s.write(hooks); err != nil {
		d.Errorf("hostint.claude-code.write", p, "cannot write Claude Code settings: %v", err)
		return p, false, d
	}
	return p, true, d
}

// integrationStatus is the hook part of Status: installed means every desired
// entry is present; missing or not current is a warning (D4).
func (c ClaudeCode) integrationStatus(home string, st *Status) {
	p := UserSettingsPath(home)
	st.IntegrationPath = p
	if p == "" {
		return
	}
	s, err := readUserSettings(p)
	if err != nil {
		st.Diagnostics.Warnf("status.claude-code.hooks-unreadable", p,
			"cannot read Claude Code settings, so the svibe hooks cannot be checked: %v", err)
		return
	}
	if missing := s.missing(); len(missing) > 0 {
		st.Diagnostics.Warnf("status.claude-code.hooks-missing", p,
			"the svibe Claude Code hooks are not installed, so there are no capability "+
				"warnings and sync will fail; run \"svibe admin setup claude-code\"")
		return
	}
	st.IntegrationInstalled = true
	exe, err := c.executable()
	if err != nil || !s.current(HookCommand(exe)) {
		st.Diagnostics.Warnf("status.claude-code.hooks-stale", p,
			"the svibe Claude Code hooks are not current (another svibe path or event set); "+
				"run \"svibe admin update claude-code\"")
	}
}
