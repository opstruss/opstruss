package model

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// taskFlagHint names the tasks that take name as an input of their own,
// which the command line gives as a flag of the task, not with --input.
func (p *Project) taskFlagHint(name string) string {
	var tasks []string
	for t, task := range p.Tasks {
		if in := task.Inputs[name]; in != nil && !in.Args {
			tasks = append(tasks, t)
		}
	}
	slices.Sort(tasks)
	switch len(tasks) {
	case 0:
		return ""
	case 1:
		return fmt.Sprintf("; task %s takes it as --%s", tasks[0], FlagName(name))
	}
	return fmt.Sprintf("; tasks %s take it as --%s", strings.Join(tasks, ", "), FlagName(name))
}

// InputValue is the value of a project input and where it came from:
// --input, stack, env, or default.
type InputValue struct {
	Value any    `json:"value"`
	From  string `json:"from"`
}

// ResolveInputs gives each project input its value, in the order --input,
// the stack's with, the input's from_env, then its default. known, when not
// nil, gets the value of each sensitive input before it is checked, so the
// caller can hide it also in the error the check gives.
func (p *Project) ResolveInputs(given map[string]string, lookupEnv func(string) (string, bool), known func(name string, v any)) (map[string]InputValue, error) {
	out, _, err := p.resolveInputs(given, lookupEnv, known, false)
	return out, err
}

// ResolveSomeInputs is ResolveInputs for what reads only some inputs, such
// as the backend of the state: a required input without a value is left
// out and named, to fail only where it is read.
func (p *Project) ResolveSomeInputs(given map[string]string, lookupEnv func(string) (string, bool), known func(name string, v any)) (map[string]InputValue, []string, error) {
	return p.resolveInputs(given, lookupEnv, known, true)
}

func (p *Project) resolveInputs(given map[string]string, lookupEnv func(string) (string, bool), known func(name string, v any), some bool) (map[string]InputValue, []string, error) {
	for _, name := range slices.Sorted(maps.Keys(given)) {
		switch in := p.Inputs[name]; {
		case in == nil && p.Global && len(p.stackWith[name]) > 0:
			return nil, nil, fmt.Errorf("--input %s: the global units and tasks have no input %s; only the with: of a stack gives it", name, name)
		case in == nil:
			return nil, nil, fmt.Errorf("--input %s: the project has no input %s%s", name, name, p.taskFlagHint(name))
		case in.Sensitive:
			return nil, nil, fmt.Errorf("--input %s: input %s is sensitive, so it is not taken from the command line, which shell history and the list of processes keep; give it through from_env: or the stack", name, name)
		}
	}
	if known == nil {
		known = func(string, any) {}
	}
	out := map[string]InputValue{}
	var missing []string
	for _, name := range slices.Sorted(maps.Keys(p.Inputs)) {
		in := p.Inputs[name]
		var v any
		var from string
		if text, ok := given[name]; ok {
			parsed, err := ParseText(text, in.Type)
			if err != nil {
				return nil, nil, fmt.Errorf("--input %s: %w", name, err)
			}
			v, from = parsed, "--input"
		} else if sv, ok := p.Stack.With[name]; ok {
			v, from = sv, "stack"
			if in.Sensitive {
				known(name, sv)
			}
		} else if text, ok := lookup(lookupEnv, in.FromEnv); ok {
			if in.Sensitive {
				known(name, text)
			}
			parsed, err := ParseText(text, in.Type)
			if err != nil {
				return nil, nil, fmt.Errorf("input %s: %s: %w", name, in.FromEnv, err)
			}
			v, from = parsed, "env"
		} else if in.Default != nil {
			from = "default"
		} else if in.Required && some {
			missing = append(missing, name)
			continue
		}
		c, err := in.Conform(v)
		if err != nil {
			return nil, nil, fmt.Errorf("input %s: %w", name, err)
		}
		if c != nil {
			out[name] = InputValue{Value: c, From: from}
		}
	}
	return out, missing, nil
}

func lookup(lookupEnv func(string) (string, bool), name string) (string, bool) {
	if name == "" || lookupEnv == nil {
		return "", false
	}
	return lookupEnv(name)
}

// HasSensitive reports whether the project has a secret, or declares a
// sensitive input or output: of itself, its tasks and units, the
// components they use, and its plugins. A stack of such a project needs
// its data key.
func (p *Project) HasSensitive() bool {
	return len(p.Secrets) > 0 || p.declaresSensitive(map[*Project]bool{})
}

func (p *Project) declaresSensitive(seen map[*Project]bool) bool {
	if seen[p] {
		return false
	}
	seen[p] = true
	if slices.ContainsFunc(slices.Collect(maps.Values(p.Outputs)), func(o *ProjectOutput) bool { return o.Sensitive }) ||
		sensitiveIO(p.Inputs, nil) {
		return true
	}
	tasks := slices.Collect(maps.Values(p.Tasks))
	for _, u := range p.Units {
		if sensitiveIO(nil, u.Outputs) {
			return true
		}
		tasks = append(tasks, slices.Collect(maps.Values(u.Tasks))...)
		if t := u.Target; t != nil && t.Component != nil && t.Component.declaresSensitive(seen) {
			return true
		}
	}
	for _, pkg := range p.Packages {
		if pl := pkg.Plugin; pl != nil {
			if sensitiveIO(pl.Inputs, pl.Outputs.Declared) {
				return true
			}
			tasks = append(tasks, slices.Collect(maps.Values(pl.Tasks))...)
		}
	}
	return slices.ContainsFunc(tasks, func(t *Task) bool { return sensitiveIO(t.Inputs, t.Outputs) })
}

func sensitiveIO(inputs map[string]*Input, outputs map[string]*Output) bool {
	return slices.ContainsFunc(slices.Collect(maps.Values(inputs)), func(in *Input) bool { return in.Sensitive }) ||
		slices.ContainsFunc(slices.Collect(maps.Values(outputs)), func(o *Output) bool { return o.Sensitive })
}
