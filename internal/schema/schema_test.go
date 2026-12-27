package schema

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		name string
		kind Kind
		doc  map[string]any
		path string
		msg  string
	}{
		{name: "minimal", kind: Project, doc: map[string]any{"name": "app"}},
		{name: "extension keys", kind: Project, doc: map[string]any{"name": "app", "x-defaults": map[string]any{"timeout": "10m"}}},
		{name: "unknown key", kind: Project, doc: map[string]any{"name": "app", "unts": map[string]any{}}, path: "unts", msg: "unknown key"},
		{name: "bad name", kind: Project, doc: map[string]any{"name": "Web"}, path: "name", msg: `"Web" is not a name`},
		{name: "command type", kind: Project,
			doc:  map[string]any{"name": "app", "units": map[string]any{"web": map[string]any{"run": int64(5)}}},
			path: "units/web/run", msg: "expected array or string"},
		{name: "enum", kind: Project,
			doc:  map[string]any{"name": "app", "stacks": map[string]any{"dev": map[string]any{"approval": "maybe"}}},
			path: "stacks/dev/approval", msg: "must be one of 'ask', 'auto'"},
		{name: "branch that matched furthest", kind: Project,
			doc:  map[string]any{"name": "app", "uses": map[string]any{"d": map[string]any{"source": "./d", "wiht": map[string]any{}}}},
			path: "uses/d/wiht", msg: "unknown key"},
		{name: "step keeps to its keys", kind: Project,
			doc:  map[string]any{"name": "app", "tasks": map[string]any{"t": map[string]any{"steps": []any{map[string]any{"log": map[string]any{"msg": "hi"}}}}}},
			path: "tasks/t/steps/0/log", msg: "unknown key"},
		{name: "include file keeps to its keys", kind: Include, doc: map[string]any{"name": "app"}, path: "name", msg: "unknown key"},
		{name: "plugin needs a name", kind: Plugin, doc: map[string]any{}, msg: `missing key "name"`},
		{name: "plugin asks with pass", kind: Plugin, doc: map[string]any{"opstruss": "0.2", "name": "p", "pass": []any{"HOME"}}},
		{name: "plugin asks with pass at 0.1", kind: Plugin, doc: map[string]any{"name": "p", "pass": []any{"HOME"}}, path: "pass", msg: `needs opstruss: "0.2"`},
		{name: "secret env is a map", kind: Project, doc: map[string]any{"name": "app", "secrets": map[string]any{"s": map[string]any{"env": "TOKEN"}}},
			path: "secrets/s/env", msg: "expected object, got string"},
		{name: "outputs tool", kind: Plugin, doc: map[string]any{"name": "p", "outputs": "tool"}},
		{name: "catalog shares paths", kind: Catalog, doc: map[string]any{"shared": []any{"lib"}, "x-site": map[string]any{}}},
		{name: "catalog keeps to its keys", kind: Catalog, doc: map[string]any{"plugins": []any{"a"}}, path: "plugins", msg: "unknown key"},
		{name: "catalog shares each path once", kind: Catalog, doc: map[string]any{"shared": []any{"lib", "lib"}}, path: "shared", msg: "equal"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			probs, err := Validate(tt.kind, tt.doc)
			if err != nil {
				t.Fatal(err)
			}
			if tt.msg == "" {
				if len(probs) > 0 {
					t.Fatalf("unexpected problems: %v", probs)
				}
				return
			}
			found := slices.ContainsFunc(probs, func(p Problem) bool {
				return strings.Join(p.Path, "/") == tt.path && strings.Contains(p.Message, tt.msg)
			})
			if !found {
				t.Fatalf("want %q at %q, got %v", tt.msg, tt.path, probs)
			}
		})
	}
}

// TestNameAtKey: a key that is not a name is wrong at the key, also when
// the map is validated before its neighbours, which jsonschema lets write
// over the path that it keeps of the error.
func TestNameAtKey(t *testing.T) {
	doc := map[string]any{"name": "shop", "units": map[string]any{"Café": map[string]any{"run": []any{"echo", "hi"}}},
		"tasks": map[string]any{"x": map[string]any{"run": []any{"true"}}}}
	for range 50 {
		probs, err := Validate(Project, doc)
		if err != nil || len(probs) != 1 || !slices.Equal(probs[0].Path, []string{"units", "Café"}) ||
			!strings.HasPrefix(probs[0].Message, `"Café" is not a name`) {
			t.Fatalf("got %+v, %v", probs, err)
		}
	}
}

// TestDefaults checks that the default of each key is the one that its
// description names, as "<value> by default", so the two never part.
func TestDefaults(t *testing.T) {
	for _, k := range []Kind{Project, Plugin, Catalog} {
		raw, err := Raw(k)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		var walk func(path string, n map[string]any)
		walk = func(path string, n map[string]any) {
			if d, ok := n["default"]; ok {
				desc, _ := n["description"].(string)
				if want := fmt.Sprint(d) + " by default"; !strings.Contains(desc, want) {
					t.Errorf("%s %s: the description does not say %q", k, path, want)
				}
			}
			for key, v := range n {
				switch v := v.(type) {
				case map[string]any:
					if key == "properties" || key == "patternProperties" || key == "$defs" {
						for name, sub := range v {
							if sub, ok := sub.(map[string]any); ok {
								walk(path+"/"+name, sub)
							}
						}
					} else if key != "default" && key != "const" {
						walk(path+"/"+key, v)
					}
				case []any:
					for i, sub := range v {
						if sub, ok := sub.(map[string]any); ok {
							walk(fmt.Sprintf("%s/%s/%d", path, key, i), sub)
						}
					}
				}
			}
		}
		walk("", doc)
	}
}
