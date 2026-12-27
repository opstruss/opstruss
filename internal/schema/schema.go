// Package schema holds the JSON Schemas of the files OpsTruss reads, the
// source of truth for their keys, and validates documents against them.
package schema

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
)

//go:embed *.json
var files embed.FS

// Kind names a document that has a schema.
type Kind string

const (
	Project Kind = "project.json"
	Include Kind = "project.json#/$defs/includeFile"
	Plugin  Kind = "plugin.json"
	Catalog Kind = "catalog.json"
	Lock    Kind = "lock.json"
	Record  Kind = "record.json"
	Meta    Kind = "meta.json"
	Run     Kind = "run.json"
	Event   Kind = "event.json"
	Daemon  Kind = "daemon.json"
	// BackendFile is .opstruss/state/<scope>/backend.json.
	BackendFile Kind = "backend.json"

	// The params and results of the socket of a daemon.
	APIInitialize Kind = "api.json#/$defs/initialize"
	APIRequest    Kind = "api.json#/$defs/request"
	APIResult     Kind = "api.json#/$defs/result"
	APIQuestion   Kind = "api.json#/$defs/question"
	APIApproval   Kind = "api.json#/$defs/approval"
	APIAsk        Kind = "api.json#/$defs/ask"
	APIAnswer     Kind = "api.json#/$defs/answer"
	APIEvent      Kind = "api.json#/$defs/event"
)

const base = "https://schema.opstruss.invalid/"

// Problem is one place where a document does not match its schema.
type Problem struct {
	Path    []string
	Message string
	// Known are the keys that the schema knows where a key is unknown, or
	// the strings of an enum or a oneOf that a value is not one of, for a
	// hint.
	Known []string
	// Since is the level that a key needs, when that of its file is older.
	Since string
}

// mu guards the compilers, which known reads again by location.
var mu sync.Mutex

// compile compiles every schema for files of level, whose x-since keys
// newer than it fail.
func compile(level string) (map[Kind]*jsonschema.Schema, *jsonschema.Compiler, error) {
	mu.Lock()
	defer mu.Unlock()
	c := jsonschema.NewCompiler()
	c.RegisterVocabulary(sinceVocabulary(level))
	c.AssertVocabs()
	entries, err := files.ReadDir(".")
	if err != nil {
		return nil, nil, err
	}
	for _, e := range entries {
		data, err := files.ReadFile(e.Name())
		if err != nil {
			return nil, nil, err
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		if err := c.AddResource(base+e.Name(), doc); err != nil {
			return nil, nil, err
		}
	}
	out := map[Kind]*jsonschema.Schema{}
	for _, k := range []Kind{Project, Include, Plugin, Catalog, Lock, Record, Meta, Run, Event, Daemon, BackendFile,
		APIInitialize, APIRequest, APIResult, APIQuestion, APIApproval, APIAsk, APIAnswer, APIEvent} {
		s, err := c.Compile(base + string(k))
		if err != nil {
			return nil, nil, err
		}
		out[k] = s
	}
	return out, c, nil
}

// Validate checks doc, a decoded YAML or JSON document, against the schema
// of k, for a file at the level that its opstruss: says.
func Validate(k Kind, doc any) ([]Problem, error) { return ValidateAt(k, doc, LevelOf(doc)) }

// ValidateAt checks doc against the schema of k for a file of level, as an
// include file, which has the level of its root.
func ValidateAt(k Kind, doc any, level string) ([]Problem, error) {
	if !levelled[k] {
		level = Newest
	}
	schemas, _, err := compiledAt(level)
	if err != nil {
		return nil, err
	}
	err = schemas[k].Validate(doc)
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return nil, err
	}
	var out []Problem
	collect(ve, &out, doc)
	slices.SortStableFunc(out, func(a, b Problem) int {
		return strings.Compare(strings.Join(a.Path, "\x00"), strings.Join(b.Path, "\x00"))
	})
	return slices.CompactFunc(out, func(a, b Problem) bool {
		return slices.Equal(a.Path, b.Path) && a.Message == b.Message
	}), nil
}

// Raw returns the JSON Schema of k as written; k names a whole file.
func Raw(k Kind) ([]byte, error) { return files.ReadFile(string(k)) }

var printer = message.NewPrinter(language.English)

// collect reports the errors that say what is wrong: leaves, and for a
// oneOf the branch that matched the document furthest.
func collect(e *jsonschema.ValidationError, out *[]Problem, doc any) {
	if len(e.Causes) == 0 {
		*out = append(*out, leaf(e)...)
		return
	}
	switch k := e.ErrorKind.(type) {
	case *kind.PropertyNames:
		// A name that the schema of names refuses is wrong at its key,
		// where the file writes it, not at the map.
		at := holder(doc, e.InstanceLocation, k.Property)
		var names []Problem
		for _, c := range e.Causes {
			collect(c, &names, doc)
		}
		for _, p := range names {
			p.Path = append(slices.Clone(at), k.Property)
			*out = append(*out, p)
		}
		return
	case *kind.OneOf, *kind.AnyOf:
		// Branches whose type does not match say nothing about the value;
		// of the others, the one that matched furthest explains it.
		var best *jsonschema.ValidationError
		depth := -1
		for _, c := range e.Causes {
			if mismatch(c, e.InstanceLocation) {
				continue
			}
			if d := deepest(c); d > depth {
				best, depth = c, d
			}
		}
		if best != nil {
			collect(best, out, doc)
			return
		}
		msg, values := alternatives(e)
		*out = append(*out, Problem{Path: e.InstanceLocation, Message: "expected " + msg, Known: values})
		return
	}
	for _, c := range e.Causes {
		collect(c, out, doc)
	}
}

// holder is the path of the object of doc that holds key, at the depth of
// loc: loc when that object holds it. jsonschema keeps loc of an error of
// propertyNames as a slice that the paths it validates later write over,
// so its depth is all that loc surely says.
func holder(doc any, loc []string, key string) []string {
	var found [][]string
	var walk func(v any, path []string)
	walk = func(v any, path []string) {
		if len(path) == len(loc) {
			if m, ok := v.(map[string]any); ok {
				if _, has := m[key]; has {
					found = append(found, path)
				}
			}
			return
		}
		switch x := v.(type) {
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(x)) {
				walk(x[k], slices.Concat(path, []string{k}))
			}
		case []any:
			for i, it := range x {
				walk(it, slices.Concat(path, []string{strconv.Itoa(i)}))
			}
		}
	}
	walk(doc, nil)
	for _, f := range found {
		if slices.Equal(f, loc) {
			return f
		}
	}
	if len(found) > 0 {
		return found[0]
	}
	return loc
}

// mismatch reports a branch that failed only on the type or constant of the
// value at loc.
func mismatch(e *jsonschema.ValidationError, loc []string) bool {
	if len(e.Causes) == 0 {
		switch e.ErrorKind.(type) {
		case *kind.Type, *kind.Const, *kind.Enum:
			return slices.Equal(e.InstanceLocation, loc)
		}
		return false
	}
	for _, c := range e.Causes {
		if !mismatch(c, loc) {
			return false
		}
	}
	return true
}

func deepest(e *jsonschema.ValidationError) int {
	d := len(e.InstanceLocation)
	for _, c := range e.Causes {
		d = max(d, deepest(c))
	}
	return d
}

// alternatives names what a oneOf accepts, from the type and const errors
// of its branches, and the strings among them, which a typo is near.
func alternatives(e *jsonschema.ValidationError) (string, []string) {
	var want, values []string
	value := func(w any) {
		want = append(want, fmt.Sprintf("%v", w))
		if s, ok := w.(string); ok {
			values = append(values, s)
		}
	}
	var walk func(*jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		switch k := e.ErrorKind.(type) {
		case *kind.Type:
			want = append(want, k.Want...)
		case *kind.Const:
			value(k.Want)
		case *kind.Enum:
			for _, w := range k.Want {
				value(w)
			}
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(e)
	slices.Sort(want)
	want = slices.Compact(want)
	slices.Sort(values)
	values = slices.Compact(values)
	if len(want) == 0 {
		return "a different value", values
	}
	return strings.Join(want, " or "), values
}

const (
	namePattern     = "^[a-z][a-z0-9_-]{0,62}$"
	durationPattern = `^([0-9]+(\.[0-9]+)?(ms|s|m|h))+$`
)

// known returns the keys of the properties of the schema at url, which
// the compiler has compiled already.
func known(url string) []string {
	_, c, err := compiledAt(Newest)
	if err != nil {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	s, err := c.Compile(url)
	if err != nil {
		return nil
	}
	return slices.Sorted(maps.Keys(s.Properties))
}

func leaf(e *jsonschema.ValidationError) []Problem {
	at := e.InstanceLocation
	switch k := e.ErrorKind.(type) {
	case *kind.AdditionalProperties:
		var out []Problem
		for _, p := range k.Properties {
			out = append(out, Problem{Path: append(slices.Clone(at), p), Message: "unknown key", Known: known(e.SchemaURL)})
		}
		return out
	case *kind.Enum:
		var want []string
		for _, w := range k.Want {
			if s, ok := w.(string); ok {
				want = append(want, s)
			}
		}
		return []Problem{{Path: at, Message: e.ErrorKind.LocalizedString(printer), Known: want}}
	case *kind.Required:
		var out []Problem
		for _, m := range k.Missing {
			out = append(out, Problem{Path: at, Message: fmt.Sprintf("missing key %q", m)})
		}
		return out
	case *kind.Type:
		return []Problem{{Path: at, Message: fmt.Sprintf("expected %s, got %s", strings.Join(k.Want, " or "), k.Got)}}
	case *kind.Pattern:
		switch k.Want {
		case namePattern:
			return []Problem{{Path: at, Message: fmt.Sprintf("%q is not a name: lowercase letters, digits, - and _, starting with a letter, at most 63 characters", k.Got)}}
		case durationPattern:
			return []Problem{{Path: at, Message: fmt.Sprintf("%q is not a duration such as 30s, 5m, or 1h30m", k.Got)}}
		}
		return []Problem{{Path: at, Message: fmt.Sprintf("%q does not match %s", k.Got, k.Want)}}
	case *kind.FalseSchema:
		return []Problem{{Path: at, Message: "not allowed here"}}
	case *kindSince:
		key := ""
		if len(at) > 0 {
			key = at[len(at)-1] + " "
		}
		return []Problem{{Path: at, Message: key + k.LocalizedString(printer), Since: k.Want}}
	}
	return []Problem{{Path: at, Message: e.ErrorKind.LocalizedString(printer)}}
}
