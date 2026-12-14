// Package claudefake is a test double for the claude CLI's plugin commands.
//
// It reproduces the behavior probed on Claude Code 2.1.318 (multi-host spec
// E9, E11, and the sv-bj8.9 probe): "marketplace add --scope local" and
// "install --scope local" write the project's .claude/settings.local.json and
// are idempotent; "uninstall --scope local" and "marketplace remove" (no
// scope) undo them and fail when there is nothing to undo; marketplace names
// are machine-global. It is for tests only.
package claudefake

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	gosync "sync"
)

// Claude is a fake claude CLI shared by every project on a fake machine.
type Claude struct {
	mu gosync.Mutex
	// Missing makes every invocation fail as if claude were not on PATH.
	Missing bool
	// Fail makes invocations whose joined arguments contain this text fail.
	Fail string
	// Calls records every invocation as "<dir>: <args...>".
	Calls []string
	// Global is the machine-global marketplace list: name -> directory.
	Global map[string]string
	// Installed holds install records separately from project settings.
	Installed map[string]map[string]bool // project directory -> plugin ID
}

// New returns a fake with an empty machine.
func New() *Claude {
	return &Claude{Global: map[string]string{}, Installed: map[string]map[string]bool{}}
}

// Run implements hostint.ClaudeRunner.
func (c *Claude) Run(dir string, args ...string) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Calls = append(c.Calls, dir+": "+strings.Join(args, " "))
	if c.Missing {
		return nil, &exec.Error{Name: "claude", Err: exec.ErrNotFound}
	}
	if c.Fail != "" && strings.Contains(strings.Join(args, " "), c.Fail) {
		return []byte("✘ injected failure"), errors.New("exit status 1")
	}
	if match(args, "plugin", "list", "--json") {
		plugins := []map[string]string{}
		for id := range c.Installed[dir] {
			plugins = append(plugins, map[string]string{"id": id, "scope": "local", "projectPath": dir})
		}
		return json.Marshal(plugins)
	}

	settings, err := readSettings(dir)
	if err != nil {
		return nil, err
	}
	known := settings.object("extraKnownMarketplaces")
	enabled := settings.object("enabledPlugins")

	switch {
	case match(args, "plugin", "marketplace", "add", "*", "--scope", "local"):
		mdir := args[3]
		raw, err := os.ReadFile(filepath.Join(mdir, ".claude-plugin", "marketplace.json"))
		if err != nil {
			return []byte("✘ no marketplace.json"), errors.New("exit status 1")
		}
		var m struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		c.Global[m.Name] = mdir // repoints an existing name (E9)
		known[m.Name] = map[string]any{"source": map[string]any{"source": "directory", "path": mdir}}
	case match(args, "plugin", "install", "*", "--scope", "local"):
		name := strings.TrimPrefix(args[2], "svibe@")
		if _, ok := c.Global[name]; !ok {
			return []byte("✘ marketplace not found"), errors.New("exit status 1")
		}
		enabled[args[2]] = true
		if c.Installed[dir] == nil {
			c.Installed[dir] = map[string]bool{}
		}
		c.Installed[dir][args[2]] = true
	case match(args, "plugin", "uninstall", "*", "--scope", "local"):
		if _, ok := enabled[args[2]]; !ok {
			return []byte("✘ not found in installed plugins"), errors.New("exit status 1")
		}
		delete(enabled, args[2])
		delete(c.Installed[dir], args[2])
	case match(args, "plugin", "marketplace", "remove", "*"):
		_, global := c.Global[args[3]]
		_, local := known[args[3]]
		if !global && !local {
			return []byte("✘ Marketplace not found"), errors.New("exit status 1")
		}
		delete(c.Global, args[3])
		delete(known, args[3])
		for _, plugins := range c.Installed {
			delete(plugins, "svibe@"+args[3])
		}
	default:
		return nil, fmt.Errorf("claudefake: unsupported invocation %v", args)
	}
	return []byte("✔ ok"), settings.write(dir)
}

func match(args []string, pattern ...string) bool {
	if len(args) != len(pattern) {
		return false
	}
	for i, p := range pattern {
		if p != "*" && p != args[i] {
			return false
		}
	}
	return true
}

type settingsFile map[string]any

func settingsPath(dir string) string {
	return filepath.Join(dir, ".claude", "settings.local.json")
}

func readSettings(dir string) (settingsFile, error) {
	s := settingsFile{}
	raw, err := os.ReadFile(settingsPath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return s, nil
}

func (s settingsFile) object(key string) map[string]any {
	m, ok := s[key].(map[string]any)
	if !ok {
		m = map[string]any{}
		s[key] = m
	}
	return m
}

func (s settingsFile) write(dir string) error {
	if err := os.MkdirAll(filepath.Dir(settingsPath(dir)), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(settingsPath(dir), append(raw, '\n'), 0o644)
}
