package pack

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Editing the harnesses: line of a manifest (multi-host spec D1, R-10).
//
// svibe never round-trips a manifest through a YAML marshaller, which would
// drop comments and reorder keys. It edits only the harnesses: field, and
// only when that field has one of two plain shapes it can replace exactly:
//
//	harnesses: [opencode, claude-code]
//
//	harnesses:
//	  - opencode
//	  - claude-code
//
// Every other byte of the file is preserved. Any other shape, such as a
// trailing comment, a quoted key or a multi-line flow list, is reported as not
// editable, and the caller tells the human the line to write.

// HarnessesField describes the harnesses: field in a manifest's bytes.
type HarnessesField struct {
	// Present reports whether the manifest has the field.
	Present bool
	// Values are the listed names, as YAML reads them.
	Values []string
	// Editable reports whether the field can be replaced or removed exactly.
	// An absent field is always editable: the line is appended.
	Editable bool

	// start and end delimit the field's bytes, including the trailing line
	// ending, when Present and Editable.
	start, end int
	// eol is the line ending used when writing.
	eol string
}

var (
	flowValue = regexp.MustCompile(`^\[\s*(?:[A-Za-z0-9_-]+\s*(?:,\s*[A-Za-z0-9_-]+\s*)*)?\]$`)
	blockItem = regexp.MustCompile(`^(\s*)-\s+([A-Za-z0-9_-]+)\s*$`)
	flowName  = regexp.MustCompile(`[A-Za-z0-9_-]+`)
)

// FindHarnessesField locates the harnesses: field. It fails only when the
// manifest is not a YAML mapping it can read at all.
func FindHarnessesField(raw []byte) (HarnessesField, error) {
	f := HarnessesField{eol: "\n"}
	if bytes.Contains(raw, []byte("\r\n")) {
		f.eol = "\r\n"
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return f, fmt.Errorf("manifest is not valid YAML: %w", err)
	}
	if len(doc.Content) == 0 {
		f.Editable = true // empty document: append
		return f, nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return f, errors.New("manifest is not a YAML mapping")
	}

	var key, val *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "harnesses" {
			if key != nil {
				f.Present = true
				return f, nil // duplicate keys: not editable
			}
			key, val = root.Content[i], root.Content[i+1]
		}
	}
	if key == nil {
		f.Editable = true
		return f, nil
	}

	f.Present = true
	if val.Kind == yaml.SequenceNode {
		for _, item := range val.Content {
			f.Values = append(f.Values, item.Value)
		}
	}

	lines := splitLines(raw)
	k := key.Line - 1
	if key.Column != 1 || key.Style != 0 || k < 0 || k >= len(lines) {
		return f, nil
	}
	text := strings.TrimRight(string(lines[k].text), "\r")
	if !strings.HasPrefix(text, "harnesses:") {
		return f, nil
	}
	rest := strings.TrimSpace(strings.TrimPrefix(text, "harnesses:"))

	var names []string
	end := k
	switch {
	case flowValue.MatchString(rest):
		names = flowName.FindAllString(rest, -1)
	case rest == "":
		indent := ""
		for j := k + 1; j < len(lines); j++ {
			m := blockItem.FindStringSubmatch(strings.TrimRight(string(lines[j].text), "\r"))
			if m == nil || (j > k+1 && m[1] != indent) {
				break
			}
			indent = m[1]
			names = append(names, m[2])
			end = j
		}
	default:
		return f, nil
	}

	// The plain shape must account for exactly what YAML read; anything it
	// missed (a comment between items, a nested value) makes it uneditable.
	if !sameStrings(names, f.Values) {
		return f, nil
	}

	f.Editable = true
	f.start = lines[k].start
	f.end = lines[end].end
	return f, nil
}

// HarnessesLine renders the field as the single line svibe writes.
func HarnessesLine(values []string) string {
	return "harnesses: [" + strings.Join(values, ", ") + "]"
}

// WithHarnesses returns raw with the harnesses: field set to values. An empty
// values removes the field, since an empty list is invalid. The field must be
// Editable.
func (f HarnessesField) WithHarnesses(raw []byte, values []string) ([]byte, error) {
	if !f.Editable {
		return nil, errors.New("the harnesses: field cannot be edited exactly")
	}

	line := ""
	if len(values) > 0 {
		line = HarnessesLine(values) + f.eol
	}

	var out bytes.Buffer
	if f.Present {
		out.Write(raw[:f.start])
		out.WriteString(line)
		out.Write(raw[f.end:])
		return out.Bytes(), nil
	}

	out.Write(raw)
	if line == "" {
		return out.Bytes(), nil
	}
	if len(raw) > 0 && !bytes.HasSuffix(raw, []byte("\n")) {
		out.WriteString(f.eol)
	}
	out.WriteString(line)
	return out.Bytes(), nil
}

type rawLine struct {
	text       []byte // without the trailing \n
	start, end int    // end includes the trailing \n, if any
}

func splitLines(raw []byte) []rawLine {
	var out []rawLine
	start := 0
	for start < len(raw) {
		i := bytes.IndexByte(raw[start:], '\n')
		if i < 0 {
			out = append(out, rawLine{text: raw[start:], start: start, end: len(raw)})
			break
		}
		out = append(out, rawLine{text: raw[start : start+i], start: start, end: start + i + 1})
		start += i + 1
	}
	return out
}

func sameStrings(a, b []string) bool {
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
