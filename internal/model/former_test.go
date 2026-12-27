package model

import (
	"slices"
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

// TestHintsLoad: what a message says to write loads where the message
// stands, once it is written there.
func TestHintsLoad(t *testing.T) {
	const greet = "  greet:\n    run: [x]\n    inputs: {who: {type: string}}\n"
	const plugin = "name: a\ntasks:\n  lines: {run: [x]}\n  read: {run: [x], outputs: {value: {}}}\n"
	tests := []struct {
		name, old, fix, now string // now holds fix, which the message for old names
	}{
		{"input", "inputs: {a: {env: TOKEN}}\n", "from_env: TOKEN", "inputs: {a: {from_env: TOKEN}}\n"},
		{"input named as a boolean", "inputs: {a: {env: \"true\"}}\n", "from_env: 'true'", "inputs: {a: {from_env: 'true'}}\n"},
		{"secret", "secrets: {s: {env: \"null\"}}\n", "from_env: 'null'", "secrets: {s: {from_env: 'null'}}\n"},
		{"secret with a list", "secrets: {s: {env: [TOKEN]}}\n", "from_env: TOKEN", "secrets: {s: {from_env: TOKEN}}\n"},
		{"secret with a program", "secrets: {s: {run: [x], env: [TOKEN]}}\n", "pass: [TOKEN]", "secrets: {s: {run: [x], pass: [TOKEN]}}\n"},
		{"program of a secret", "secrets: {s: {run: [x], env: \"false\"}}\n", "env: {'false': ", "secrets: {s: {run: [x], env: {'false': v}}}\n"},
		{"unit", "units: {u: {run: [x], env: [\"null\", \"false\", 'A_*', '*_B']}}\n", "pass: ['null', 'false', A_*, '*_B']",
			"units: {u: {run: [x], pass: ['null', 'false', A_*, '*_B']}}\n"},
		{"unit with every variable", "units: {u: {run: [x], env: ['*']}}\n", "pass: [<NAME>]", ""},
		{"reserved variable", "units: {u: {run: [x], env: [INPUT_A]}}\n", "pass: [<NAME>]", ""},
		{"task", "tasks: {t: {run: [x], env: ['*']}}\n", "pass: ['*']", "tasks: {t: {run: [x], pass: ['*']}}\n"},
		{"step", "tasks: {t: {steps: [{run: [x], env: [TOKEN]}]}}\n", "pass: [TOKEN]", "tasks: {t: {steps: [{run: [x], pass: [TOKEN]}]}}\n"},
		{"task step", "tasks:\n" + greet + "  t: {steps: [{task: greet, env: [TOKEN]}]}\n", "pass: [TOKEN] in the task or unit that it calls",
			""},
		{"call of a task named as a boolean", "tasks: {t: {steps: [{\"true\": {msg: hi}}]}}\n", "uses: 'true'", "tasks: {t: {steps: [{uses: 'true', with: {msg: hi}}]}}\n"},
		{"former watch", "tasks: {t: {run: [x], on: {watch: {command: {argv: [x]}}}}}\n", "from: {uses: command, with: {",
			"tasks: {t: {run: [x], on: {watch: {from: {uses: command, with: {argv: [x]}}}}}}\n"},
		{"project task in a step", "tasks:\n" + greet + "  t: {steps: [{uses: greet}]}\n", "task: greet", "tasks:\n" + greet + "  t: {steps: [{task: greet}]}\n"},
		{"project task in a task", "tasks:\n" + greet + "  t: {uses: greet}\n", "steps: [{task: greet}]", "tasks:\n" + greet + "  t: {steps: [{task: greet}]}\n"},
		{"project task in a watch", "tasks:\n" + greet + "  t: {run: [x], on: {watch: {from: {uses: greet}}}}\n", "from: {uses: command, with: {argv: [",
			"tasks:\n" + greet + "  t: {run: [x], on: {watch: {from: {uses: command, with: {argv: [x]}}}}}\n"},
		{"project task in a watch in a list", "tasks:\n" + greet + "  t: {run: [x], on: {watch: [{paths: [x]}, {from: {uses: greet}}]}}\n", "or a task of a plugin",
			""},
		{"project task in a secret", "tasks:\n" + greet + "secrets: {s: {uses: greet}}\n", "in run:", ""},
		{"project task in a secret of a stack", "tasks:\n" + greet + "stacks: {dev: {secrets: {s: {uses: greet}}}}\n", "in run:", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			load := func(text string) []string {
				return problems(t, write(t, map[string]string{
					"opstruss.yaml":                  "opstruss: \"0.2\"\nname: app\nuses: {a: ./plugins/a, \"true\": opstruss.log}\n" + text,
					"plugins/a/opstruss.plugin.yaml": plugin,
				}), "")
			}
			got := load(tt.old)
			if len(got) != 1 || !strings.Contains(got[0], tt.fix) {
				t.Fatalf("want only %q, got:\n%s", tt.fix, strings.Join(got, "\n"))
			}
			if taskOnly := "call it with task:"; !strings.Contains(tt.old, "steps: [{uses: greet}]") && strings.Contains(got[0], taskOnly) {
				t.Errorf("%q is for a step:\n%s", taskOnly, got[0])
			}
			if tt.now == "" {
				return
			}
			if !strings.Contains(tt.now, tt.fix) {
				t.Fatalf("%q does not hold %q", tt.now, tt.fix)
			}
			if got := load(tt.now); len(got) > 0 {
				t.Errorf("%q does not load:\n%s", tt.now, strings.Join(got, "\n"))
			}
		})
	}
}

// TestPassTaskStep: the task that a task: step calls takes the pass: that
// the hint names, and the step does not.
func TestPassTaskStep(t *testing.T) {
	load := func(task, step string) []string {
		return problems(t, write(t, map[string]string{"opstruss.yaml": "opstruss: \"0.2\"\nname: app\ntasks:\n  greet: {run: [x]" + task + "}\n" +
			"  t: {steps: [{task: greet" + step + "}]}\n"}), "")
	}
	if got := load(", pass: [TOKEN]", ""); len(got) > 0 {
		t.Errorf("pass: in the task: %v", got)
	}
	if got := load("", ", pass: [TOKEN]"); len(got) == 0 {
		t.Error("a task: step takes pass:")
	}
}

// TestFormerCallOfStack: a name that only the include: of a stack declares
// is known in the root file and in the include: of the project, also for
// the stacks without it, so that validate says it once.
func TestFormerCallOfStack(t *testing.T) {
	dir := write(t, map[string]string{
		"opstruss.yaml": "name: app\ninclude: [more.yaml]\nstacks:\n  dev:\n    include: [dev.yaml]\n  prod: {}\n  bad:\n    include: [none.yaml]\n" +
			"tasks:\n  fetch:\n    download: {url: x}\n",
		"more.yaml": "tasks:\n  again:\n    download: {url: x}\n",
		"dev.yaml":  "uses:\n  download: opstruss.http\n",
	})
	hint := ": download is called with uses: since 0.2; write uses: download and its inputs in with:"
	want := []string{"opstruss.yaml:11:5: tasks.fetch.download" + hint, "more.yaml:3:5: tasks.again.download" + hint}
	for _, stack := range []string{"dev", "prod"} {
		if got := problems(t, dir, stack); !slices.Equal(got, want) {
			t.Errorf("%s: want:\n%s\ngot:\n%s", stack, strings.Join(want, "\n"), strings.Join(got, "\n"))
		}
	}
	err := Validate(dir)
	if err == nil {
		t.Fatal("the project is valid")
	}
	got := strings.Split(err.Error(), "\n")
	if want := append(want, "opstruss.yaml:8:15: stacks.bad.include[0]: none.yaml matches no file"); len(got) != len(want) ||
		slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(got, w) }) {
		t.Errorf("validate: want:\n%s\ngot:\n%s", strings.Join(want, "\n"), strings.Join(got, "\n"))
	}
}
