package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/hostint"
	"github.com/mwenkdev/structured-vibe/internal/pack"
)

// harnessFlag collects a repeatable --add-harness or --remove-harness.
type harnessFlag []string

func (f *harnessFlag) String() string { return strings.Join(*f, ",") }

func (f *harnessFlag) Set(v string) error {
	*f = append(*f, v)
	return nil
}

// checkHarnessFlags validates the init flags (D1): every name must be a
// valid harness, and no name may be both added and removed.
func checkHarnessFlags(adds, removes []string) error {
	for _, n := range append(append([]string(nil), adds...), removes...) {
		if !contains(pack.KnownHarnesses, n) {
			return fmt.Errorf("unknown harness %q; valid harnesses: %s",
				n, strings.Join(pack.KnownHarnesses, ", "))
		}
	}
	for _, n := range adds {
		if contains(removes, n) {
			return fmt.Errorf("harness %q is named in both --add-harness and --remove-harness", n)
		}
	}
	return nil
}

// detectionOrder is the no-flag detection order: the executable to look for
// and the harness it implies (D1).
var detectionOrder = []struct{ executable, harness string }{
	{"opencode", hostint.OpenCodeName},
	{"claude", "claude-code"},
}

func (e *Env) lookPath(file string) (string, error) {
	if e.LookPath != nil {
		return e.LookPath(file)
	}
	return exec.LookPath(file)
}

// manageHarnesses brings the manifest's harnesses: line up to date and
// returns the declared harnesses (D1, H-06).
//
//  1. Legacy migration: with no line and legacy OpenCode evidence, the line
//     becomes [opencode] before any flag applies.
//  2. Flags: --add-harness and --remove-harness edit the list, starting from
//     an empty list when there is no line. Removing the last entry removes
//     the line, because an empty list is invalid.
//  3. No flags and still no line: detect opencode, then claude, on PATH, or
//     warn that none was found.
//
// Only the harnesses: line is ever edited (R-10). Host-side deactivation of
// a removed harness belongs to the host (sv-bj8.6, sv-bj8.9).
func manageHarnesses(e *Env, root, manifestPath string, adds, removes []string,
	res *initResult) ([]string, diag.Diagnostics) {
	var d diag.Diagnostics

	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		d.Errorf("init.manifest", manifestPath, "cannot read manifest: %v", err)
		return nil, d
	}
	field, err := pack.FindHarnessesField(raw)
	if err != nil {
		d.Errorf("init.manifest", manifestPath,
			"cannot read the project manifest to manage harnesses: %v", err)
		return nil, d
	}

	values := append([]string(nil), field.Values...)
	present := field.Present

	if !present && hostint.HasLegacyEvidence(root) {
		values, present = []string{hostint.OpenCodeName}, true
		res.Migrated = true
	}

	switch {
	case len(adds) > 0 || len(removes) > 0:
		for _, n := range adds {
			if !contains(values, n) {
				values = append(values, n)
			}
		}
		var kept []string
		for _, n := range values {
			if !contains(removes, n) {
				kept = append(kept, n)
			}
		}
		values = kept
		present = len(values) > 0
	case !present:
		for _, c := range detectionOrder {
			if _, err := e.lookPath(c.executable); err == nil {
				values, present = []string{c.harness}, true
				break
			}
		}
		if !present {
			d.Warnf("harness.none-detected", root,
				"no supported harness found on PATH (looked for opencode, then claude); "+
					"re-run with \"svibe init --add-harness <name>\"")
		}
	}

	if res.Migrated && !contains(values, hostint.OpenCodeName) {
		// The migrated entry was removed again in the same run.
		res.Migrated = false
	}

	if present == field.Present && sameList(values, field.Values) {
		return values, d
	}

	if !field.Editable {
		want := "remove the harnesses: line"
		if len(values) > 0 {
			want = fmt.Sprintf("set it to %q", pack.HarnessesLine(values))
		}
		d.Errorf("init.harnesses.uneditable", manifestPath,
			"the harnesses: field is not a single-line list or a plain block list, so svibe "+
				"will not rewrite it; edit the manifest by hand and %s", want)
		res.Migrated = false
		return field.Values, d
	}

	updated, err := field.WithHarnesses(raw, values)
	if err == nil {
		err = writeFileAtomic(manifestPath, updated)
	}
	if err != nil {
		d.Errorf("init.manifest", manifestPath, "cannot update the harnesses: line: %v", err)
		res.Migrated = false
		return field.Values, d
	}
	res.HarnessesChanged = true
	return values, d
}

// writeFileAtomic replaces path through a temporary file and rename, keeping
// the existing file mode.
func writeFileAtomic(path string, data []byte) error {
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, mode); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func sameList(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
