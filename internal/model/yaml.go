package model

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/opstruss/opstruss/internal/schema"
	"go.yaml.in/yaml/v3"
)

// document is one file: its decoded value, and the node tree that knows
// where each value is written.
type document struct {
	file  string // relative to the project
	name  string // in messages, the address of a file in a remote source
	root  *yaml.Node
	value map[string]any
}

// parseYAML reads a file as YAML 1.2 core schema: on, off, yes, and no are
// strings, merge keys are allowed, and duplicate keys, explicit tags, and
// more than one document are errors.  Its problems name the file name.
func parseYAML(data []byte, file string) (*document, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var root yaml.Node
	if err := dec.Decode(&root); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, Problems{{File: file, Line: 1, Column: 1, Message: "the file is empty"}}
		}
		return nil, Problems{{File: file, Line: 1, Column: 1, Message: err.Error()}}
	}
	doc := root.Content[0]
	if err := checkLevel(doc, file); err != nil {
		return nil, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err == nil {
		return nil, Problems{{File: file, Line: extra.Line, Column: extra.Column, Message: "a file holds one document"}}
	}
	if err := checkTags(doc, file); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.MappingNode {
		return nil, Problems{{File: file, Line: doc.Line, Column: doc.Column, Message: "the file is a mapping of keys"}}
	}
	var v any
	if err := doc.Decode(&v); err != nil {
		return nil, Problems{{File: file, Line: 1, Column: 1, Message: err.Error()}}
	}
	value, err := normalize(v)
	if err != nil {
		return nil, Problems{{File: file, Line: 1, Column: 1, Message: err.Error()}}
	}
	return &document{file: file, name: file, root: doc, value: value.(map[string]any)}, nil
}

// level is the form of opstruss:, MAJOR.MINOR.
var level = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)

// checkLevel refuses a file whose opstruss: names a newer OpsTruss before
// anything else of it is read, so that what that version added fails as
// the version it needs, not as keys, tags, or values unknown here. So it
// also refuses an opstruss: that only a merge key or an alias gives, which
// is known once the rest is read.
func checkLevel(doc *yaml.Node, file string) error {
	if doc.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(doc.Content); i += 2 {
		k, v := doc.Content[i], doc.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Value != "opstruss" || v.Kind == yaml.AliasNode {
			continue
		}
		if v.Kind == yaml.ScalarNode && v.Tag == "!!str" && level.MatchString(v.Value) && schema.Newer(schema.Current(v.Value), Level) {
			return Problems{{File: file, Line: k.Line, Column: k.Column, Path: "opstruss",
				Message: fmt.Sprintf("this file is for OpsTruss %s or newer; this OpsTruss reads files up to %s: upgrade OpsTruss", v.Value, Level)}}
		}
		return nil
	}
	if k := levelKey(doc, map[*yaml.Node]bool{}); k != nil {
		return Problems{{File: file, Line: k.Line, Column: k.Column, Path: "opstruss",
			Message: fmt.Sprintf("write opstruss: at the top of the file itself, as opstruss: %q, not through a merge key or an alias: it is read before the rest of the file", Level)}}
	}
	return nil
}

// levelKey is the key opstruss of n, or of what n merges, or nil. seen
// holds the nodes gone through, since an anchor may hold itself.
func levelKey(n *yaml.Node, seen map[*yaml.Node]bool) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if seen[n] {
		return nil
	}
	seen[n] = true
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			switch {
			case k.Kind == yaml.ScalarNode && k.Value == "opstruss", k.Kind == yaml.AliasNode && k.Alias.Value == "opstruss":
				return k
			case k.Tag == "!!merge":
				if at := levelKey(n.Content[i+1], seen); at != nil {
					return at
				}
			}
		}
	case yaml.SequenceNode: // the maps that one merge key merges
		for _, it := range n.Content {
			if at := levelKey(it, seen); at != nil {
				return at
			}
		}
	}
	return nil
}

// withdrawn warns of the level of doc when it is one of the withdrawn v1
// series. A file in a git source, named by its address, is not for the
// project to change, so it gets no warning. The warning names the file
// itself, without symlinks, relative to base as d.file is, so that a file
// read through two paths gives the same warning twice, which check drops.
func (d *document) withdrawn(base string) Problems {
	l, _ := d.value["opstruss"].(string)
	if d.name != d.file || schema.Current(l) == l {
		return nil
	}
	pr := d.problem([]string{"opstruss"}, "%s is a level of the withdrawn v1 series, read as %s; write opstruss: %q", l, schema.Current(l), Level)
	if real, err := filepath.EvalSymlinks(filepath.Join(base, d.file)); err == nil {
		if rel, err := filepath.Rel(base, real); err == nil {
			pr.File = rel
		}
	}
	return Problems{pr}
}

func checkTags(n *yaml.Node, file string) error {
	if n.Style&yaml.TaggedStyle != 0 {
		return Problems{{File: file, Line: n.Line, Column: n.Column,
			Message: fmt.Sprintf("tag %s is not allowed; write a value that starts with ! in quotes", n.Tag)}}
	}
	for _, c := range n.Content {
		if err := checkTags(c, file); err != nil {
			return err
		}
	}
	return nil
}

// normalize turns decoded YAML into the value types used everywhere:
// map[string]any, []any, string, bool, nil, and int64 for whole numbers in
// range, float64 otherwise, so 80 and 80.0 are the same value.
func normalize(v any) (any, error) {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			n, err := normalize(e)
			if err != nil {
				return nil, err
			}
			x[k] = n
		}
		return x, nil
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			ks, ok := k.(string)
			if !ok {
				return nil, fmt.Errorf("key %v is not a string; write it in quotes", k)
			}
			n, err := normalize(e)
			if err != nil {
				return nil, err
			}
			out[ks] = n
		}
		return out, nil
	case []any:
		for i, e := range x {
			n, err := normalize(e)
			if err != nil {
				return nil, err
			}
			x[i] = n
		}
		return x, nil
	case int:
		return int64(x), nil
	case uint64:
		if x <= math.MaxInt64 {
			return int64(x), nil
		}
		return float64(x), nil
	case float64:
		return wholeNumber(x), nil
	}
	return v, nil
}

func wholeNumber(f float64) any {
	if f == math.Trunc(f) && f >= -(1<<63) && f < 1<<63 {
		return int64(f)
	}
	return f
}

// pos returns the line and column at which path is written: the key of a
// mapping entry, or the item of a list, or the nearest parent that exists.
func (d *document) pos(path []string) (int, int) {
	n := d.root
	line, col := n.Line, n.Column
	for _, p := range path {
		key, value := child(n, p)
		if value == nil {
			break
		}
		line, col = key.Line, key.Column
		n = value
	}
	return line, col
}

// child returns the key and value nodes of key in a mapping, or the item
// at index key twice in a list.
func child(n *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	for n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == key {
				return n.Content[i], n.Content[i+1]
			}
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == "<<" {
				if k, v := child(n.Content[i+1], key); v != nil {
					return k, v
				}
			}
		}
	case yaml.SequenceNode:
		if i, err := strconv.Atoi(key); err == nil && i >= 0 && i < len(n.Content) {
			return n.Content[i], n.Content[i]
		}
	}
	return nil, nil
}
