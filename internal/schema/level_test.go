package schema

import (
	"errors"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestLevelOf(t *testing.T) {
	for _, tt := range []struct{ doc, want string }{
		{"", "0.1"},
		{"0.1", "0.1"},
		{"1.0", "0.1"},
		{"1.1", "0.1"},
		{"1.01", "0.1"},
		{"0.2", "0.2"},
		{"1.2", "1.2"},
		{"2.0", "2.0"},
	} {
		doc := map[string]any{}
		if tt.doc != "" {
			doc["opstruss"] = tt.doc
		}
		if got := LevelOf(doc); got != tt.want {
			t.Errorf("opstruss: %q is level %s, want %s", tt.doc, got, tt.want)
		}
	}
}

// TestSince reads x-since in a schema of its own, since a key of the
// schemas here has one only while a level after Oldest added it.
func TestSince(t *testing.T) {
	const url = base + "since-test.json"
	schema, err := jsonschema.UnmarshalJSON(strings.NewReader(`{"properties": {
		"later": {"type": "string", "x-since": "0.2"},
		"either": {"oneOf": [{"type": "boolean", "x-since": "0.2"}, {"type": "object"}]}
	}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		level string
		doc   map[string]any
		want  string
	}{
		{"0.1", map[string]any{"later": "x"}, `later needs opstruss: "0.2" or later in this file, which says 0.1`},
		{"0.1", map[string]any{"either": true}, `either needs opstruss: "0.2" or later in this file, which says 0.1`},
		{"0.1", map[string]any{"either": map[string]any{}}, ""},
		{LevelOf(map[string]any{"opstruss": "1.1"}), map[string]any{"later": "x"}, `later needs opstruss: "0.2"`},
		{"0.2", map[string]any{"later": "x", "either": true}, ""},
		{"0.3", map[string]any{"later": "x"}, ""},
	} {
		c := jsonschema.NewCompiler()
		c.RegisterVocabulary(sinceVocabulary(tt.level))
		c.AssertVocabs()
		if err := c.AddResource(url, schema); err != nil {
			t.Fatal(err)
		}
		s, err := c.Compile(url)
		if err != nil {
			t.Fatal(err)
		}
		var probs []Problem
		var ve *jsonschema.ValidationError
		if errors.As(s.Validate(tt.doc), &ve) {
			collect(ve, &probs, tt.doc)
		}
		if tt.want == "" && len(probs) > 0 || tt.want != "" && (len(probs) != 1 || !strings.Contains(probs[0].Message, tt.want)) {
			t.Errorf("%v at %s: got %v, want %q", tt.doc, tt.level, probs, tt.want)
		}
	}
}
