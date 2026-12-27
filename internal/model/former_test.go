package model

import (
	"strings"
	"testing"
)

// TestEnvHints: an env: that is not a map of variables says what to write
// instead, at any level of the file, and shows what stands there only when
// it is names.
func TestEnvHints(t *testing.T) {
	const (
		read  = "a variable is read with from_env: since 0.2, not env:; write from_env: TOKEN"
		sets  = "env: sets variables, by name; to let variables of the environment through, write pass: "
		plain = "name: a\ntasks:\n  build:\n    run: [x]\n"
	)
	tests := []struct {
		name, project, plugin, want string
	}{
		{"input", "inputs:\n  t: {type: string, env: TOKEN}\n", "", "inputs.t.env: " + read},
		{"input of a task", "tasks:\n  t:\n    run: [x]\n    inputs:\n      i: {env: TOKEN}\n", "", "tasks.t.inputs.i.env: " + read},
		{"input of a unit task", "units:\n  u:\n    run: [x]\n    tasks:\n      t:\n        run: [x]\n        inputs:\n          i: {env: TOKEN}\n", "",
			"units.u.tasks.t.inputs.i.env: " + read},
		{"property of an input", "inputs:\n  t: {type: object, properties: {p: {env: TOKEN}}}\n", "", "inputs.t.properties.p.env: " + read},
		{"secret", "secrets:\n  s: {env: TOKEN}\n", "", "secrets.s.env: " + read},
		{"secret of a stack", "stacks:\n  dev:\n    secrets:\n      s: {env: TOKEN}\n", "", "stacks.dev.secrets.s.env: " + read},
		{"secret with a program", "secrets:\n  s: {run: [op], env: TOKEN}\n", "",
			"secrets.s.env: env: sets variables for the program, by name, as env: {TOKEN: <value>}; a secret that a variable holds is from_env: TOKEN alone, since 0.2"},
		{"no name", "secrets:\n  s: {env: sk-live-4242}\n", "", "write from_env: <NAME>"},
		{"unit", "units:\n  u:\n    run: [x]\n    env: [TOKEN, AWS_*, '*_KEY']\n", "", "units.u.env: " + sets + "[TOKEN, AWS_*, '*_KEY']"},
		{"task", "tasks:\n  t:\n    run: [x]\n    env: [TOKEN]\n", "", "tasks.t.env: " + sets + "[TOKEN]"},
		{"step", "tasks:\n  t:\n    steps:\n      - run: [x]\n        env: [TOKEN]\n", "", "tasks.t.steps[0].env: " + sets + "[TOKEN]"},
		{"declaration", "uses:\n  b: {source: opstruss.log, env: [TOKEN]}\n", "", "uses.b.env: " + sets + "[TOKEN]"},
		{"values in a list", "units:\n  u:\n    run: [x]\n    env: [TOKEN=4242]\n", "", "units.u.env: " + sets + "[<NAME>]"},
		{"plugin", "", plain + "env: ['VAULT_*', TOKEN]\n", "plugins/a/opstruss.plugin.yaml:5:1: env: a plugin asks for variables in pass: since 0.2, not env:; write pass: [VAULT_*, TOKEN]"},
		{"plugin with a map", "", plain + "env: {TOKEN: x}\n", "env: env: sets variables for the program of a task, in that task; a plugin asks for variables of the environment in pass:, a list of names"},
		{"input of a plugin", "", plain + "inputs:\n  t: {env: TOKEN}\n",
			"inputs.t.env: an input of a plugin, or of a component from git, reads no variable; the project that uses it gives the value through with:"},
		{"input of a task of a plugin", "", plain + "    inputs:\n      t: {env: TOKEN}\n",
			"tasks.build.inputs.t.env: an input of a plugin, or of a component from git, reads no variable; the project that uses it gives the value through with:"},
		{"task of a plugin", "", plain + "    env: [TOKEN]\n", "tasks.build.env: " + sets + "[TOKEN] at the top of opstruss.plugin.yaml"},
	}
	for _, level := range []string{"", "opstruss: \"0.1\"\n", "opstruss: \"0.2\"\n"} {
		for _, tt := range tests {
			t.Run(tt.name+" "+level, func(t *testing.T) {
				plugin := tt.plugin
				if plugin == "" {
					plugin = plain
				}
				project := tt.project
				if !strings.HasPrefix(project, "uses:\n") {
					project = "uses:\n" + "  a: ./plugins/a\n" + project
				}
				// The level goes last, so that lines stay as the tests say.
				got := problems(t, write(t, map[string]string{
					"opstruss.yaml":                  "name: app\n" + project + level,
					"plugins/a/opstruss.plugin.yaml": plugin + level,
				}), "")
				if len(got) != 1 || !strings.HasSuffix(got[0], tt.want) {
					t.Errorf("want only %q, got:\n%s", tt.want, strings.Join(got, "\n"))
				}
			})
		}
	}
}

// TestLevelText: a key that needs a later level says where that level is
// written, which for an included file is the file that includes it, and
// whether one is written at all.
func TestLevelText(t *testing.T) {
	const needs = `from_env needs opstruss: "0.2" or later `
	for _, tt := range []struct{ name, root, include, want string }{
		{"none", "inputs:\n  a: {from_env: A}\n", "", needs + "in this file, which has none"},
		{"written", "opstruss: \"0.1\"\ninputs:\n  a: {from_env: A}\n", "", needs + "in this file, which says 0.1"},
		{"include, none", "include: [more.yaml]\n", "inputs:\n  a: {from_env: A}\n", needs + "in opstruss.yaml, which has none"},
		{"include, written", "opstruss: \"0.1\"\ninclude: [more.yaml]\n", "inputs:\n  a: {from_env: A}\n", needs + "in opstruss.yaml, which says 0.1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := problems(t, write(t, map[string]string{"opstruss.yaml": "name: app\n" + tt.root, "more.yaml": tt.include}), "")
			if len(got) != 1 || !strings.HasSuffix(got[0], ": "+tt.want) {
				t.Errorf("want only %q, got:\n%s", tt.want, strings.Join(got, "\n"))
			}
		})
	}
}
