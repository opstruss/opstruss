package model

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/opstruss/opstruss/internal/expr"
	"github.com/opstruss/opstruss/internal/sources"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/opstruss/opstruss/internal/schema"
)

// FileName is the file that marks a project.
const FileName = "opstruss.yaml"

// Level is the newest level of opstruss: this OpsTruss reads.
const Level = schema.Newest

// DefaultStack is the one stack of a project without stacks:.
const DefaultStack = "default"

// Project is a project read for one stack: opstruss.yaml merged with the
// include files of the project and of the stack, with the stack's
// overrides applied. A component that units use is read into one too,
// without what only a project has.
type Project struct {
	Source     *sources.Identity
	SourceRoot string
	Sources    *sources.Session
	Catalog    *Catalog // the catalog that holds a component; nil outside one

	File
	Dir       string
	StackName string
	Stack     *Stack
	// Undeclared says that the project no longer declares the stack, which
	// still has state in .opstruss/state/: its units and tasks are left
	// out, so each record is an orphan that destroy takes down.
	Undeclared bool
	// Global says that the project is read for GlobalScope: only its
	// global units and tasks, with nothing that differs by stack.
	Global bool

	// Order is the paths of the units that run, through the components
	// that units use, in an order where each comes after the units it
	// reads or needs, and Deps those units for each; Nodes holds every
	// unit by its path. Only the project has them.
	Order []string
	Deps  map[string][]string
	Nodes map[string]*Node

	// Packages are the names in uses: that stand for something.
	Packages map[string]*Package

	// Warnings are what the files hold that works but may not do what was
	// meant; validate prints them, and a run gives each as an event.
	Warnings Problems

	// doc is the merged document, for explain; origins says which file
	// and path wrote each entry, for messages, by its name relative to
	// base, the directory of the project.
	doc       map[string]any
	root      *document
	origins   map[string]origin
	base      string
	component bool

	// top is what the files of the project write in each section of
	// names, before what a stack adds, and stackWith the stacks that give
	// each input through with:; perStack, once found, what of it a global
	// unit or task cannot read.
	top       map[string]map[string]any
	stackWith map[string][]string
	perStack  *perStack
	// readsStack is where a component first reads stack, which a global
	// unit that uses it cannot.
	readsStack *Problem
}

type origin struct {
	doc  *document
	path []string
}

// Doc returns the merged document of the stack, as the files wrote it.
func (p *Project) Doc() map[string]any { return p.doc }

// Find looks for opstruss.yaml from dir upward and returns its directory.
func Find(dir string) (string, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		_, err := os.Stat(filepath.Join(d, FileName))
		if err == nil {
			return d, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(d)
		if parent == d {
			if _, err := os.Stat(filepath.Join(dir, "opstruss.yml")); err == nil {
				return "", fmt.Errorf("no %s in %s or a directory above it; %s has opstruss.yml, which OpsTruss does not read: rename it to %s", FileName, dir, dir, FileName)
			}
			return "", fmt.Errorf("no %s in %s or a directory above it; opstruss init makes one", FileName, dir)
		}
		d = parent
	}
}

// Stacks returns the stack names of the project in dir.
func Stacks(dir string) ([]string, error) {
	// Problems against the schema are for Load to report with the rest.
	root, err := parseDocument(dir, FileName, nil)
	if err != nil {
		return nil, err
	}
	return stackNames(root.value), nil
}

func stackNames(doc map[string]any) []string {
	stacks, _ := doc["stacks"].(map[string]any)
	if len(stacks) == 0 {
		return []string{DefaultStack}
	}
	return slices.Sorted(maps.Keys(stacks))
}

// HasState says whether stack has state in the local backend of the
// project in dir.
func HasState(dir, stack string) bool {
	entries, err := os.ReadDir(filepath.Join(dir, ".opstruss", "state", stack))
	return err == nil && len(entries) > 0
}

// StackOf returns the name of the stack of the project in dir that a
// command uses: stack, or the only one when stack is empty.
func StackOf(dir, stack string) (string, error) {
	names, err := Stacks(dir)
	if err != nil {
		return "", err
	}
	return chooseStack(names, stack)
}

func chooseStack(names []string, stack string) (string, error) {
	switch {
	case stack == "" && len(names) == 1:
		return names[0], nil
	case stack == "":
		return "", fmt.Errorf("the project has stacks %s; choose one with --stack", strings.Join(names, ", "))
	case !slices.Contains(names, stack):
		return "", fmt.Errorf("the project has no stack %s; it has %s", stack, strings.Join(names, ", "))
	}
	return stack, nil
}

// Load reads the project in dir for one stack; an empty stack picks the
// only one.
func Load(dir, stack string) (*Project, error) {
	return LoadWith(context.Background(), dir, stack, sources.Options{})
}

// LoadWith resolves dependencies as one root transaction. It then writes
// EditorSchemaFile, unless opts.Discovery, which may leave out what is not
// fetched.
func LoadWith(ctx context.Context, dir, stack string, opts sources.Options) (*Project, error) {
	session, err := sources.Begin(ctx, dir, opts)
	if err != nil {
		return nil, err
	}
	p, err := LoadSession(dir, stack, session)
	if err == nil {
		err = session.Finish()
	}
	if err != nil {
		session.Close()
		return nil, err
	}
	if !opts.Discovery && !p.Undeclared && !p.Global {
		// It only helps editors, so a failure to write it fails nothing.
		_ = WriteEditorSchema(p)
	}
	return p, nil
}

// Close releases dependency leases after every consumer has stopped.
func (p *Project) Close() {
	if p != nil {
		p.Sources.Close()
	}
}

// LoadSession shares the root dependency transaction across all stacks.
func LoadSession(dir, stack string, session *sources.Session) (*Project, error) {
	return readProject(dir, stack, session, true)
}

// Declarations reads the project and stack includes without loading their dependencies.
func Declarations(dir, stack string) (*Project, error) { return readProject(dir, stack, nil, false) }

func readProject(dir, stack string, session *sources.Session, check bool) (*Project, error) {
	// The project is in its real directory, as the components and packages
	// it uses are, so the paths between them, which digests and records
	// keep, do not depend on a symbolic link on the way to it.
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	root, err := parseDocument(dir, FileName, nil)
	if err != nil {
		return nil, err
	}
	names := stackNames(root.value)
	global := stack == GlobalScope
	undeclared := !global && stack != "" && !slices.Contains(names, stack) && HasState(dir, stack)
	if !undeclared && !global {
		want := stack
		if stack, err = chooseStack(names, stack); err != nil {
			if want == "" {
				if gp, gerr := Declarations(dir, GlobalScope); gerr == nil && len(gp.Units)+len(gp.Tasks) > 0 {
					err = fmt.Errorf("%w, or --global for its global units", err)
				}
			}
			return nil, err
		}
	}
	p := &Project{Sources: session, Dir: dir, StackName: stack, Undeclared: undeclared, Global: global, doc: map[string]any{}, root: root, origins: map[string]origin{}, base: dir}
	for k, v := range root.value {
		if k == "include" || k == "stacks" || strings.HasPrefix(k, "x-") {
			continue
		}
		p.doc[k] = v
		p.originsOf(root, []string{k}, v)
	}
	uses, probs, err := p.include()
	if err != nil {
		return nil, err
	}
	p.top, p.stackWith = sections(p.doc), stackInputs(root.value)
	var stackDoc map[string]any
	if !global {
		stackDoc, _ = mapAt(root.value, "stacks", stack)
		added, found := p.included([]string{"stacks", stack, "include"})
		probs = append(append(probs, found...), p.mergeAll(added, uses)...)
		p.overlay(root, stack, stackDoc)
	}
	if len(probs) > 0 {
		return nil, probs
	}
	if undeclared {
		for _, k := range []string{"units", "tasks", "outputs"} {
			delete(p.doc, k)
		}
	}
	if global {
		p.keepGlobal()
	}
	if err := decodeValue(p.doc, &p.File); err != nil {
		return nil, err
	}
	p.Stack = &Stack{}
	if stackDoc != nil {
		if err := decodeValue(stackDoc, p.Stack); err != nil {
			return nil, err
		}
	}
	if stacks, ok := root.value["stacks"]; ok {
		if err := decodeValue(map[string]any{"stacks": stacks}, &p.File); err != nil {
			return nil, err
		}
	}
	if check {
		if probs := p.check(); len(probs) > 0 {
			return nil, probs
		}
	}
	return p, nil
}

// projectOnly are the keys that a component leaves out: they belong to the
// project, and the file keeps them for when it runs as a project of its
// own.
var projectOnly = []string{"stacks", "secrets", "encryption_keys", "backend", "daemon", "mcp"}

// readComponent reads the component in dir for a project in base: its
// opstruss.yaml merged with its include files, without what only a
// project has.
func readComponent(base, dir, stack string, session *sources.Session, owner *sources.Identity, sourceRoot string, cat *Catalog) (*Project, Problems, error) {
	rel, err := filepath.Rel(base, filepath.Join(dir, FileName))
	if err != nil {
		return nil, nil, err
	}
	if owner != nil {
		copy := *owner
		rel, _ := filepath.Rel(sourceRoot, dir)
		copy.Path = filepath.ToSlash(rel)
		owner = &copy
	}
	if owner != nil {
		if _, err := sources.Within(sourceRoot, filepath.Join(dir, FileName)); err != nil {
			return nil, nil, err
		}
	}
	root, err := parseDocument(base, rel, session)
	if err != nil {
		return nil, nil, err
	}
	p := &Project{Source: owner, SourceRoot: sourceRoot, Sources: session, Catalog: cat, Dir: dir, StackName: stack, doc: map[string]any{}, root: root, origins: map[string]origin{}, base: base,
		component: true}
	for k, v := range root.value {
		if k == "include" || strings.HasPrefix(k, "x-") || slices.Contains(projectOnly, k) {
			continue
		}
		p.doc[k] = v
		p.originsOf(root, []string{k}, v)
	}
	_, probs, err := p.include()
	if err != nil {
		return nil, nil, err
	}
	if len(probs) > 0 {
		return nil, probs, nil
	}
	if err := decodeValue(p.doc, &p.File); err != nil {
		return nil, nil, err
	}
	return p, nil, nil
}

// Validate loads every stack of the project in dir and returns all
// problems found, once each.
func Validate(dir string) error {
	_, err := ValidateWith(context.Background(), dir, sources.Options{})
	return err
}

// ValidateWith is Validate with options; it also returns the warnings of
// the stacks that load, once each. When every stack loads, it writes
// EditorSchemaFile for all of them.
func ValidateWith(ctx context.Context, dir string, opts sources.Options) (Problems, error) {
	names, err := Stacks(dir)
	if err != nil {
		return nil, err
	}
	session, err := sources.Begin(ctx, dir, opts)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	var all, warns Problems
	var loaded []*Project
	seen := map[string]bool{}
	once := func(to *Problems, ps Problems) {
		for _, pr := range ps {
			if !seen[pr.String()] {
				seen[pr.String()] = true
				*to = append(*to, pr)
			}
		}
	}
	for _, s := range names {
		p, err := LoadSession(dir, s, session)
		var probs Problems
		if errors.As(err, &probs) {
			once(&all, probs)
			continue
		}
		if err != nil {
			return nil, err
		}
		once(&warns, p.Warnings)
		loaded = append(loaded, p)
	}
	if len(loaded) > 0 && loaded[0].HasGlobal() {
		// The global scope reads less than a stack, so a problem of a
		// global unit may show there again, at the same place.
		at := map[string]bool{}
		for _, pr := range all {
			at[fmt.Sprintf("%s:%d:%d", pr.File, pr.Line, pr.Column)] = true
		}
		p, err := LoadSession(dir, GlobalScope, session)
		var probs Problems
		switch {
		case errors.As(err, &probs):
			for _, pr := range probs {
				if !at[fmt.Sprintf("%s:%d:%d", pr.File, pr.Line, pr.Column)] {
					once(&all, Problems{pr})
				}
			}
		case err != nil:
			return nil, err
		default:
			once(&warns, p.Warnings)
		}
	}
	if len(all) > 0 {
		return warns, all
	}
	if err := session.Finish(); err != nil {
		return warns, err
	}
	_ = WriteEditorSchema(loaded...)
	return warns, nil
}

// readDocument reads and parses a file that includes no other, and returns
// how it differs from its schema.
func readDocument(dir, rel string, k schema.Kind, src *sources.Session) (*document, Problems, error) {
	doc, err := parseDocument(dir, rel, src)
	if err != nil {
		return nil, nil, err
	}
	probs, err := doc.check(k, doc, nil)
	if err != nil {
		return nil, nil, err
	}
	return doc, probs, nil
}

// parseDocument reads and parses a file.  A file inside a source that src
// fetched is named by its address in problems, not by the path of its copy
// in the cache.
func parseDocument(dir, rel string, src *sources.Session) (*document, error) {
	data, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		return nil, err
	}
	name := rel
	if src != nil {
		if a := src.FileAddress(filepath.Join(dir, rel)); a != "" {
			name = a
		}
	}
	doc, err := parseYAML(data, name)
	if err != nil {
		return nil, err
	}
	doc.file = rel
	return doc, nil
}

// check returns how d differs from the schema of k at the level that root
// says, d itself or the file that includes it; uses is the uses: of the
// files that d is one of.
func (d *document) check(k schema.Kind, root *document, uses map[string]any) (Problems, error) {
	found, err := schema.ValidateAt(k, d.value, schema.LevelOf(root.value))
	if err != nil {
		return nil, err
	}
	var probs Problems
	var call []string // the path of the last former call, which explains what is wrong in it
	for _, f := range found {
		if n := len(call); n > 0 && len(f.Path) >= n && slices.Equal(f.Path[:n], call) {
			continue
		}
		msg, former := formerCall(f, d.value, uses)
		if former {
			call = f.Path
		} else {
			msg, former = d.envHint(k, f)
		}
		if msg == "" {
			msg = d.explain(k, f)
		}
		if f.Since != "" && !former {
			msg += " " + d.levelText(root)
		}
		pr := d.problem(f.Path, "%s", msg)
		pr.former = former
		probs = append(probs, pr)
	}
	return probs, nil
}

// levelText says where the level of d is, in d itself or in root, which
// includes it, and which one it is.
func (d *document) levelText(root *document) string {
	where, says := "in this file", "has none"
	if root != d {
		where = "in " + root.name
	}
	if root.value["opstruss"] != nil {
		says = "says " + schema.LevelOf(root.value)
	}
	return where + ", which " + says
}

// explain is what to write instead of what f found in d, where OpsTruss
// knows it, and otherwise the message of the schema, with what was meant
// when it is near.
func (d *document) explain(k schema.Kind, f schema.Problem) string {
	if hint, ok := schemaHint(f.Path, f.Message, d.value); ok {
		return hint
	}
	if place := callPlace(f.Path); place == "task" || place == "step" {
		if hint, ok := ansibleHint(f.Path[len(f.Path)-1]); ok {
			return hint
		}
	}
	if k == schema.Include && slices.Equal(f.Path, []string{"include"}) {
		return "an included file cannot include others; list it in include: of " + FileName
	}
	// A typo of a key, or of a value of an enum.
	word, _ := valueAt(d.value, f.Path).(string)
	if f.Message == "unknown key" {
		word = f.Path[len(f.Path)-1]
	}
	return f.Message + expr.DidYouMean(word, f.Known)
}

func mapAt(doc map[string]any, path ...string) (map[string]any, bool) {
	var cur any = doc
	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur = m[p]
	}
	m, ok := cur.(map[string]any)
	return m, ok
}

// originsOf records which file wrote each named entry of a section.
func (p *Project) originsOf(d *document, path []string, v any) {
	p.origins[strings.Join(path, ".")] = origin{doc: d, path: path}
	if m, ok := v.(map[string]any); ok && len(path) == 1 {
		for name := range m {
			p.origins[path[0]+"."+name] = origin{doc: d, path: append(slices.Clone(path), name)}
		}
	}
}

// mapSections and listSections are what include files may add.
var (
	mapSections  = []string{"uses", "inputs", "locals", "secrets", "units", "tasks"}
	listSections = []string{"moved", "removed"}
)

// include checks the root file and merges the files of its include:. It
// returns what the files of the project declare in uses:, those of every
// stack among them, so that a stack without a name says the same of a key
// as the one that has it.
func (p *Project) include() (map[string]any, Problems, error) {
	files, found := p.included([]string{"include"})
	all := append([]*document{p.root}, files...)
	stacks, _ := p.root.value["stacks"].(map[string]any)
	for stack := range stacks {
		// What is wrong in them is for the stack that includes them to say.
		more, _ := p.included([]string{"stacks", stack, "include"})
		all = append(all, more...)
	}
	uses := usesOf(all)
	// Before a merge, which adds to the values of the root file.
	probs, err := p.root.check(schema.Project, p.root, uses)
	if err != nil {
		return nil, nil, err
	}
	return uses, slices.Concat(probs, found, p.mergeAll(files, uses)), nil
}

// usesOf is what docs, the files of one project, declare in uses:.
func usesOf(docs []*document) map[string]any {
	uses := map[string]any{}
	for _, d := range docs {
		declared, _ := d.value["uses"].(map[string]any)
		maps.Copy(uses, declared)
	}
	return uses
}

// included reads the files that the globs at path in the root file match.
func (p *Project) included(path []string) ([]*document, Problems) {
	d := p.root
	globs, _ := valueAt(d.value, path).([]any)
	var probs Problems
	var files []*document
	for i, g := range globs {
		pattern, ok := g.(string)
		if !ok {
			continue
		}
		at := append(slices.Clone(path), strconv.Itoa(i))
		var matches []string
		var err error
		if p.Source != nil {
			rel, _ := filepath.Rel(p.SourceRoot, filepath.Join(p.Dir, filepath.FromSlash(pattern)))
			if filepath.IsAbs(pattern) || !filepath.IsLocal(rel) {
				probs = append(probs, d.problem(at, "include escapes repository root"))
				continue
			}
			matches, err = doublestar.Glob(os.DirFS(p.SourceRoot), filepath.ToSlash(rel))
			for i, m := range matches {
				matches[i], _ = filepath.Rel(p.Dir, filepath.Join(p.SourceRoot, filepath.FromSlash(m)))
			}
		} else {
			matches, err = doublestar.Glob(os.DirFS(p.Dir), filepath.ToSlash(pattern))
		}
		if err != nil {
			probs = append(probs, d.problem(at, "%v", err))
			continue
		}
		if len(matches) == 0 {
			probs = append(probs, d.problem(at, "%s matches no file", pattern))
			continue
		}
		slices.Sort(matches)
		for _, m := range matches {
			if p.Source != nil {
				if _, err := sources.Within(p.SourceRoot, filepath.Join(p.Dir, filepath.FromSlash(m))); err != nil {
					probs = append(probs, d.problem(at, "%v", err))
					continue
				}
			}
			if b := catalogBound(p.Catalog); b != nil {
				if ok, err := b.allows(m); err != nil {
					probs = append(probs, d.problem(at, "%v", err))
					continue
				} else if !ok {
					probs = append(probs, d.problem(at, "%s leads outside %s", m, b.what))
					continue
				}
			}
			inc, err := parseDocument(p.base, filepath.Join(p.rel(), filepath.FromSlash(m)), p.Sources)
			var pp Problems
			switch {
			case errors.As(err, &pp):
				probs = append(probs, pp...)
			case err != nil:
				probs = append(probs, d.problem(at, "%v", err))
			default:
				files = append(files, inc)
			}
		}
	}
	return files, probs
}

// mergeAll checks files and merges them. Names that two files define are an
// error, and nothing is merged deeply.
func (p *Project) mergeAll(files []*document, uses map[string]any) Problems {
	var probs Problems
	for _, inc := range files {
		ip, err := inc.check(schema.Include, p.root, uses)
		switch {
		case err != nil:
			probs = append(probs, inc.problem(nil, "%v", err))
		case len(ip) > 0:
			probs = append(probs, ip...)
		default:
			probs = append(probs, p.merge(inc)...)
		}
	}
	return probs
}

// rel is the directory of the project or component, relative to the
// project.
func (p *Project) rel() string {
	r, err := filepath.Rel(p.base, p.Dir)
	if err != nil {
		return "."
	}
	return r
}

func (p *Project) merge(inc *document) Problems {
	var probs Problems
	for _, s := range mapSections {
		entries, _ := inc.value[s].(map[string]any)
		if len(entries) == 0 {
			continue
		}
		dst, _ := p.doc[s].(map[string]any)
		if dst == nil {
			dst = map[string]any{}
			p.doc[s] = dst
		}
		for name, v := range entries {
			if _, dup := dst[name]; dup {
				first := p.origins[s+"."+name]
				probs = append(probs, inc.problem([]string{s, name}, "%s %s is also defined in %s", strings.TrimSuffix(s, "s"), name, first.doc.name))
				continue
			}
			dst[name] = v
			p.origins[s+"."+name] = origin{doc: inc, path: []string{s, name}}
		}
	}
	for _, s := range listSections {
		items, _ := inc.value[s].([]any)
		if len(items) == 0 {
			continue
		}
		dst, _ := p.doc[s].([]any)
		for i, item := range items {
			p.origins[s+"."+strconv.Itoa(len(dst))] = origin{doc: inc, path: []string{s, strconv.Itoa(i)}}
			dst = append(dst, item)
		}
		p.doc[s] = dst
	}
	return probs
}

// overlay applies what a stack overrides: secrets by name, and
// encryption_keys, daemon, mcp, and backend as a whole.
func (p *Project) overlay(root *document, stack string, sd map[string]any) {
	if sd == nil {
		return
	}
	at := func(k string) []string { return []string{"stacks", stack, k} }
	if secrets, ok := sd["secrets"].(map[string]any); ok {
		dst, _ := p.doc["secrets"].(map[string]any)
		if dst == nil {
			dst = map[string]any{}
			p.doc["secrets"] = dst
		}
		for name, v := range secrets {
			dst[name] = v
			p.origins["secrets."+name] = origin{doc: root, path: append(at("secrets"), name)}
		}
	}
	for _, k := range []string{"encryption_keys", "daemon", "mcp", "backend"} {
		if v, ok := sd[k]; ok {
			p.doc[k] = v
			p.origins[k] = origin{doc: root, path: at(k)}
		}
	}
}

func valueAt(doc map[string]any, path []string) any {
	var cur any = doc
	for _, k := range path {
		switch x := cur.(type) {
		case map[string]any:
			cur = x[k]
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(x) {
				return nil
			}
			cur = x[i]
		default:
			return nil
		}
	}
	return cur
}

// problem builds a Problem for a path in the merged project, at the place
// of the file that wrote it.
func (p *Project) problem(path []string, format string, args ...any) Problem {
	for n := len(path); n > 0; n-- {
		if o, ok := p.origins[strings.Join(path[:n], ".")]; ok {
			full := append(slices.Clone(o.path), path[n:]...)
			pr := o.doc.problem(full, format, args...)
			pr.Path = dotted(path)
			return pr
		}
	}
	return p.root.problem(path, format, args...)
}
