package model

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/opstruss/opstruss/internal/schema"
	"go.yaml.in/yaml/v3"
)

// callPlace says what holds the key at the end of path, of what may call a
// task: "task", "step", "secret", "watch", or "" for anything else.
func callPlace(path []string) string {
	n := len(path)
	switch {
	case n == 3 && path[0] == "tasks", n == 5 && path[0] == "units" && path[2] == "tasks":
		return "task"
	case n == 3 && path[0] == "secrets", n == 5 && path[0] == "stacks" && path[2] == "secrets":
		return "secret"
	case n < 5:
		return ""
	}
	_, err := strconv.Atoi(path[n-2])
	switch {
	case err == nil && slices.Contains([]string{"steps", "block", "rescue", "always"}, path[n-3]):
		return "step"
	case path[n-3] == "on" && path[n-2] == "watch", err == nil && n > 5 && path[n-4] == "on" && path[n-3] == "watch":
		return "watch"
	}
	return ""
}

// formerCall says what to write for a key that names a task, which is how
// files called one before 0.2: a built-in task, or a name in uses: of
// these files, whose problem is f, found in doc; "" for any other problem.
func formerCall(f schema.Problem, doc, uses map[string]any) (string, bool) {
	place := callPlace(f.Path)
	if place == "" {
		return "", false
	}
	key := f.Path[len(f.Path)-1]
	if f.Message != "unknown key" {
		// A name that is a key too: global was one as a boolean, and uses:
		// and from: are since 0.2, the latter as a map with uses:.
		args, isMap := valueAt(doc, f.Path).(map[string]any)
		if !isMap || !slices.Contains([]string{"global", "uses", "from"}, key) || key == "from" && args["uses"] != nil {
			return "", false
		}
	}
	name, _, _ := strings.Cut(key, ".")
	if _, ok := uses[name]; !ok && Builtin(strings.TrimPrefix(key, "opstruss.")) == nil {
		return "", false
	}
	if place == "watch" {
		return fmt.Sprintf("%s is called in from: since 0.2; write from: {uses: %s, with: {...}}", key, yamlText(key)), true
	}
	return fmt.Sprintf("%s is called with uses: since 0.2; write uses: %s and its inputs in with:", key, yamlText(key)), true
}

var envPattern = regexp.MustCompile(`^[A-Za-z_*][A-Za-z0-9_*]*$`)

// envHint says what to write for an env: that is not a map of variables
// for a program, or "", and whether a file before 0.2 wrote it so: a name,
// which gave an input or a secret then, or a list, with which a plugin
// asked then and which is pass: anywhere else. What is written shows only
// when it is names, since a value may stand there by mistake.
func (d *document) envHint(k schema.Kind, f schema.Problem) (string, bool) {
	n := len(f.Path)
	if n == 0 || f.Path[n-1] != "env" {
		return "", false
	}
	holder, _ := valueAt(d.value, f.Path[:n-1]).(map[string]any)
	place := callPlace(f.Path)
	program := holder["run"] != nil || holder["uses"] != nil // of a secret
	if place == "secret" && !program && holder["sops"] != nil {
		return "a secret from sops reads no variable; env: is for the program of run or uses", false
	}
	switch v := holder["env"].(type) {
	case []any:
		if k == schema.Plugin && n == 1 {
			return "a plugin asks for variables in pass: since 0.2, not env:; write pass: " + passList(v, true), true
		}
		if f.Message != "expected object, got array" {
			return "", false
		}
		if place == "secret" && !program {
			name := "<NAME>"
			if len(v) == 1 {
				name = envText(v[0])
			}
			return "a secret reads one variable, with from_env:; write from_env: " + name, false
		}
		// A unit and a declaration do not pass every variable.
		all := f.Path[0] != "units" && f.Path[0] != "uses" || place != ""
		pass := "pass: " + passList(v, all)
		switch {
		case k == schema.Plugin:
			pass += " at the top of " + PluginFile
		case place == "step" && holder["task"] != nil:
			return "a task: step passes data through with:; to let variables of the environment through, write " + pass + " in the task or unit that it calls", false
		}
		return "env: sets variables, by name; to let variables of the environment through, write " + pass, false
	case map[string]any:
		if k == schema.Plugin && n == 1 {
			return "env: sets variables for the program of a task, in that task; a plugin asks for variables of the environment in pass:, a list of names", false
		}
	case string:
		name := envText(v)
		switch {
		case place == "secret" && program:
			return fmt.Sprintf("env: sets variables for the program, by name, as env: {%s: <value>}; a secret that a variable holds is from_env: %s alone, since 0.2", name, name), true
		case inInput(f.Path) && (k == schema.Plugin || d.name != d.file):
			// Nor may it with from_env:, as pluginInputs says.
			return "an input of a plugin, or of a component from git, reads no variable; the project that uses it gives the value through with:", false
		case place == "secret", inInput(f.Path):
			return fmt.Sprintf("a variable is read with from_env: since 0.2, not env:; write from_env: %s", name), true
		}
	}
	return "", false
}

// inInput says whether the key at the end of path is one of an input, or of
// what an input holds.
func inInput(path []string) bool {
	switch {
	case len(path) > 4 && path[0] == "units" && path[2] == "tasks":
		path = path[4:]
	case len(path) > 2 && path[0] == "tasks":
		path = path[2:]
	}
	if len(path) < 3 || path[0] != "inputs" {
		return false
	}
	for path = path[2:]; len(path) > 1; {
		switch {
		case path[0] == "items":
			path = path[1:]
		case path[0] == "properties" && len(path) > 2:
			path = path[2:]
		default:
			return false
		}
	}
	return true
}

// envText is v, the name of a variable, as YAML writes it, or <NAME> for
// anything else.
func envText(v any) string {
	s, _ := v.(string)
	if !identifier.MatchString(s) {
		return "<NAME>"
	}
	return yamlText(s)
}

// passList is names, the items of a list, as pass: takes them; all says
// whether it takes every variable, as '*'.
func passList(names []any, all bool) string {
	out := make([]string, len(names))
	for i, it := range names {
		s, _ := it.(string)
		if !envPattern.MatchString(s) || ReservedEnv(s) || !all && strings.Trim(s, "*") == "" {
			return "[<NAME>]"
		}
		out[i] = yamlText(s)
	}
	return "[" + strings.Join(out, ", ") + "]"
}

// yamlText is s, a word without quotes, as YAML writes it: in quotes when
// it reads as something else without them, such as true or *.
func yamlText(s string) string {
	var v []any
	if err := yaml.Unmarshal([]byte("["+s+"]"), &v); err == nil && len(v) == 1 && v[0] == any(s) {
		return s
	}
	return "'" + s + "'"
}
