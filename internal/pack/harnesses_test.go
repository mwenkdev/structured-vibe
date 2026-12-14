package pack

import (
	"reflect"
	"testing"

	"github.com/mwenkdev/structured-vibe/internal/diag"
	"github.com/mwenkdev/structured-vibe/internal/scope"
)

const baseManifest = "name: proj\nversion: 0.1.0\n"

func codes(d diag.Diagnostics) []string {
	var out []string
	for _, x := range d {
		out = append(out, x.Code)
	}
	return out
}

func TestHarnessesValidInProjectPack(t *testing.T) {
	for _, line := range []string{
		"harnesses: [opencode, claude-code]\n",
		"harnesses:\n  - opencode\n  - claude-code\n",
	} {
		root := build(t, baseManifest+line, nil)
		p, d := Load(root, scope.Project)
		if d.HasErrors() {
			t.Fatalf("%q: unexpected errors: %+v", line, d.Errors())
		}
		if !p.Manifest.HarnessesDeclared() {
			t.Errorf("%q: field not reported as declared", line)
		}
		if want := []string{"opencode", "claude-code"}; !reflect.DeepEqual(p.Manifest.Harnesses, want) {
			t.Errorf("%q: harnesses = %v, want %v", line, p.Manifest.Harnesses, want)
		}
	}
}

func TestHarnessesAbsentIsNotDeclared(t *testing.T) {
	p, d := Load(build(t, baseManifest, nil), scope.Project)
	if d.HasErrors() {
		t.Fatal(d.Errors())
	}
	if p.Manifest.HarnessesDeclared() || p.Manifest.Harnesses != nil {
		t.Errorf("absent field reported as %v / %v", p.Manifest.HarnessesDeclared(), p.Manifest.Harnesses)
	}
}

func TestEmptyHarnessListIsExplicitlyDeclared(t *testing.T) {
	p, d := Load(build(t, baseManifest+"harnesses: []\n", nil), scope.Project)
	if d.HasErrors() || !p.Manifest.HarnessesDeclared() || len(p.Manifest.Harnesses) != 0 {
		t.Fatalf("pack = %+v, diagnostics = %v", p, d)
	}
}

func TestHarnessesValidation(t *testing.T) {
	tests := []struct {
		name  string
		line  string
		scope scope.Scope
		want  string
	}{
		{"core pack", "harnesses: [opencode]\n", scope.Core, "pack.harnesses.scope"},
		{"user pack", "harnesses: [opencode]\n", scope.User, "pack.harnesses.scope"},
		{"empty list in user pack", "harnesses: []\n", scope.User, "pack.harnesses.scope"},
		{"null value", "harnesses:\n", scope.Project, "pack.harnesses.empty"},
		{"duplicate", "harnesses: [opencode, opencode]\n", scope.Project, "pack.harnesses.duplicate"},
		{"unknown", "harnesses: [opencode, codex]\n", scope.Project, "pack.harnesses.unknown"},
		{"scalar not list", "harnesses: opencode\n", scope.Project, "pack.harnesses.invalid"},
		{"nested entry", "harnesses: [[opencode]]\n", scope.Project, "pack.harnesses.invalid"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, d := Load(build(t, baseManifest+tc.line, nil), tc.scope)
			if p != nil {
				t.Errorf("pack loaded despite invalid harnesses")
			}
			found := false
			for _, c := range codes(d.Errors()) {
				if c == tc.want {
					found = true
				}
			}
			if !found {
				t.Errorf("want %s, got %v", tc.want, codes(d.Errors()))
			}
		})
	}
}
