package pack

import (
	"reflect"
	"testing"
)

// TestWithHarnessesPreservesEveryOtherByte uses golden inputs with comments,
// odd key order, CRLF line endings and both list shapes.
func TestWithHarnessesPreservesEveryOtherByte(t *testing.T) {
	tests := []struct {
		name   string
		in     string
		values []string
		want   string
	}{
		{
			name: "append to a commented manifest with odd key order",
			in: "# project pack\nversion: 0.1.0   # bumped by hand\n\n" +
				"description: \"quoted: value\"\nname: proj\n# trailing comment\n",
			values: []string{"opencode"},
			want: "# project pack\nversion: 0.1.0   # bumped by hand\n\n" +
				"description: \"quoted: value\"\nname: proj\n# trailing comment\n" +
				"harnesses: [opencode]\n",
		},
		{
			name:   "append when the file lacks a trailing newline",
			in:     "name: proj\nversion: 0.1.0",
			values: []string{"claude-code"},
			want:   "name: proj\nversion: 0.1.0\nharnesses: [claude-code]\n",
		},
		{
			name:   "replace a flow list in the middle of the file",
			in:     "name: proj\n# hosts\nharnesses: [opencode]\nversion: 0.1.0 # v\n",
			values: []string{"opencode", "claude-code"},
			want:   "name: proj\n# hosts\nharnesses: [opencode, claude-code]\nversion: 0.1.0 # v\n",
		},
		{
			name:   "replace an indented block list",
			in:     "name: proj\nharnesses:\n  - opencode\n  - claude-code\nversion: 0.1.0\n",
			values: []string{"claude-code"},
			want:   "name: proj\nharnesses: [claude-code]\nversion: 0.1.0\n",
		},
		{
			name:   "replace a zero-indent block list",
			in:     "name: proj\nharnesses:\n- opencode\nversion: 0.1.0\n",
			values: []string{"opencode", "claude-code"},
			want:   "name: proj\nharnesses: [opencode, claude-code]\nversion: 0.1.0\n",
		},
		{
			name:   "record explicit off when the list becomes empty",
			in:     "name: proj\nharnesses: [opencode]\nversion: 0.1.0\n",
			values: nil,
			want:   "name: proj\nharnesses: []\nversion: 0.1.0\n",
		},
		{
			name:   "insert before the explicit document end",
			in:     "---\r\nname: proj\r\nversion: 0.1.0\r\n... # end\r\n# trailing comment\r\n",
			values: []string{"claude-code"},
			want:   "---\r\nname: proj\r\nversion: 0.1.0\r\nharnesses: [claude-code]\r\n... # end\r\n# trailing comment\r\n",
		},
		{
			name:   "keep CRLF line endings",
			in:     "name: proj\r\nharnesses: [opencode]\r\nversion: 0.1.0\r\n",
			values: []string{"opencode", "claude-code"},
			want:   "name: proj\r\nharnesses: [opencode, claude-code]\r\nversion: 0.1.0\r\n",
		},
		{
			name:   "replace a null value",
			in:     "name: proj\nharnesses:\nversion: 0.1.0\n",
			values: []string{"opencode"},
			want:   "name: proj\nharnesses: [opencode]\nversion: 0.1.0\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, err := FindHarnessesField([]byte(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			if !f.Editable {
				t.Fatalf("field reported not editable: %+v", f)
			}
			got, err := f.WithHarnesses([]byte(tc.in), tc.values)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("got:\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}

func TestFindHarnessesFieldReadsValues(t *testing.T) {
	for in, want := range map[string][]string{
		"name: p\n": nil,
		"name: p\nharnesses: [opencode, claude-code]\n": {"opencode", "claude-code"},
		"name: p\nharnesses:\n  - claude-code\n":        {"claude-code"},
	} {
		f, err := FindHarnessesField([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(f.Values, want) {
			t.Errorf("%q: values = %v, want %v", in, f.Values, want)
		}
	}
}

// TestUneditableShapesAreRefused: anything init cannot replace exactly is
// reported rather than rewritten.
func TestUneditableShapesAreRefused(t *testing.T) {
	for _, in := range []string{
		"name: p\nharnesses: [opencode] # pinned\n",
		"name: p\nharnesses: [opencode,\n  claude-code]\n",
		"name: p\nharnesses:\n  - opencode\n  # comment\n  - claude-code\n",
		"name: p\n\"harnesses\": [opencode]\n",
		"name: p\nharnesses: opencode\n",
		"name: p\nharnesses: ['opencode']\n",
	} {
		f, err := FindHarnessesField([]byte(in))
		if err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		if !f.Present || f.Editable {
			t.Errorf("%q: want present and not editable, got %+v", in, f)
		}
		if _, err := f.WithHarnesses([]byte(in), []string{"opencode"}); err == nil {
			t.Errorf("%q: WithHarnesses must refuse", in)
		}
	}
}

func TestFindHarnessesFieldRejectsNonMapping(t *testing.T) {
	for _, in := range []string{"- a\n- b\n", "name: [unclosed\n"} {
		if _, err := FindHarnessesField([]byte(in)); err == nil {
			t.Errorf("%q: want an error", in)
		}
	}
}

func TestWithHarnessesRefusesToAppendToFlowMapping(t *testing.T) {
	raw := []byte("{name: proj, version: 0.1.0}\n")
	f, err := FindHarnessesField(raw)
	if err != nil || f.Present || f.Editable {
		t.Fatalf("field = %+v, err = %v", f, err)
	}
	if _, err := f.WithHarnesses(raw, []string{"claude-code"}); err == nil {
		t.Fatal("cannot append a block key to a flow mapping")
	}
}
