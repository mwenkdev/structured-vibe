package hostint

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mwenkdev/structured-vibe/internal/atomicfile"
	"github.com/mwenkdev/structured-vibe/internal/lock"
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

// sessionLockName is the lock file Update takes. All sessions share it: it is
// held only for a small read and write, and one file leaves nothing to prune.
const sessionLockName = ".svibe-sessions.lock"

// SessionLockWait bounds how long Update waits for that lock.
var SessionLockWait = 500 * time.Millisecond

// sessionLockPoll is how often Update retries while waiting.
const sessionLockPoll = 2 * time.Millisecond

// Update applies change to a session's current state and saves the result.
// Hook processes overlap when the model loads several skills in one turn, so
// the state is re-read under a lock rather than carried over from an earlier
// Load. change returns false to leave the state as it is.
//
// When the lock cannot be taken in time, or at all, Update goes ahead without
// it: the state is a cache, and a hook must not hold up the session. At worst
// a concurrent change is lost and a warning repeats (D6).
func (s SessionStore) Update(sessionID string, change func(*SessionState) bool) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	lk := s.lock()
	defer func() { _ = lk.Release() }()

	st := s.Load(sessionID)
	if !change(&st) {
		return nil
	}
	return s.Save(sessionID, st)
}

// lock takes the store's lock, or returns nil when it stays held for
// SessionLockWait or locking does not work here.
func (s SessionStore) lock() *lock.Lock {
	deadline := time.Now().Add(SessionLockWait)
	for {
		lk, err := lock.Acquire(filepath.Join(s.Dir, sessionLockName))
		if err == nil {
			return lk
		}
		if !errors.Is(err, lock.ErrHeld) || !time.Now().Before(deadline) {
			return nil
		}
		time.Sleep(sessionLockPoll)
	}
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
