package model

import (
	"slices"
	"strings"
	"testing"
)

// TestStepCalls checks what a task: step and a uses: step give and
// which task they reach.
func TestStepCalls(t *testing.T) {
	files := func(project string) map[string]string {
		return map[string]string{
			"opstruss.yaml": "name: app\nopstruss: \"0.2\"\nuses:\n  x: ./plugins/x\n" + project,
			"plugins/x/opstruss.plugin.yaml": "name: x\nopstruss: \"0.2\"\ntasks:\n  get:\n    uses: http\n    with: {url: http://127.0.0.1/a}\n" +
				"  review:\n    inputs:\n      event: {type: string}\n    run: [./review.sh]\n",
			"flow/opstruss.yaml": "name: flow\ntasks:\n  phase:\n    run: [x]\n  left:\n    run: [x]\n",
		}
	}
	read := func(call, ref string) string {
		return "tasks:\n  fetch:\n" + call + "  t:\n    steps:\n      - {id: a, task: fetch}\n      - run: [x, \"${{ steps.a.outputs." + ref + " }}\"]\n"
	}
	unitTasks := "units:\n  flow: {uses: ./flow}\n"
	tests := []struct {
		name, project, want string
	}{
		// A task of one call passes the outputs of that call on.
		{"builtin", read("    uses: http\n    with: {url: http://127.0.0.1/a}\n", "body"), ""},
		{"builtin wrong", read("    uses: http\n    with: {url: http://127.0.0.1/a}\n", "bdy"), "step a has no output bdy; it gives body"},
		{"set", read("    uses: set\n    with: {v: 1}\n", "v"), ""},
		{"set wrong", read("    uses: set\n    with: {v: 1}\n", "w"), "step a has no output w; it gives v"},
		{"plugin", read("    uses: x.get\n", "status"), ""},
		{"plugin wrong", read("    uses: x.get\n", "nope"), "step a has no output nope; it gives body"},
		{"plugin call", "tasks:\n  t:\n    steps:\n      - {id: b, uses: x.get}\n      - run: [x, \"${{ steps.b.outputs.body }}\"]\n", ""},
		// Only a task that is a command has flags.
		{"plugin input", "tasks:\n  t:\n    uses: x.review\n    with: {event: approve}\n", ""},
		{"internal input", "tasks:\n  t:\n    internal: true\n    inputs:\n      event: {type: string}\n    run: [x]\n", ""},
		{"task input", "tasks:\n  t:\n    inputs:\n      event: {type: string}\n    run: [x]\n", "input event makes the flag --event, which is a flag of OpsTruss"},
		{"unit input", "units:\n  u:\n    run: [x]\n    tasks:\n      t:\n        inputs:\n          event: {type: string}\n        run: [x]\n", "input event makes the flag --event"},
		// units: calls the task of units, also one that a task of the
		// project of the same name hides.
		{"same name", unitTasks + "tasks:\n  phase:\n    steps:\n      - {task: phase, units: [flow]}\n", ""},
		{"project only", unitTasks + "tasks:\n  other:\n    run: [x]\n  t:\n    steps:\n      - {task: other, units: [flow]}\n",
			"task other of the project takes no units; units: calls the task other of units, which no unit has"},
		{"unit outputs", unitTasks + "tasks:\n  t:\n    steps:\n      - {id: l, task: left, units: [flow]}\n      - run: [x, \"${{ steps.l.outputs.left }}\"]\n",
			"step l calls the task left of units, which gives its outputs per unit: steps.l.units['<address>'].outputs.left"},
		{"unit outputs read", unitTasks + "tasks:\n  t:\n    steps:\n      - {id: l, task: left}\n      - run: [x, \"${{ steps.l.units['flow'].outputs.left }}\"]\n", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := problems(t, write(t, files(tt.project)), "")
			if tt.want == "" {
				if len(got) > 0 {
					t.Errorf("unexpected problems:\n%s", strings.Join(got, "\n"))
				}
				return
			}
			if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, tt.want) }) {
				t.Errorf("want %q, got:\n%s", tt.want, strings.Join(got, "\n"))
			}
		})
	}
}

// TestFormerCalls: a key that names a task, as files called one before
// 0.2, says what to write instead, wherever a call was, at any level of
// the file, also when another file declares the name; and any other key is
// unknown.
func TestFormerCalls(t *testing.T) {
	const uses = " is called with uses: since 0.2; write uses: "
	log := "log" + uses + "log and its inputs in with:"
	build := "a.build" + uses + "a.build and its inputs in with:"
	fetch := "fetch" + uses + "fetch and its inputs in with:"
	tests := []struct {
		name, project, want string
	}{
		{"step", "tasks:\n  t:\n    steps:\n      - log: {msg: hi}\n", "tasks.t.steps[0].log: " + log},
		{"step of a plugin", "tasks:\n  t:\n    steps:\n      - a.build: {}\n", "tasks.t.steps[0].a.build: " + build},
		{"step by one name", "tasks:\n  t:\n    steps:\n      - fetch: {url: x}\n", "tasks.t.steps[0].fetch: " + fetch},
		{"step without inputs", "tasks:\n  t:\n    steps:\n      - a.build:\n", "tasks.t.steps[0].a.build: " + build},
		{"step of a block", "tasks:\n  t:\n    steps:\n      - block:\n          - run: [x]\n        rescue:\n          - opstruss.log: {msg: hi}\n",
			"tasks.t.steps[0].rescue[0].opstruss.log: opstruss.log" + uses + "opstruss.log"},
		{"task", "tasks:\n  t:\n    log: {msg: hi}\n", "tasks.t.log: " + log},
		{"task of a plugin", "tasks:\n  t:\n    a.build: {}\n", "tasks.t.a.build: " + build},
		{"task by one name", "tasks:\n  t:\n    fetch: {url: x}\n", "tasks.t.fetch: " + fetch},
		{"task named global", "tasks:\n  t:\n    global: {url: x}\n", "tasks.t.global: global" + uses + "global"},
		{"task of a unit", "units:\n  u:\n    run: [x]\n    tasks:\n      t:\n        log: {msg: hi}\n", "units.u.tasks.t.log: " + log},
		{"secret", "secrets:\n  s:\n    a.secret: {}\n", "secrets.s.a.secret: a.secret" + uses + "a.secret"},
		{"secret by one name", "secrets:\n  s:\n    fetch: {url: x}\n", "secrets.s.fetch: " + fetch},
		{"secret of a stack", "stacks:\n  dev:\n    secrets:\n      s:\n        a.secret: {}\n", "stacks.dev.secrets.s.a.secret: a.secret" + uses + "a.secret"},
		{"watch", "tasks:\n  t:\n    run: [x]\n    on:\n      watch:\n        command: {argv: [x]}\n",
			"tasks.t.on.watch.command: command is called in from: since 0.2; write from: {uses: command, with: {...}}"},
		{"watch in a list", "tasks:\n  t:\n    run: [x]\n    on:\n      watch:\n        - a.build: {}\n",
			"tasks.t.on.watch[0].a.build: a.build is called in from: since 0.2; write from: {uses: a.build, with: {...}}"},
		{"name in a later include", "include: [tasks.yaml, uses.yaml]\n", "tasks.yaml:3:5: tasks.t.later: later" + uses + "later"},
		{"root with a name of an include", "include: [names.yaml]\ntasks:\n  t:\n    steps:\n      - here: {url: x}\n", "tasks.t.steps[0].here: here" + uses + "here"},
		// uses and from were names that files gave, and are keys now.
		{"step named uses", "tasks:\n  t:\n    steps:\n      - uses: {url: x}\n", "tasks.t.steps[0].uses: uses" + uses + "uses"},
		{"task named uses", "tasks:\n  t:\n    uses: {url: x}\n", "tasks.t.uses: uses" + uses + "uses"},
		{"task named from", "tasks:\n  t:\n    from: {url: x}\n", "tasks.t.from: from" + uses + "from"},
		{"watch named from", "tasks:\n  t:\n    run: [x]\n    on:\n      watch:\n        from: {url: x, method: GET}\n",
			"tasks.t.on.watch.from: from is called in from: since 0.2; write from: {uses: from, with: {...}}"},
		{"no task", "tasks:\n  t:\n    steps:\n      - nope.x: {}\n", "tasks.t.steps[0].nope.x: unknown key"},
		{"outside a call", "units:\n  u:\n    run: [x]\n    log: {msg: hi}\n", "units.u.log: unknown key"},
	}
	for _, level := range []string{"", "opstruss: \"0.1\"\n", "opstruss: \"0.2\"\n"} {
		for _, tt := range tests {
			t.Run(tt.name+" "+level, func(t *testing.T) {
				got := problems(t, write(t, map[string]string{
					"opstruss.yaml":                  level + "name: app\nuses:\n  a: ./plugins/a\n  fetch: opstruss.http\n  global: opstruss.http\n  uses: opstruss.http\n  from: opstruss.http\n" + tt.project,
					"plugins/a/opstruss.plugin.yaml": "name: a\ntasks:\n  build:\n    run: [x]\n  secret:\n    run: [x]\n    outputs:\n      value: {}\n",
					"tasks.yaml":                     "tasks:\n  t:\n    later: {url: x}\n",
					"uses.yaml":                      "uses:\n  later: opstruss.http\n",
					"names.yaml":                     "uses:\n  here: opstruss.http\n",
				}), "")
				if len(got) != 1 || !strings.Contains(got[0], tt.want) {
					t.Errorf("want only %q, got:\n%s", tt.want, strings.Join(got, "\n"))
				}
			})
		}
	}
}

// TestUsesKeys checks which keys go with uses: where a task is called.
func TestUsesKeys(t *testing.T) {
	tests := []struct {
		name, project, want string
	}{
		{"every place", "secrets:\n  s: {uses: a.secret}\ntasks:\n  one: {uses: a.build}\n  t:\n    steps:\n      - {uses: a.build, dir: x, env: {A: b}, pass: [C], tty: true}\n" +
			"    on: {watch: {from: {uses: a.build}, with: {line: \"${{ event.line }}\"}}}\n    inputs: {line: {type: string}}\n", ""},
		{"alias named as a keyword", "uses: {a: ./plugins/a, retry: opstruss.log}\ntasks:\n  t:\n    steps:\n      - {uses: retry, with: {msg: hi}, retry: {attempts: 2}}\n", ""},
		{"alias named as a built-in task", "uses: {a: ./plugins/a, log: opstruss.http}\n", "uses.log: log is a built-in task; give the declaration another name"},
		{"task of the project", "tasks:\n  greet: {run: [x]}\n  t:\n    steps:\n      - uses: greet\n", "tasks.t.steps[0].uses: greet is a task of this project; call it with task: greet"},
		{"run and uses", "tasks:\n  t:\n    steps:\n      - {run: [x], uses: log, with: {msg: hi}}\n", "a step has exactly one of run, uses, task, or block"},
		{"uses and task", "tasks:\n  u: {run: [x]}\n  t:\n    steps:\n      - {task: u, uses: log, with: {msg: hi}}\n", "a step has exactly one of run, uses, task, or block"},
		{"uses and block", "tasks:\n  t:\n    steps:\n      - {block: [{run: [x]}], uses: log, with: {msg: hi}}\n", "a step has exactly one of run, uses, task, or block"},
		{"steps and uses", "tasks:\n  t:\n    steps: [{run: [x]}]\n    uses: log\n    with: {msg: hi}\n", "a task has exactly one of run, steps, or uses"},
		{"units with uses", "tasks:\n  t:\n    steps:\n      - {uses: log, with: {msg: hi}, units: [x]}\n", "tasks.t.steps[0].units: units is for task: steps"},
		{"with of a task alone", "tasks:\n  t:\n    run: [x]\n    with: {msg: hi}\n", "tasks.t.with: with gives the inputs of uses:, which is not here"},
		{"two sources of a secret", "secrets:\n  s: {sops: x.yaml, uses: a.secret}\n", "a secret has exactly one source"},
		{"two sources of a watch", "tasks:\n  t:\n    run: [x]\n    on: {watch: {paths: [x], from: {uses: a.build}}}\n", "a watch has exactly one source: unit, paths, or from"},
		{"watch of a built-in task", "tasks:\n  t:\n    run: [x]\n    on: {watch: {from: {uses: log, with: {msg: hi}}}}\n",
			"tasks.t.on.watch.from.uses: a watch source is a program that writes a line per event: command, or a task of a plugin"},
		{"input of a watch", "tasks:\n  t:\n    run: [x]\n    on: {watch: {from: {uses: a.build, with: {nope: 1}}}}\n", "tasks.t.on.watch.from.with.nope: a.build has no input nope"},
		{"input of a secret", "secrets:\n  s: {uses: a.secret, with: {nope: 1}}\n", "secrets.s.with.nope: a.secret has no input nope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			project := tt.project
			if !strings.HasPrefix(project, "uses:") {
				project = "uses: {a: ./plugins/a}\n" + project
			}
			got := problems(t, write(t, map[string]string{
				"opstruss.yaml":                  "opstruss: \"0.2\"\nname: app\n" + project,
				"plugins/a/opstruss.plugin.yaml": "name: a\ntasks:\n  build:\n    run: [x]\n  secret:\n    run: [x]\n    outputs:\n      value: {}\n",
			}), "")
			if tt.want == "" && len(got) > 0 || tt.want != "" && !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, tt.want) }) {
				t.Errorf("want %q, got:\n%s", tt.want, strings.Join(got, "\n"))
			}
		})
	}
}
