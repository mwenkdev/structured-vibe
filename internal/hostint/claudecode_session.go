package hostint

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mwenkdev/structured-vibe/internal/atomicfile"
)

// Per-session hook state (multi-host spec D6). Each hook invocation is a
// separate process, so the model and dedupe state the OpenCode plugin keeps
// in memory lives in a small file per session:
//
//	<os user cache dir>/svibe/claude-code/sessions/<hex sha256(session_id)>.json
//
// It is cache, not authoritative state (architecture 2.4): deleting it at any
// time is safe, and the only effect is a possibly repeated warning.

// SessionTTL is how long an untouched session file survives pruning.
const SessionTTL = 7 * 24 * time.Hour

// SessionState is what one session remembers between hook invocations.
type SessionState struct {
	// Model is the session's current model, from SessionStart or
	// PostModelSwitch.
	Model string `json:"model,omitempty"`
	// Handled lists the (skill, model) combinations already advised on,
	// warning or not (D5.6).
	Handled []SkillModel `json:"handled,omitempty"`
}

// SkillModel is one dedupe key.
type SkillModel struct {
	Skill string `json:"skill"`
	Model string `json:"model"`
}

// Has reports whether k was already handled.
func (s SessionState) Has(k SkillModel) bool {
	for _, h := range s.Handled {
		if h == k {
			return true
		}
	}
	return false
}

// SessionStore reads and writes session state files in Dir.
type SessionStore struct {
	Dir string
	// Now returns the current time; nil uses time.Now. Tests set it to age
	// files without sleeping.
	Now func() time.Time
}

// DefaultSessionDir is the session directory under the OS user cache
// directory.
func DefaultSessionDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "svibe", "claude-code", "sessions"), nil
}

// sessionFile names a session's state file. The name is the hex SHA-256 of
// the host-supplied session ID, so no session ID can name a path outside the
// directory (R-08).
func sessionFile(sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return hex.EncodeToString(sum[:]) + ".json"
}

func (s SessionStore) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Load returns a session's state. A missing, unreadable, or corrupt file
// reads as empty.
func (s SessionStore) Load(sessionID string) SessionState {
	var st SessionState
	raw, err := os.ReadFile(filepath.Join(s.Dir, sessionFile(sessionID)))
	if err != nil {
		return SessionState{}
	}
	if json.Unmarshal(raw, &st) != nil {
		return SessionState{}
	}
	return st
}

// Save writes a session's state through a temporary file and rename, then
// prunes session files older than SessionTTL.
func (s SessionStore) Save(sessionID string, st SessionState) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := atomicfile.Write(filepath.Join(s.Dir, sessionFile(sessionID)), raw); err != nil {
		return err
	}
	s.prune()
	return nil
}

// prune removes session files, and temporary files a crashed write left
// behind, that are older than SessionTTL. It is best-effort.
func (s SessionStore) prune() {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return
	}
	cutoff := s.now().Add(-SessionTTL)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !ownedSessionFile(name) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(s.Dir, name))
	}
}

// ownedSessionFile reports whether name is a session file or an
// atomicfile temporary of one, so pruning never touches anything else.
func ownedSessionFile(name string) bool {
	if strings.HasPrefix(name, ".") {
		name, _, _ = strings.Cut(name[1:], ".tmp-")
	}
	base, ok := strings.CutSuffix(name, ".json")
	if !ok || len(base) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(base)
	return err == nil
}
