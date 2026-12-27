package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/opstruss/opstruss/internal/builtin"
	"github.com/opstruss/opstruss/internal/expr"
	"github.com/opstruss/opstruss/internal/model"
	"github.com/opstruss/opstruss/internal/plugin"
)

// callByName runs a call of a task by name, in a task or a step, as often
// as retry allows, with its inputs evaluated at each attempt.
func (e *engine) callByName(ctx context.Context, p progSpec, name string, args map[string]any, s *expr.Scope) *taskResult {
	in := e.p
	if p.frame != nil {
		in = p.frame.in
	}
	t, err := in.Resolve(name)
	if err != nil {
		ev := p.at()
		ev.Type, ev.Level, ev.Message = "step", "error", err.Error()
		e.emit(ev)
		return failed(err)
	}
	if t.Package != nil && t.Package.Decl != nil {
		// The env and pass of a declaration go to what it declares, under
		// those of the call.
		env := maps.Clone(t.Package.Decl.Env)
		if env == nil {
			env = model.Env{}
		}
		maps.Copy(env, p.env)
		p.env, p.pass = env, append(append([]string{}, t.Package.Decl.Pass...), p.pass...)
	}
	// kv writes when value is written, also as null, and checks expect
	// when it is written, also as null; their values do not say so.
	given := func(k string) bool {
		_, ok := args[k]
		if !ok && t.Package != nil && t.Package.Decl != nil {
			_, ok = t.Package.Decl.With[k]
		}
		return ok
	}
	return e.try(ctx, p, s, func(p progSpec, s *expr.Scope) (*taskResult, map[string]any, error) {
		in, marks, err := e.callInputs(t, args, s)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		if t.Kind == model.TargetBuiltin && t.Task == "command" {
			return e.commandCall(ctx, p, in, marks, s)
		}
		dir, err := expr.EvalText(p.dir, s)
		if err != nil {
			return nil, nil, fmt.Errorf("dir: %w", err)
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(p.base, dir)
		}
		if t.Kind == model.TargetTask {
			r := e.callTask(ctx, name, t.Package.Plugin.Tasks[t.Task], dir, in, call{frame: p.frame, unit: p.unit, plugin: e.pluginRunOf(t, p),
				unitRun: p.unitRun, marks: marks, tty: p.tty, stop: p.stop, step: p.step != ""})
			return r, r.outputs, nil
		}
		// kv of a global unit or task is the memory of its scope.
		r := e.scopeEngine(p.frame).builtinCall(ctx, name, t.Task, in, marks, dir, given, p.at(), p.failedWhen != nil)
		return r, r.outputs, nil
	})
}

// builtinCall runs a built-in task other than command with its inputs and
// their marks, for a step that calls it and for a unit that uses it: kv
// writes value and checks expect when given says they are written, write
// keeps sensitive content to its owner, and set gives its inputs as its
// outputs, marks and all. ev says whose logs and error these are; quiet
// leaves the error to failed_when.
func (e *engine) builtinCall(ctx context.Context, name, task string, in, marks map[string]any, dir string, given func(string) bool,
	ev Event, quiet bool) *taskResult {
	say := func(typ, level, msg string) {
		out := ev
		out.Type, out.Level, out.Message = typ, level, msg
		e.emit(out)
	}
	var res *builtin.Result
	var outMarks map[string]any
	if task == "kv" {
		res, outMarks = e.kvCall(ctx, in, marks, given("value"), given("expect"))
	} else {
		res = builtin.Run(ctx, &builtin.Call{Task: task, Inputs: in, Dir: dir, Sensitive: marks["content"] != nil,
			Log: func(level, msg string) { say("log", level, msg) }})
	}
	if outMarks == nil {
		outMarks = map[string]any{}
	}
	if task == "set" {
		// set gives its inputs as its outputs.
		maps.Copy(outMarks, marks)
	}
	r := &taskResult{outcome: success, changed: res.Changed, outputs: res.Outputs, marks: e.markContent(res.Outputs, outMarks, ev)}
	if res.Err != nil {
		r.outcome = failure
		if !quiet {
			say("step", "error", fmt.Sprintf("%s: %v", name, res.Err))
		}
	}
	return r
}

// pluginRun is what the programs of a plugin task run with: the plugin's
// directory, which relative programs in argv start from, the variables it
// asks for in pass: that the project lets through with its own, and the env
// of the call, over the plugin's own.
type pluginRun struct {
	name     string // in uses:
	dir      string
	pass     []string
	env      model.Env
	requires []string
	inputs   map[string]*model.Input // of the plugin and the task
	secret   bool                    // the task gives a secret
	sudo     bool                    // what calls the task lets its programs that ask for sudo run as root
}

// unitRun is what the programs of a task that runs for a unit get from it:
// its env and the variables it lets through, evaluated already; its state
// key and why it runs; and, under its lock, its work directory, or its
// record to read as $OPSTRUSS_STATE and tool/ of state: tool.
type unitRun struct {
	env      map[string]model.EnvValue
	pass     []string
	stateKey string
	reason   string
	workdir  string
	state    any
	stateDir string
}

// pluginRunOf is the run of the task t of a plugin with the env and pass of
// p. What reaches it are the variables of the operator that it asks for and
// p lets through, by name, since both may be patterns.
func (e *engine) pluginRunOf(t *model.Target, p progSpec) *pluginRun {
	pl := t.Package.Plugin
	inputs, _ := t.Inputs()
	remote, up := p.frame.sudoFrom()
	run := &pluginRun{name: t.Package.Name, dir: t.Package.Dir, env: p.env, requires: pl.Requires, inputs: inputs, secret: p.secret,
		sudo: model.SudoAllows(p.sudo || t.Package.Decl != nil && t.Package.Decl.Sudo, remote, up)}
	for _, kv := range e.opts.Environ {
		k, _, _ := strings.Cut(kv, "=")
		if pl.Asks(k) && slices.ContainsFunc(p.pass, func(pat string) bool { ok, _ := path.Match(pat, k); return ok }) {
			run.pass = append(run.pass, k)
		}
	}
	return run
}

// pluginScope is what the expressions of a plugin task read: its inputs,
// its steps, and the facts, with opstruss.dir the plugin's directory.
func (e *engine) pluginScope(dir string, inputs, marks map[string]any, unit *instance) *expr.Scope {
	facts := e.facts(unit)
	facts["dir"], facts["artifacts"], facts["temp"], facts["cwd"] = dir, e.run.Artifacts, e.run.Temp, e.opts.Cwd
	s := &expr.Scope{Dir: dir, Vars: map[string]any{"inputs": inputs, "opstruss": facts, "steps": map[string]any{}}}
	if len(marks) > 0 {
		s.Marks = map[string]any{"inputs": marks}
	}
	k := e.newKV()
	return s.WithKV(k.get, k.marked)
}

// checkRequires fails a task whose programs are not in PATH: those of its
// requires:, and for a task of a plugin those of the plugin.
func (e *engine) checkRequires(t *model.Task, c call, s *expr.Scope) error {
	names, err := requires(t.Requires, s)
	if err != nil {
		return fmt.Errorf("requires: %w", err)
	}
	if c.plugin != nil {
		names = append(slices.Clone(c.plugin.requires), names...)
	}
	search := e.path()
	if c.plugin != nil {
		search = strings.Join(append(slices.Clone(e.p.PluginBinaries()[c.plugin.dir]), search), string(os.PathListSeparator))
	}
	for _, n := range names {
		if _, err := plugin.LookPath(n, search); err != nil {
			if c.plugin != nil {
				return fmt.Errorf("plugin %s requires %s, which is not in PATH", c.plugin.name, n)
			}
			return fmt.Errorf("requires: %w", err)
		}
	}
	return nil
}

// callInputs gives a call its inputs: those of the declaration's with:
// that the task takes, then the call's own, evaluated and checked against
// the task's schema; with the marks of those that are sensitive, because
// they read a sensitive value or the task declares them so.
func (e *engine) callInputs(t *model.Target, args map[string]any, s *expr.Scope) (map[string]any, map[string]any, error) {
	decl, typed := t.Inputs()
	given := map[string]any{}
	if t.Package != nil && t.Package.Decl != nil {
		for k, v := range t.Package.Decl.With {
			if !typed || decl[k] != nil {
				given[k] = v
			}
		}
	}
	maps.Copy(given, args)
	out, marks := map[string]any{}, map[string]any{}
	for _, k := range slices.Sorted(maps.Keys(given)) {
		val, m, err := expr.EvalMarked(given[k], s)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", k, err)
		}
		out[k] = val
		switch {
		case decl[k] != nil && decl[k].Sensitive:
			e.known("input "+k, val)
			marks[k] = true
		case m != nil:
			e.hide(val, m)
			marks[k] = m
		}
	}
	if !typed {
		return out, marks, nil
	}
	out, err := conform(decl, out, given, s)
	return out, marks, err
}

// commandCall runs a call of command through the program contract, as run
// does, with argv or script, shell, and stdin from its inputs.
func (e *engine) commandCall(ctx context.Context, p progSpec, in, marks map[string]any, s *expr.Scope) (*taskResult, map[string]any, error) {
	if (in["argv"] == nil) == (in["script"] == nil) {
		return nil, nil, errors.New("command takes exactly one of argv or script")
	}
	if err := e.checkArgv(in, marks); err != nil {
		return nil, nil, err
	}
	if in["shell"] != nil {
		sh, err := model.ShellOf(in["shell"])
		if err != nil {
			return nil, nil, fmt.Errorf("with: %w", err)
		}
		p.shell = sh
	}
	c, err := e.programCall(p, s)
	if err != nil {
		return nil, nil, err
	}
	if script, ok := in["script"].(string); ok {
		c.Command = model.Command{Script: script}
	} else {
		for _, a := range in["argv"].([]any) {
			c.Command.Argv = append(c.Command.Argv, a.(string))
		}
	}
	if st, ok := in["stdin"].(map[string]any); ok {
		format, _ := st["format"].(string)
		if c.Stdin, err = plugin.Encode(st["value"], format); err != nil {
			return nil, nil, fmt.Errorf("stdin: %w", err)
		}
	}
	p.call = true
	return e.execProgram(ctx, p, c)
}

// checkArgv refuses the inputs of command when argv holds a sensitive
// value, for a step that calls it and for a unit that uses it.
func (e *engine) checkArgv(in, marks map[string]any) error {
	if marks["argv"] != nil || e.redact.Contains(in["argv"]) {
		return errArgv
	}
	return nil
}
