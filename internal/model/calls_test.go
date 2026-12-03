package model

import (
	"slices"
	"strings"
	"testing"
)

// TestStepCalls checks what a task: step and a call of a task give and
// which task they reach.
func TestStepCalls(t *testing.T) {
	files := func(project string) map[string]string {
		return map[string]string{
			"opstruss.yaml": "name: app\nuses:\n  x: ./plugins/x\n" + project,
			"plugins/x/opstruss.plugin.yaml": "name: x\ntasks:\n  get:\n    http: {url: http://127.0.0.1/a}\n" +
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
		{"builtin", read("    http: {url: http://127.0.0.1/a}\n", "body"), ""},
		{"builtin wrong", read("    http: {url: http://127.0.0.1/a}\n", "bdy"), "step a has no output bdy; it gives body"},
		{"set", read("    set: {v: 1}\n", "v"), ""},
		{"set wrong", read("    set: {v: 1}\n", "w"), "step a has no output w; it gives v"},
		{"plugin", read("    x.get: {}\n", "status"), ""},
		{"plugin wrong", read("    x.get: {}\n", "nope"), "step a has no output nope; it gives body"},
		{"plugin call", "tasks:\n  t:\n    steps:\n      - {id: b, x.get: {}}\n      - run: [x, \"${{ steps.b.outputs.body }}\"]\n", ""},
		// Only a task that is a command has flags.
		{"plugin input", "tasks:\n  t:\n    x.review: {event: approve}\n", ""},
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
