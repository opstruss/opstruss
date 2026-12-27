package model

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// TestSchemaMatchesStructs keeps the hand-written structs and the JSON
// Schema, the source of truth, on the same keys.
func TestSchemaMatchesStructs(t *testing.T) {
	project := readSchema(t, "project.json")
	plugin := readSchema(t, "plugin.json")
	catalog := readSchema(t, "catalog.json")
	defs := project["$defs"].(map[string]any)
	tests := []struct {
		name   string
		schema any
		typ    reflect.Type
		extra  []string // schema keys that a struct decodes by hand
	}{
		{"file", project, reflect.TypeFor[File](), nil},
		{"uses", pick(defs, "uses", "additionalProperties", "oneOf", 1), reflect.TypeFor[Uses](), nil},
		{"input", defs["input"], reflect.TypeFor[Input](), nil},
		{"output", defs["output"], reflect.TypeFor[Output](), nil},
		{"project output", pick(defs, "projectOutputs", "additionalProperties", "oneOf", 1), reflect.TypeFor[ProjectOutput](), nil},
		{"stack", defs["stack"], reflect.TypeFor[Stack](), nil},
		{"backend", pick(defs, "backend", "oneOf", 1), reflect.TypeFor[Backend](), nil},
		{"secret", defs["secret"], reflect.TypeFor[Secret](), nil},
		{"daemon", defs["daemon"], reflect.TypeFor[Daemon](), nil},
		{"mcp", pick(defs, "mcp", "oneOf", 1), reflect.TypeFor[MCP](), nil},
		{"unit", defs["unit"], reflect.TypeFor[Unit](), nil},
		{"ready", pick(defs, "unit", "properties", "ready"), reflect.TypeFor[Ready](), nil},
		{"task", defs["task"], reflect.TypeFor[Task](), nil},
		{"concurrency", pick(defs, "task", "properties", "concurrency", "oneOf", 1), reflect.TypeFor[Concurrency](), nil},
		{"step", defs["step"], reflect.TypeFor[Step](), nil},
		{"triggers", defs["triggers"], reflect.TypeFor[Triggers](), nil},
		{"schedule", pick(defs, "schedule", "oneOf", 1), reflect.TypeFor[Schedule](), nil},
		{"webhook", defs["webhook"], reflect.TypeFor[Webhook](), nil},
		{"signature", pick(defs, "webhook", "properties", "signature", "oneOf", 1), reflect.TypeFor[Signature](), nil},
		{"watch", defs["watch"], reflect.TypeFor[Watch](), nil},
		{"after", defs["after"], reflect.TypeFor[After](), nil},
		{"stdin", defs["stdin"], reflect.TypeFor[Stdin](), nil},
		{"stop", defs["stop"], reflect.TypeFor[Stop](), nil},
		{"retry", defs["retry"], reflect.TypeFor[Retry](), nil},
		{"move", pick(defs, "moved", "items"), reflect.TypeFor[Move](), nil},
		{"removed", pick(defs, "removed", "items"), reflect.TypeFor[Removed](), nil},
		{"plugin", plugin, reflect.TypeFor[Plugin](), nil},
		{"binary", pick(plugin, "properties", "bin", "additionalProperties", "additionalProperties"), reflect.TypeFor[Binary](), nil},
		{"plugin backend", pick(plugin, "properties", "backend"), reflect.TypeFor[PluginBackend](), nil},
		{"catalog", catalog, reflect.TypeFor[catalogFile](), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			props, _ := tt.schema.(map[string]any)["properties"].(map[string]any)
			want := slices.Sorted(maps.Keys(props))
			got := slices.Sorted(maps.Keys(jsonKeys(tt.typ)))
			got = slices.Sorted(slices.Values(append(got, tt.extra...)))
			if !slices.Equal(got, want) {
				t.Fatalf("struct keys %v, schema keys %v", got, want)
			}
		})
	}
}

// jsonKeys returns the keys that a struct type decodes.
func jsonKeys(t reflect.Type) map[string]bool {
	keys := map[string]bool{}
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name != "" && name != "-" {
			keys[name] = true
		}
	}
	return keys
}

func readSchema(t *testing.T, name string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "schema", name))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func pick(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			v = v.(map[string]any)[k]
		case int:
			v = v.([]any)[k]
		}
	}
	return v
}

// write makes a project from files and returns its directory.
func write(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// rewrite replaces the project's opstruss.yaml.
func rewrite(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "opstruss.yaml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// problems loads a project and returns its problems as text.
func problems(t *testing.T, dir, stack string) []string {
	t.Helper()
	_, err := Load(dir, stack)
	var probs Problems
	if !errors.As(err, &probs) {
		if err != nil {
			t.Fatal(err)
		}
		editorAccepts(t, dir)
		return nil
	}
	var out []string
	for _, p := range probs {
		out = append(out, p.String())
	}
	return out
}

func contains(t *testing.T, got []string, want string) {
	t.Helper()
	if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, want) }) {
		t.Fatalf("want a problem with %q, got:\n%s", want, strings.Join(got, "\n"))
	}
}

func TestLoad(t *testing.T) {
	dir := write(t, map[string]string{
		"opstruss.yaml": `
name: app
include: [tasks/*.yaml]
inputs:
  domain: {type: string, default: example.dev}
  replicas: {type: integer}
x-defaults: &defaults
  timeout: 10m
units:
  site:
    <<: *defaults
    run: [npm, run, build]
    on: not-a-trigger-here
`,
		"tasks/release.yaml": `
tasks:
  release:
    run: ./release.sh
`,
	})
	contains(t, problems(t, dir, ""), "opstruss.yaml:13:5: units.site.on: unknown key")

	rewrite(t, dir, `
name: app
include: [tasks/*.yaml]
on: x
ratio: 80.0
`)
	got := problems(t, dir, "")
	contains(t, got, "opstruss.yaml:4:1: on: unknown key")

	rewrite(t, dir, `
name: app
include: [tasks/*.yaml]
x-defaults: &defaults
  timeout: 10m
units:
  site:
    <<: *defaults
    run: [npm, run, build]
`)
	p, err := Load(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if p.StackName != DefaultStack || p.Units["site"].Timeout != "10m" || p.Tasks["release"].Run.Script != "./release.sh" {
		t.Fatalf("unexpected project: stack %q, timeout %q, release %+v", p.StackName, p.Units["site"].Timeout, p.Tasks["release"].Run)
	}
}

func TestDialect(t *testing.T) {
	tests := map[string]string{
		"name: app\nunits:\n  a:\n    run: !!str x\n": "opstruss.yaml:4:10: tag !!str is not allowed",
		"name: app\nname: other\n":                    `mapping key "name" already defined`,
		"name: app\n---\nname: two\n":                 "a file holds one document",
		"- a\n- b\n":                                  "the file is a mapping of keys",
		"":                                            "the file is empty",
		"name: app\ninputs:\n  n:\n    default: {1: x}\n": "key 1 is not a string",
	}
	for content, want := range tests {
		dir := write(t, map[string]string{"opstruss.yaml": content})
		contains(t, problems(t, dir, ""), want)
	}
}

func TestInclude(t *testing.T) {
	dir := write(t, map[string]string{
		"opstruss.yaml": "name: app\ninclude: [a.yaml, b.yaml, none/*.yaml]\n",
		"a.yaml":        "units:\n  web:\n    run: [a]\n",
		"b.yaml":        "units:\n  web:\n    run: [b]\nname: no\n",
	})
	got := problems(t, dir, "")
	contains(t, got, "b.yaml:4:1: name: unknown key")
	contains(t, got, "opstruss.yaml:2:27: include[2]: none/*.yaml matches no file")

	dir = write(t, map[string]string{
		"opstruss.yaml": "name: app\ninclude: [a.yaml, b.yaml]\n",
		"a.yaml":        "units:\n  web:\n    run: [a]\n",
		"b.yaml":        "units:\n  web:\n    run: [b]\n",
	})
	contains(t, problems(t, dir, ""), "b.yaml:2:3: units.web: unit web is also defined in a.yaml")
}

func TestStacks(t *testing.T) {
	dir := write(t, map[string]string{
		"opstruss.yaml": `
name: app
inputs:
  domain: {type: string}
daemon: {listen: 127.0.0.1:7878}
stacks:
  dev:
    with: {domain: example.dev}
  prod:
    with: {domain: example.com, region: eu}
    daemon: {listen: 127.0.0.1:7879}
    include: [prod/*.yaml]
`,
		"prod/units.yaml": "units:\n  backup:\n    run: [backup]\n",
	})
	if _, err := Load(dir, ""); err == nil || !strings.Contains(err.Error(), "choose one with --stack") {
		t.Fatalf("want a stack choice error, got %v", err)
	}
	if _, err := Load(dir, "qa"); err == nil || !strings.Contains(err.Error(), "no stack qa") {
		t.Fatalf("want an unknown stack error, got %v", err)
	}
	contains(t, problems(t, dir, "prod"), "opstruss.yaml:10:33: stacks.prod.with.region: the project has no input region")

	rewrite(t, dir, `
name: app
inputs:
  domain: {type: string}
daemon: {listen: 127.0.0.1:7878}
stacks:
  dev:
    with: {domain: example.dev}
  prod:
    with: {domain: example.com}
    daemon: {listen: 127.0.0.1:7879}
    include: [prod/*.yaml]
`)
	dev, err := Load(dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	prod, err := Load(dir, "prod")
	if err != nil {
		t.Fatal(err)
	}
	if dev.Units["backup"] != nil || prod.Units["backup"] == nil {
		t.Fatal("a stack's include files belong to that stack only")
	}
	if dev.Daemon.Listen != "127.0.0.1:7878" || prod.Daemon.Listen != "127.0.0.1:7879" {
		t.Fatalf("daemon: dev %s, prod %s", dev.Daemon.Listen, prod.Daemon.Listen)
	}
}

func TestRules(t *testing.T) {
	tests := []struct{ yaml, want string }{
		{"units:\n  a:\n    run: [x]\n", "name: a project needs a name"},
		{"name: app\nopstruss: \"1.2\"\n", "this file is for OpsTruss 1.2 or newer"},
		{"name: app\nunits:\n  a:\n    run: [x]\n    service: [y]\n", "a unit has exactly one of run, service, or uses"},
		{"name: app\nunits:\n  a:\n    run: [x]\n    restart: always\n", "restart is for service units"},
		{"name: app\nunits:\n  a:\n    run: echo ${{ inputs.x }}\n", "${{ }} is not allowed in a script"},
		{"name: app\nunits:\n  a:\n    run: echo $${{ x }}\n", ""},
		{"name: app\nunits:\n  a:\n    run: helm template --set n=${{ inputs.replicas }} x\n",
			`pass it through env: {REPLICAS: "${{ inputs.replicas }}"}, then write $REPLICAS in the script`},
		{"name: app\nunits:\n  a:\n    run: rclone copy a b/${{ stack }}\n", "write $OPSTRUSS_STACK for ${{ stack }}"},
		{"name: app\ninputs:\n  replicas: {type: integer}\nstacks:\n  prod:\n    with: {replicas: three}\n", "expected integer, got string"},
		{"name: app\ninputs:\n  replicas: {type: integer}\nstacks:\n  prod:\n    with: {replica: 3}\n", "no input replica; did you mean replicas?"},
		{"name: app\nstacks:\n  dev:\n    approval: auot\n", "did you mean auto?"},
		{"name: app\nunits:\n  a:\n    run: [x]\n    source: [y]\n", "unknown key; did you mean sources?"},
		{"name: app\ntasks:\n  t:\n    inputs:\n      dir: {type: string}\n    run: [x]\nunits:\n  a:\n    uses: t\n    with: {dirr: .}\n", "t has no input dirr; did you mean dir?"},
		{"name: app\ntasks:\n  t:\n    inputs:\n      args: {type: object, properties: {plan: {type: array}}}\n    run: [x]\nunits:\n  a:\n    uses: t\n    with: {args: {plann: []}}\n",
			"unknown key plann; did you mean plan?"},
		{"name: app\ntasks:\n  t:\n    inputs:\n      vars: {type: object}\n    run: [x]\nunits:\n  a:\n    uses: t\n    with: {vars: {anything: 1}}\n", ""},
		{"name: app\nunits:\n  a:\n    run: [x]\n    needs: [b]\n", "there is no unit b"},
		{"name: app\ntasks:\n  up:\n    run: [x]\n", "up is a built-in command or a standard task"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    steps: [{run: [y]}]\n", "a task has exactly one of run, steps, or uses"},
		{"name: app\ntasks:\n  t:\n    steps:\n      - run: [x]\n        when: x == 1\n", "when is an Ansible keyword; OpsTruss writes if"},
		{"name: app\ntasks:\n  t:\n    steps:\n      - run: [x]\n        with: {a: 1}\n", "with is for uses: and task: steps"},
		{"name: app\ntasks:\n  t:\n    steps:\n      - task: u\n        env: {A: b}\n", "a task: step passes data through with:"},
		{"name: app\ntasks:\n  t:\n    steps:\n      - id: a\n        run: [x]\n      - id: a\n        run: [y]\n", "step id a is used twice"},
		{"name: app\ntasks:\n  t:\n    steps:\n      - rescue: [{run: [x]}]\n", "rescue and always go with block"},
		{"name: app\ntasks:\n  t:\n    steps: [{run: [x]}]\n    rescue: [{run: [y]}]\n", "tasks.t.rescue: rescue and always go with block, in a step: steps: [{block: [...]"},
		{"name: app\nunits:\n  u:\n    run: [x]\n    tasks:\n      t:\n        steps: [{run: [x]}]\n        always: [{run: [y]}]\n", "units.u.tasks.t.always: rescue and always go with block"},
		{"name: app\ntasks:\n  t:\n    steps:\n      - run: [x]\n    outputs:\n      o: {type: string}\n", "an output of a task with steps has value:"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    needs: [n]\n  n:\n    inputs:\n      v: {type: string, required: true}\n    run: [y]\n", "task n needs input v"},
		{"name: app\nopstruss: \"0.2\"\ntasks:\n  t:\n    uses: http\n    with: {url: x}\n", ""},
		{"name: app\nopstruss: \"0.2\"\ntasks:\n  t:\n    uses: kv\n    with: {key: x}\n", ""},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {watch: {unit: web}}\n", "there is no unit web"},
		{"name: app\nunits:\n  web: {service: [x]}\ntasks:\n  t:\n    run: [x]\n    on: {watch: {unit: web, paths: [a], batch: 1s, debounce: 1s}}\n", "exactly one source"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {after: {task: nothing}}\n", "there is no task nothing"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {webhook: {path: /h, secret: s, signature: bearer}}\n", "the daemon needs daemon.listen"},
		{"name: app\ndaemon: {listen: '127.0.0.1:1'}\ntasks:\n  t:\n    run: [x]\n    on: {webhook: {path: /h, secret: '${{ event.body }}', signature: bearer}}\n", "event"},
		{"name: app\nopstruss: \"0.2\"\ndaemon: {listen: '127.0.0.1:1'}\nsecrets:\n  s: {from_env: S}\n  f: {sops: s.yaml, field: f}\ntasks:\n  t:\n    run: [x]\n    on: {webhook: {path: /h, secret: '${{ secrets.s + secrets.f }}', signature: bearer, if: '${{ secrets.s != \"\" }}'}}\n", ""},
		{"name: app\ndaemon: {listen: '127.0.0.1:1'}\nsecrets:\n  s: {run: [op, read, x]}\ntasks:\n  t:\n    run: [x]\n    on: {webhook: {path: /h, secret: '${{ secrets.s }}', signature: bearer}}\n", "a trigger reads only the secrets that sops and env hold, and s comes from a program"},
		{"name: app\nopstruss: \"0.2\"\nsecrets:\n  s: {run: [op, read, x]}\ntasks:\n  t:\n    run: [x]\n    on: {watch: {from: {uses: command, with: {argv: [x, '${{ secrets.s }}']}}}}\n", "and s comes from a program"},
		{"name: app\nsecrets:\n  s: {run: [op, read, x]}\nlocals:\n  l: '${{ secrets.s }}x'\ntasks:\n  t:\n    run: [x]\n    on: {schedule: {cron: '0 7 * * *', if: '${{ locals.l != \"\" }}'}}\n", "local l reads one that a program gives"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {every: 500ms}\n", "every is at least 1s"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {schedule: 'TZ=UTC 0 7 * * *'}\n", "write the time zone in timezone:, not in cron"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {schedule: '@every 1h'}\n", "write an interval in every:, not in cron"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {schedule: '0 25 * * *'}\n", "end of range (25) above maximum (23)"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {schedule: {cron: '0 7 * * *', timezone: Mars/Olympus}}\n", "Mars/Olympus is not a time zone"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {schedule: {cron: '0 7 * * *', if: '${{ steps.a.outputs }}'}}\n", "steps"},
		{"name: app\nuses:\n  d: ./plugins/d\n", "opstruss.yaml:3:3: uses.d: plugins/d does not exist"},
		{"name: app\nuses:\n  d: github.com/opstruss/catalog/d@../v1\n", "a remote source is"},
		{"name: app\nuses:\n  http: ./plugins/d\n", "http is a built-in task"},
		{"name: app\nuses:\n  d: github.com/other/d@v1\n", "automatic sources are restricted"},
		{"name: app\nuses:\n  d: github.com/opstruss/catalog/d\n", "a remote source is github.com/opstruss/catalog[/<path>]@<ref>"},
		{"name: app\ninputs:\n  token: {type: string, sensitive: true}\n", ""},
		{"name: app\ninputs:\n  token: {type: string, sensitive: true}\nlocals:\n  auth: Bearer ${{ inputs.token }}\nunits:\n  a:\n    run: [x]\n    env: {A: '${{ locals.auth }}'}\n", ""},
		{"name: app\ninputs:\n  token: {type: string, sensitive: true}\nlocals:\n  auth: Bearer ${{ inputs.token }}\nunits:\n  a:\n    run: [x, '${{ locals.auth }}']\n", "units.a.run: a sensitive value cannot be an item of argv"},
		{"name: app\ninputs:\n  token: {type: string, sensitive: true}\ntasks:\n  t:\n    run: [curl, '${{ inputs.token }}']\n", "tasks.t.run: a sensitive value cannot be an item of argv"},
		{"name: app\ninputs:\n  token: {type: string, sensitive: true}\nunits:\n  a:\n    uses: command\n    with: {argv: [curl, '${{ inputs.token }}']}\n", "units.a.with.argv: a sensitive value cannot be an item of argv"},
		{"name: app\ninputs:\n  token: {type: string, sensitive: true}\nunits:\n  a:\n    uses: command\n    with: {argv: [curl], stdin: {value: '${{ inputs.token }}'}}\n", ""},
		{"name: app\nopstruss: \"0.2\"\ntasks:\n  t:\n    inputs:\n      key: {type: string, sensitive: true}\n    steps:\n      - uses: command\n        with: {argv: ['${{ inputs.key }}']}\n      - run: [x]\n        env: {KEY: '${{ inputs.key }}'}\n", "tasks.t.steps[0].with.argv: a sensitive value cannot be an item of argv"},
		{"name: app\ntasks:\n  t:\n    inputs:\n      key: {type: string, sensitive: true}\n    run: [x]\n    env: {KEY: '${{ inputs.key }}'}\n    outputs:\n      o: {type: string, sensitive: true}\n", ""},
		{"name: app\noutputs:\n  o: {value: x, sensitive: true}\n", ""},
		{"name: app\ntasks:\n  t:\n    steps:\n      - run: [x]\n    outputs:\n      n: {type: integer, value: wrong}\n", "tasks.t.outputs.n.value: expected integer, got string"},
		{"name: app\ntasks:\n  t:\n    steps:\n      - run: [x]\n    outputs:\n      n: {type: integer, value: 3}\n      m: {type: integer, value: '${{ 1 + 2 }}'}\n", ""},
		{"name: app\nopstruss: \"0.2\"\nsecrets:\n  s: {from_env: S}\nunits:\n  a:\n    run: [x]\n    env: {A: '${{ secrets.s }}'}\n", ""},
		{"name: app\nopstruss: \"0.2\"\nsecrets:\n  s: {from_env: S, sops: a.yaml}\n", "a secret has exactly one source"},
		{"name: app\nopstruss: \"0.2\"\nsecrets:\n  s: {from_env: S, field: a}\n", "field: reads one field of a sops file"},
		{"name: app\nopstruss: \"0.2\"\nsecrets:\n  s: {from_env: S, pass: [X]}\n", "pass: is for the program of run or uses"},
		{"name: app\nsecrets:\n  s: {sops: a.yaml, dir: x}\n", "dir: and shell: are for run"},
		{"name: app\nsecrets:\n  s: {run: 'echo ${{ stack }}'}\n", "${{ }} is not allowed in a script"},
		{"name: app\nopstruss: \"0.2\"\nsecrets:\n  s: {uses: kv, with: {key: x}}\n", "a secret comes from a task of a plugin with the output value, and kv is not one"},
		{"name: app\nopstruss: \"0.2\"\nsecrets:\n  s: {sops: '${{ secrets.t }}.yaml'}\n  t: {from_env: T}\n", "secret sources cannot read secrets"},
		{"name: app\nsecrets:\n  s: {sops: '${{ opstruss.run }}.yaml'}\n", "secret sources read only facts known at plan"},
		{"name: app\ninputs:\n  t: {type: string, sensitive: true}\nsecrets:\n  s: {run: [op, '${{ inputs.t }}']}\n", "secrets.s.run: a sensitive value cannot be an item of argv"},
		{"name: app\nunits:\n  a:\n    run: [x]\n    env: {A: '${{ secrets.nope }}'}\n", "there is no secret nope"},
		{"name: app\nopstruss: \"0.2\"\nsecrets:\n  s: {from_env: S}\nunits:\n  a:\n    run: [x]\n    env: {A: '${{ toJSON(secrets) }}'}\n", "secrets are read by name"},
		{"name: app\nopstruss: \"0.2\"\ninputs:\n  k: {type: string, default: l}\nsecrets:\n  s: {from_env: S}\nlocals:\n  l: '${{ secrets.s }}'\nunits:\n  a:\n    run: [x]\n    if: ${{ locals[inputs.k] == 'x' }}\n", "if and for_each of a unit read locals by name, as locals.<name>, since a local reads a secret"},
		{"name: app\nopstruss: \"0.2\"\nsecrets:\n  s: {from_env: S}\nlocals:\n  l: '${{ secrets.s }}'\nunits:\n  a:\n    run: [x]\n    if: ${{ locals.l == 'x' }}\n", "if and for_each of a unit cannot read local l, which reads a secret"},
		{"name: app\nopstruss: \"0.2\"\nsecrets:\n  s: {from_env: S}\nlocals:\n  l: '${{ secrets.s }}'\n  m: '${{ locals.l }}-x'\noutputs:\n  o: ${{ locals.m }}\n", "project outputs cannot read local m, which reads a secret"},
		{"name: app\nopstruss: \"0.2\"\nsecrets:\n  s: {from_env: S}\nlocals:\n  l: '${{ secrets.s }}'\nunits:\n  a:\n    run: [x]\n    env: {A: '${{ locals.l }}'}\n", ""},
		{"name: app\nunits:\n  web:\n    run: [x]\nmoved:\n  - {from: web, to: site}\n", "web is still a unit"},
		{"name: app\nunits:\n  site:\n    run: [x]\nmoved:\n  - {from: old, to: new}\n", "there is no unit new"},
		{"name: app\nunits:\n  c:\n    run: [x]\nmoved:\n  - {from: a, to: b}\n  - {from: b, to: c}\n", ""},
		{"name: app\nunits:\n  a:\n    run: [x]\n    env: {OPSTRUSS_STACK: dev}\n", "opstruss.yaml:5:11: units.a.env.OPSTRUSS_STACK: OPSTRUSS_ and INPUT_ variables come from OpsTruss; env: cannot set them"},
		{"name: app\ntasks:\n  t:\n    steps:\n      - run: [x]\n        pass: [AWS_*, INPUT_TOKEN]\n", "pass: never passes them"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    pass: ['*']\n", ""},
		{"name: app\nunits:\n  a:\n    run: [x]\n    pass: [AWS_*, '*']\n", "opstruss.yaml:5:19: units.a.pass[1]: '*' makes every variable of the shell part of the digest and destroy context of the unit; name what the tool reads, such as AWS_* or TF_VAR_*"},
		{"name: app\nuses:\n  p:\n    source: ./p\n    pass: ['**']\n", "uses.p.pass[0]: '**' makes every variable of the shell part of the digest and destroy context of the units that use it"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    inputs:\n      log-level: {type: string}\n      log_level: {type: string}\n", "inputs log-level and log_level are both INPUT_LOG_LEVEL"},
		{"name: app\nunits:\n  a:\n    run: [x]\n    stop: {signal: SIGFOO}\n", "unknown signal SIGFOO"},
		{"name: app\nunits:\n  tool:\n    run: [x]\n", "tool is the directory where a plugin with state: tool keeps"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    stop: {signal: SIGTERM, grace: 5s}\n", ""},
		{"name: app\nunits:\n  a:\n    run: [x]\n    generates: [$OPSTRUSS_ARTIFACTS/hello.txt]\n",
			"opstruss.yaml:5:17: units.a.generates[0]: $OPSTRUSS_ARTIFACTS/hello.txt: paths are read as written, relative to the file of the unit, so $OPSTRUSS_ARTIFACTS is not expanded; write the result to a path of the project, such as dist/hello.txt"},
		{"name: app\nunits:\n  a:\n    run: [x]\n    sources: [src/**, '${HOME}/x']\n", "units.a.sources[1]: ${HOME}/x: paths are read as written, relative to the file of the unit, so ${HOME} is not expanded"},
		{"name: app\nunits:\n  a:\n    run: [x]\n    sources: [src/**, {exclude: '$x/**'}]\n", "units.a.sources[1].exclude: $x/**: "},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {watch: {paths: ['$VAULT/*.md']}}\n", "tasks.t.on.watch.paths[0]: $VAULT/*.md: paths are read as written, relative to the file of the task, so $VAULT is not expanded"},
		{"name: app\ninputs:\n  d: {type: string, default: x}\nunits:\n  a:\n    run: [x]\n    sources: [price$5.txt, a$, $$, b$/c]\n    generates: [dist/a$]\ntasks:\n  t:\n    run: [x]\n    on: {watch: {paths: ['${{ inputs.d }}/**']}}\n", ""},
		{"name: app\nunits:\n  a:\n    global: true\n    run: [x]\n    env: {S: \"${{ stack }}\"}\n", "global unit a reads stack"},
		{"name: app\nunits:\n  a:\n    global: true\n    run: [x]\n    needs: [b]\n  b:\n    run: [y]\n", "global unit a needs b, which is per stack"},
		{"name: app\nunits:\n  a:\n    global: true\n    run: [x]\n    env: {B: \"${{ units.b.outputs.o }}\"}\n  b:\n    run: [y]\n    outputs: {o: {from: stdout}}\n", "global unit a reads units.b, which is per stack"},
		{"name: app\nunits:\n  a:\n    global: true\n    service: [x]\n", "a global unit runs without the daemon of a stack, so it cannot be a service"},
		{"name: app\ninputs:\n  region: {type: string}\nstacks:\n  dev:\n    with: {region: eu}\nunits:\n  a:\n    global: true\n    run: [x]\n    env: {R: \"${{ inputs.region }}\"}\n", "global unit a reads inputs.region, which stack dev gives through with:"},
		{"name: app\nlocals:\n  l: ${{ stack }}-x\nunits:\n  a:\n    global: true\n    run: [x]\n    env: {L: \"${{ locals.l }}\"}\n", "global unit a reads local l, which reads stack"},
		{"name: app\nlocals:\n  l: ${{ inputs.owner }}\ninputs:\n  owner: {type: string, default: ops}\nunits:\n  a:\n    global: true\n    run: [x]\n    env: {L: \"${{ locals.l }}\"}\n", ""},
		{"name: app\nunits:\n  a:\n    run: [x]\n    tasks:\n      t:\n        global: true\n        run: [y]\n", "global: is for the tasks of a project"},
		{"name: app\ntasks:\n  t:\n    global: true\n    run: [x]\n    on: {every: 1m}\n", "a global task runs after other runs only, through after:; every runs in the daemon of a stack"},
		{"name: app\ntasks:\n  t:\n    global: true\n    steps:\n      - task: u\n  u:\n    run: [x]\n", "global task t calls task u, which is per stack"},
		{"name: app\nunits:\n  b:\n    run: [y]\ntasks:\n  t:\n    global: true\n    steps:\n      - task: up\n        units: [b]\n", "global task t names unit b, which is per stack"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {after: {task: init, outcome: any}}\n", "init is followed only once it succeeds"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    on: {after: {task: init}}\n", ""},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    env: {S: \"${{ event.stack }}\"}\n    on: {after: {task: up}}\n", ""},
		{"name: app\nopstruss: \"1.1\"\nunits:\n  a:\n    global: true\n    run: [x]\n", ""},
		{"name: app\nopstruss: \"0.3\"\n", "opstruss: this file is for OpsTruss 0.3 or newer; this OpsTruss reads files up to 0.2: upgrade OpsTruss"},
		{"name: app\nopstruss: \"1.2\"\n", "opstruss: this file is for OpsTruss 1.2 or newer; this OpsTruss reads files up to 0.2: upgrade OpsTruss"},
		// The level is read before a merge key or an alias, also one that
		// this version reads.
		{"name: app\n<<: {opstruss: \"9.9\"}\n", "opstruss.yaml:2:6: opstruss: write opstruss: at the top of the file itself, as opstruss: \"0.2\", not through a merge key or an alias: it is read before the rest of the file"},
		{"name: app\nx-l: &l {opstruss: \"0.2\"}\n<<: *l\n", "opstruss.yaml:2:10: opstruss: write opstruss: at the top of the file itself, as opstruss: \"0.2\", not through a merge key or an alias: it is read before the rest of the file"},
		{"name: app\nx-l: &l {opstruss: \"0.2\"}\n<<: [{x-a: 1}, *l]\n", "opstruss.yaml:2:10: opstruss: write opstruss: at the top of the file itself, as opstruss: \"0.2\", not through a merge key or an alias: it is read before the rest of the file"},
		{"name: app\nx-l: &l {opstruss: \"0.2\"}\nx-m: &m {<<: *l}\n<<: *m\n", "opstruss.yaml:2:10: opstruss: write opstruss: at the top of the file itself, as opstruss: \"0.2\", not through a merge key or an alias: it is read before the rest of the file"},
		{"name: app\nx-l: &l \"1.99\"\nopstruss: *l\nlater: 1\n", "opstruss.yaml:3:1: opstruss: write opstruss: at the top of the file itself, as opstruss: \"0.2\", not through a merge key or an alias: it is read before the rest of the file"},
		{"name: app\nx-l: &l opstruss\n*l : \"9.9\"\n", "opstruss.yaml:3:1: opstruss: write opstruss: at the top of the file itself, as opstruss: \"0.2\", not through a merge key or an alias: it is read before the rest of the file"},
		{"name: app\nx-l: &l {opstruss: \"9.9\", name: b}\nopstruss: &v \"0.2\"\n<<: *l\n", ""},
		{"x-n: &n {name: app}\nx-d: &d a unit\n<<: *n\nunits:\n  a: {run: [x], description: *d}\n", ""},
		{"name: app\nx-l: &l {<<: *l}\n<<: *l\n", "anchor 'l' value contains itself"},
		{"name: app\nopstruss: 0.2\n", "opstruss.yaml:2:1: opstruss: expected string, got number"},
	}
	for _, tt := range tests {
		dir := write(t, map[string]string{"opstruss.yaml": tt.yaml})
		got := problems(t, dir, "")
		if tt.want == "" {
			if len(got) > 0 {
				t.Errorf("%q: unexpected problems:\n%s", tt.yaml, strings.Join(got, "\n"))
			}
			continue
		}
		if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, tt.want) }) {
			t.Errorf("%q: want %q, got:\n%s", tt.yaml, tt.want, strings.Join(got, "\n"))
		}
	}
}

func TestResolveInputs(t *testing.T) {
	dir := write(t, map[string]string{"opstruss.yaml": `
opstruss: "0.2"
name: app
inputs:
  flag: {type: integer}
  stacked: {type: string}
  env: {type: boolean, from_env: APP_DEBUG}
  fallback: {type: array, default: [a]}
  absent: {type: string}
stacks:
  dev:
    with: {stacked: from-stack, flag: 1}
tasks:
  push:
    inputs:
      interval_s: {type: integer}
    run: "true"
`})
	p, err := Load(dir, "dev")
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"APP_DEBUG": "true"}
	got, err := p.ResolveInputs(map[string]string{"flag": "3"}, func(k string) (string, bool) { v, ok := env[k]; return v, ok }, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]InputValue{
		"flag":     {Value: int64(3), From: "--input"},
		"stacked":  {Value: "from-stack", From: "stack"},
		"env":      {Value: true, From: "env"},
		"fallback": {Value: []any{"a"}, From: "default"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
	if _, err := p.ResolveInputs(map[string]string{"flag": "x"}, nil, nil); err == nil || !strings.Contains(err.Error(), `--input flag: "x" is not an integer`) {
		t.Fatalf("want a parse error, got %v", err)
	}
	if _, err := p.ResolveInputs(map[string]string{"nope": "1"}, nil, nil); err == nil || strings.Contains(err.Error(), "task") {
		t.Fatalf("want an unknown input error without a task, got %v", err)
	}
	// an input of a task is a flag of the task
	if _, err := p.ResolveInputs(map[string]string{"interval_s": "5"}, nil, nil); err == nil || err.Error() != "--input interval_s: the project has no input interval_s; task push takes it as --interval-s" {
		t.Fatalf("want the flag of the task, got %v", err)
	}
}

func TestReferences(t *testing.T) {
	tests := []struct{ yaml, want string }{
		{"name: app\nunits:\n  a:\n    run: [x, \"${{ units.b.outputs.u }}\"]\n", "there is no unit b"},
		{"name: app\nunits:\n  b:\n    run: [y]\n    outputs: {u: {from: stdout}}\n  a:\n    run: [x, \"${{ units.b.outputs.nope }}\"]\n", "unit b has no output nope"},
		{"name: app\nunits:\n  web:\n    service: [y]\ntasks:\n  t:\n    run: [x, \"${{ units.web.outputs.exited }}\"]\n",
			"unit web is a service, which has no outputs; a step with task: status gives its state, pid, since, restarts, exit_code, exited, and next, as steps.<id>.units['web'].outputs.exited"},
		{"name: app\nunits:\n  web:\n    service: [y]\ntasks:\n  t:\n    run: [x, \"${{ units.web.outputs.url }}\"]\n",
			"unit web is a service, which has no outputs; a step with task: status gives its state, pid, since, restarts, exit_code, exited, and next (in"},
		{"name: app\nunits:\n  a:\n    run: [x, \"${{ units.b.outputs.u }}\"]\n  b:\n    run: [y, \"${{ units.a.outputs.u }}\"]\n    outputs: {u: {}}\n", "units a → b → a form a cycle"},
		{"name: app\nunits:\n  a:\n    run: [x, \"${{ event.body }}\"]\n", "a unit cannot read event"},
		{"name: app\nunits:\n  a:\n    run: [x, \"${{ opstruss.cwd }}\"]\n", "a unit cannot read opstruss.cwd"},
		{"name: app\nunits:\n  a:\n    run: [x]\n    if: opstruss.time > timestamp('2026-01-01T00:00:00Z')\n", "read only facts known at plan"},
		{"name: app\nunits:\n  a:\n    run: [x, \"${{ each.key }}\"]\n", "each is only in something with for_each"},
		{"name: app\ntasks:\n  t:\n    steps:\n      - run: [x, \"${{ steps.b.outputs.stdout }}\"]\n      - id: b\n        run: [y]\n", "there is no step b before this one"},
		{"name: app\ntasks:\n  t:\n    steps:\n      - id: b\n        block: [{run: [x, \"${{ steps.b.outcome }}\"]}]\n", "there is no step b before this one"},
		{"name: app\ntasks:\n  t:\n    steps:\n      - id: b\n        block: [{run: [x]}]\n        always: [{run: [y, \"${{ steps.b.outcome }}\"]}]\n", ""},
		{"name: app\nopstruss: \"0.2\"\ntasks:\n  t:\n    steps:\n      - uses: assert\n        with: {that: steps.nope.changed}\n", "there is no step nope before this one"},
		{"name: app\ntasks:\n  n:\n    run: [y]\n  t:\n    run: [x, \"${{ tasks.n.outputs.stdout }}\"]\n", "tasks.n is read through needs"},
		{"name: app\ntasks:\n  t:\n    run: [x]\n    if: outputs.exit_code == 0\n", "a task cannot read outputs"},
		{"name: app\ntasks:\n  t:\n    run: [x, \"${{ kv('k') }}\"]\n", ""},
		{"name: app\nlocals:\n  l1: ${{ locals.l2 }}\n  l2: ${{ locals.l1 }}\n", "locals l1 → l2 → l1 form a cycle"},
		{"name: app\ntasks:\n  t:\n    steps: [{task: u}]\n  u:\n    run: [x]\n    needs: [t]\n", "tasks t → u → t form a cycle"},
		{"name: app\ntasks:\n  t:\n    steps: [{task: nope}]\n", "there is no task nope"},
		{"name: app\nunits:\n  a:\n    run: [x, \"${{ inputs.nope }}\"]\n", "there is no input nope"},
		{"name: app\nunits:\n  a:\n    run: [x, \"${{ inputs. }}\"]\n", "Syntax error"},
		// What may be read, where.
		{"name: app\ninputs:\n  targets: {type: array, default: [docker, lxc]}\nunits:\n  b:\n    run: [y]\n    outputs: {u: {from: stdout}}\n  a:\n    run: [x, \"${{ each.value }}\", \"${{ units.b.outputs.u }}\"]\n    for_each: ${{ inputs.targets }}\n    if: each.key != 'vm' && opstruss.os == 'linux'\n", ""},
		{"name: app\ntasks:\n  n:\n    run: [y]\n  t:\n    needs: [n]\n    steps:\n      - id: a\n        run: [x, \"${{ tasks.n.outputs.stdout }}\"]\n        failed_when: outputs.exit_code > 1\n      - run: [x, \"${{ steps.a.outputs.stdout }}\", \"${{ event.time }}\"]\n", ""},
	}
	for _, tt := range tests {
		dir := write(t, map[string]string{"opstruss.yaml": tt.yaml})
		got := problems(t, dir, "")
		if tt.want == "" {
			if len(got) > 0 {
				t.Errorf("%q: unexpected problems:\n%s", tt.yaml, strings.Join(got, "\n"))
			}
			continue
		}
		if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, tt.want) }) {
			t.Errorf("%q: want %q, got:\n%s", tt.yaml, tt.want, strings.Join(got, "\n"))
		}
	}
}

func TestOrderAndLocals(t *testing.T) {
	dir := write(t, map[string]string{
		"opstruss.yaml": `
name: app
include: [more/units.yaml]
inputs:
  domain: {type: string, default: example.dev}
locals:
  prefix: ${{ opstruss.project }}-${{ stack }}
  host: ${{ locals.prefix }}.${{ inputs.domain }}
  later: ${{ kv('last') }}
units:
  web:
    run: [deploy]
    needs: [dns]
  db:
    run: [db]
    outputs: {url: {from: stdout}}
`,
		"more/units.yaml": "units:\n  dns:\n    run: [dns, \"${{ units.db.outputs.url }}\"]\nlocals:\n  ca: ${{ file('ca.pem') }}\n",
		"more/ca.pem":     "CERT",
	})
	p, err := Load(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"db", "dns", "web"}; !slices.Equal(p.Order, want) {
		t.Fatalf("order %v, want %v", p.Order, want)
	}
	locals, err := p.EvalLocals(map[string]any{"domain": "example.dev"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Without a reader, a local that reads kv() stays as written.
	want := map[string]any{"prefix": "app-default", "host": "app-default.example.dev", "ca": "CERT", "later": "${{ kv('last') }}"}
	if !reflect.DeepEqual(locals, want) {
		t.Fatalf("locals %v, want %v", locals, want)
	}
	locals, err = p.EvalLocals(map[string]any{"domain": "example.dev"}, func(string) (any, error) { return int64(9), nil }, nil)
	if err != nil || locals["later"] != int64(9) {
		t.Fatalf("later = %v, %v", locals["later"], err)
	}
}

func TestUses(t *testing.T) {
	plugin := "name: a\ninputs:\n  file: {type: string, required: true}\ntasks:\n  up:\n    run: [./up.sh]\n  exec:\n    run: [./exec.sh]\n  build:\n    inputs:\n      tag: {type: string}\n    run: [./build.sh]\n"
	files := func(project string, more ...string) map[string]string {
		m := map[string]string{"opstruss.yaml": "name: app\nopstruss: \"0.2\"\nuses:\n  a: ./plugins/a\n  fetch: opstruss.http\n" + project,
			"plugins/a/opstruss.plugin.yaml": plugin}
		for i := 0; i+1 < len(more); i += 2 {
			m[more[i]] = more[i+1]
		}
		return m
	}
	gh := func(tasks string) []string {
		return []string{"plugins/gh/opstruss.plugin.yaml", "name: gh\nopstruss: \"0.2\"\ninputs:\n  repo: {type: string}\ntasks:\n" + tasks}
	}
	tests := []struct {
		files map[string]string
		want  string
	}{
		// what a unit uses
		{files("units:\n  db:\n    uses: a\n    with: {file: x.yaml}\n"), ""},
		{files("units:\n  db:\n    uses: ./plugins/a\n    with: {file: x.yaml}\n"), ""},
		{files("units:\n  img:\n    uses: a.build\n    with: {file: x, tag: v1}\n"), ""},
		{files("units:\n  img:\n    uses: build\ntasks:\n  build:\n    run: [x]\n"), ""},
		{files("units:\n  img:\n    uses: build\ntasks:\n  build:\n    steps:\n      - task: up\n"), "task build runs task: up, so a unit that uses it would run units at its own turn"},
		{files("units:\n  img:\n    uses: build\ntasks:\n  build:\n    run: [x, \"${{ opstruss.state_key }}\"]\n  other:\n    run: [x, \"${{ opstruss.reason }}\"]\n"), "tasks.other.run: opstruss.reason is only in a task that a unit uses"},
		{files("units:\n  db:\n    uses: nope\n"), "opstruss.yaml:8:5: units.db.uses: there is no plugin, component, or task nope"},
		{files("units:\n  db:\n    uses: a.up\n"), "a.up runs through a unit that uses a; write uses: a"},
		{files("units:\n  db:\n    uses: a.x.y\n"), "names of three parts or more are reserved"},
		{files("units:\n  db:\n    uses: b.x\n"), "uses: declares no b"},
		{files("units:\n  db:\n    uses: a\n"), "a needs input file"},
		{files("units:\n  db:\n    uses: a\n    with: {file: x, nope: 1}\n"), "units.db.with.nope: a has no input nope"},
		{files("units:\n  db:\n    run: [x]\n    with: {file: x}\n"), "with is for units that use a plugin, task, or component"},
		{files("units:\n  db:\n    uses: a\n    with: {file: 42}\n"), "units.db.with.file: expected string, got integer"},
		{files("units:\n  db:\n    uses: a\n    with: {file: \"${{ 'x' }}\"}\n"), ""},
		{files("tasks:\n  t:\n    uses: kv\n    with: {key: qa/greeting}\n"), `tasks.t.with.key: kv key "qa/greeting" takes lower-case letters`},
		{files("tasks:\n  t:\n    uses: kv\n    with: {key: \"qa-${{ 'x' }}\"}\n"), ""},
		{files("tasks:\n  t:\n    uses: http\n    with: {url: x, method: 7}\n"), "tasks.t.with.method: expected string, got integer"},
		{files("  gh: ./plugins/gh\nunits:\n  db:\n    uses: gh\n", gh("  comment:\n    run: [x]\n")...), "plugin gh has no up, so a unit uses one of its tasks, as uses: gh.<task>"},
		// calls of tasks by name
		{files("tasks:\n  t:\n    steps:\n      - uses: fetch\n        with: {url: x}\n      - uses: http\n        with: {url: x}\n      - uses: opstruss.log\n        with: {msg: hi}\n      - uses: a.build\n        with: {file: x}\n"), ""},
		{files("tasks:\n  t:\n    uses: command\n    with: {script: \"echo ${{ inputs.x }}\"}\n"), "script is taken as written; ${{ }} is not allowed in it"},
		{files("tasks:\n  t:\n    uses: nope\n"), "tasks.t.uses: there is no task nope"},
		{files("tasks:\n  t:\n    uses: http\n    with: {bogus: 1}\n"), "tasks.t.with.bogus: http has no input bogus"},
		{files("tasks:\n  t:\n    uses: http\n"), "tasks.t.uses: http needs input url"},
		{files("tasks:\n  t:\n    uses: a.up\n"), "a.up runs only through a unit: write uses: a in a unit, then opstruss up <unit> or task: up"},
		{files("tasks:\n  t:\n    uses: a.exec\n"), "a.exec is a hook that only opstruss exec calls"},
		{files("tasks:\n  t:\n    uses: a\n"), "a is not a task; call a task of it, as a.<task>"},
		{files("tasks:\n  t:\n    uses: t2\n  t2:\n    run: [x]\n"), "t2 is a task of this project; call it in a step: steps: [{task: t2}]"},
		{files("tasks:\n  t:\n    steps:\n      - uses: http\n        with: {url: \"${{ inputs.nope }}\"}\n"), "there is no input nope"},
		// declarations
		{files("  b:\n    source: ./plugins/a\n    with: {tag: v1, nope: 1}\n"), "uses.b.with.nope: b has no input nope"},
		{files("units:\n  box:\n    uses: a.box\n", "plugins/a/components/box/opstruss.yaml", "name: box\n"), "units.box.uses: a has no task box"},
		{files("  infra: ./vendor/infra\nunits:\n  dns:\n    uses: infra.dns\n", "vendor/infra/dns/opstruss.yaml", "name: dns\n"), ""},
		{files("  infra: ./vendor/infra\nunits:\n  dns:\n    uses: infra.dns\n", "vendor/infra/components/dns/opstruss.yaml", "name: dns\n"),
			"units.dns.uses: infra has no package dns; components/dns has a manifest: add packages: [components/*] to opstruss.catalog.yaml"},
		{files("  empty: ./vendor/empty\nunits:\n  e:\n    uses: empty.x\n", "vendor/empty/README.md", "x"), "empty has no package x; vendor/empty has no subdirectory with opstruss.plugin.yaml or opstruss.yaml"},
		{files("  empty: ./vendor/empty\nunits:\n  e:\n    uses: empty\n", "vendor/empty/README.md", "x"), "empty is a catalog, as it has no opstruss.plugin.yaml or opstruss.yaml; a unit uses one of its packages, as uses: empty.<package>"},
		// the rules of a plugin file
		{files("  gh: ./plugins/gh\n", gh("  up:\n    steps:\n      - run: [x]\n")...), "tasks.up: up of a plugin runs one program, written as run"},
		{files("  gh: ./plugins/gh\n", gh("  status:\n    run: [x]\n")...), "plugins/gh/opstruss.plugin.yaml:6:3: tasks.status: status runs only through a unit"},
		{files("  gh: ./plugins/gh\n", gh("  migrate:\n    run: [x]\n")...), "migrate is reserved"},
		{files("  gh: ./plugins/gh\n", gh("  c:\n    run: [x]\n    pass: [GH_TOKEN]\n")...), "tasks.c.pass: a plugin asks for variables in pass: at the top of opstruss.plugin.yaml, not in a task"},
		{files("  gh: ./plugins/gh\n", gh("  c:\n    inputs:\n      repo: {type: string}\n    run: [x]\n")...), "repo is an input of the plugin already"},
		{files("  gh: ./plugins/gh\n", gh("  c:\n    needs: [d]\n    run: [x]\n  d:\n    run: [y]\n")...), "needs is for the tasks of a project"},
		{files("  gh: ./plugins/gh\n", gh("  c:\n    steps:\n      - task: d\n  d:\n    run: [y]\n")...), "a plugin task calls no task"},
		{files("  gh: ./plugins/gh\n", gh("  c:\n    approval: auto\n    run: [x]\n")...), "approval: auto is for the project to choose"},
		{files("  gh: ./plugins/gh\n", gh("  c:\n    run: [x, \"${{ units.db.outputs.x }}\"]\n")...), "a plugin task cannot read units"},
		{files("  gh: ./plugins/gh\n", gh("  c:\n    steps:\n      - uses: a.build\n")...), "a plugin task calls only built-in tasks"},
		{files("  gh: ./plugins/gh\n", gh("  c:\n    steps:\n      - uses: http\n        with: {url: \"${{ inputs.repo }}\"}\n        failed_when: outputs.status == 404\n")...), ""},
		{files("  gh: ./plugins/gh\n", "plugins/gh/opstruss.plugin.yaml", "name: gh\nopstruss: \"0.2\"\ninputs:\n  token: {type: string, from_env: GH_TOKEN}\n"), "from_env: of an input is for the files of the project"},
		{files("  gh: ./plugins/gh\n", "plugins/gh/opstruss.plugin.yaml", "name: gh\ninputs:\n  force: {type: boolean}\ntasks:\n  up:\n    run: [x]\n"), "force is an argument of the tasks of a unit"},
		{files("  gh: ./plugins/gh\n", "plugins/gh/opstruss.plugin.yaml", "name: gh\nopstruss: \"0.2\"\npass: ['*', AWS_*, GH_TOKEN]\n"), ""},
		{files("  gh: ./plugins/gh\n", "plugins/gh/opstruss.plugin.yaml", "name: gh\nopstruss: \"0.2\"\npass: [OPSTRUSS_*]\n"), "pass[0]: OPSTRUSS_ and INPUT_ variables come from OpsTruss; a plugin cannot ask for them"},
	}
	for _, tt := range tests {
		got := problems(t, write(t, tt.files), "")
		if tt.want == "" {
			if len(got) > 0 {
				t.Errorf("%q: unexpected problems:\n%s", tt.files["opstruss.yaml"], strings.Join(got, "\n"))
			}
			continue
		}
		if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, tt.want) }) {
			t.Errorf("%q: want %q, got:\n%s", tt.files["opstruss.yaml"], tt.want, strings.Join(got, "\n"))
		}
	}
}

func TestBrokenPlugin(t *testing.T) {
	// The problems of a plugin file are reported in it, not again where
	// the plugin is used.
	got := problems(t, write(t, map[string]string{
		"opstruss.yaml":                  "name: app\nopstruss: \"0.2\"\nuses:\n  a: ./plugins/a\nunits:\n  db:\n    uses: a\ntasks:\n  t:\n    uses: a.build\n",
		"plugins/a/opstruss.plugin.yaml": "name: a\ntasks:\n  up:\n    run: [true]\n",
	}), "")
	if len(got) != 1 || !strings.HasPrefix(got[0], "plugins/a/opstruss.plugin.yaml:4:11:") {
		t.Errorf("got:\n%s", strings.Join(got, "\n"))
	}
	// So is a declaration that fails.
	for _, src := range []string{"/abs/plugins/a", "opstruss.nope", "./plugins/none"} {
		got := problems(t, write(t, map[string]string{
			"opstruss.yaml": "name: app\nopstruss: \"0.2\"\nuses:\n  a: " + src + "\nunits:\n  db:\n    uses: a\ntasks:\n  t:\n    uses: a.build\n",
		}), "")
		if len(got) != 1 || !strings.Contains(got[0], " uses.a: ") {
			t.Errorf("uses: {a: %s}: got:\n%s", src, strings.Join(got, "\n"))
		}
	}
}

func TestBuiltins(t *testing.T) {
	for _, name := range BuiltinTasks {
		if Builtin(name) == nil {
			t.Errorf("builtin.yaml has no task %s", name)
		}
	}
	if n := len(builtins()); n != len(BuiltinTasks) {
		t.Errorf("builtin.yaml has %d tasks, BuiltinTasks %d", n, len(BuiltinTasks))
	}
}

func TestComponents(t *testing.T) {
	site := "inputs:\n  region: {type: string, required: true}\n  app_url: {type: string}\noutputs:\n  db: ${{ units.db.outputs.url }}\n" +
		"units:\n  db:\n    run: [x]\n    outputs: {url: {}}\n    timeout: 1m\n  web:\n    run: [y, \"${{ inputs.app_url }}\"]\n    approval: auto\n    pass: [B]\n"
	dir := write(t, map[string]string{
		"opstruss.yaml": "name: app\nunits:\n  site:\n    uses: ./components/site\n    with: {region: eu, app_url: \"${{ units.app.outputs.url }}\"}\n" +
			"    approval: ask\n    protect: true\n    timeout: 5m\n    pass: [A]\n" +
			"  app:\n    run: [z, \"${{ units.site.outputs.db }}\"]\n    outputs: {url: {}}\n",
		"components/site/opstruss.yaml": site,
	})
	p, err := Load(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	// Through the component, app reads db and web reads app: no cycle.
	if want := []string{"site/db", "app", "site/web"}; !slices.Equal(p.Order, want) {
		t.Errorf("order %v, want %v", p.Order, want)
	}
	if got := p.Deps["site/web"]; !slices.Equal(got, []string{"app"}) {
		t.Errorf("site/web depends on %v", got)
	}
	db, web := p.Nodes["site/db"].Def(), p.Nodes["site/web"].Def()
	if !db.Protect || !web.Protect {
		t.Error("protect of the component unit reaches the units inside")
	}
	if db.Approval != "ask" || web.Approval != "ask" {
		t.Errorf("approval %q and %q; ask of the component unit wins", db.Approval, web.Approval)
	}
	if db.Timeout != "1m" || web.Timeout != "5m" {
		t.Errorf("timeout %q and %q; the unit's own, then the component unit's", db.Timeout, web.Timeout)
	}
	if !slices.Equal(web.Pass, []string{"B", "A"}) {
		t.Errorf("pass %v", web.Pass)
	}
	if n := p.NodeAt("site[eu]/db"); n == nil || n.Path != "site/db" {
		t.Errorf("NodeAt gives %v", n)
	}

	comp := func(project, component string) []string {
		return problems(t, write(t, map[string]string{"opstruss.yaml": "name: app\nunits:\n" + project,
			"components/c/opstruss.yaml": component}), "")
	}
	use := "  c:\n    uses: ./components/c\n"
	tests := []struct {
		project, component, want string
	}{
		{use, "inputs:\n  n: {type: string, required: true}\n", "opstruss.yaml:4:5: units.c.uses: ./components/c needs input n"},
		{use + "    with: {nope: 1}\n", "units: {}\n", "units.c.with.nope: ./components/c has no input nope"},
		{use + "    dir: ./x\n", "units: {}\n", "dir is not for a unit that uses a component"},
		{use + "    tasks:\n      t: {run: [x]}\n", "units: {}\n", "a unit that uses a component has the component's tasks"},
		{use + "    retry: {attempts: 2, until: outputs.ok}\n", "units: {}\n", "retry.until judges the outputs of one program"},
		{use, "secrets:\n  s: {sops: s.yaml}\nunits:\n  x:\n    run: [echo, \"${{ secrets.s }}\"]\n", "components/c/opstruss.yaml:5:5: units.x.run: a component reads no secrets"},
		{use, "units:\n  x:\n    uses: ../c\n", "components/c uses itself"},
		{use, "inputs:\n  n: {type: string}\ntasks:\n  t:\n    inputs:\n      n: {type: string}\n    run: [x]\n", "n is an input of the component already"},
		{use, "tasks:\n  t:\n    on: {every: 1h}\n    run: [x]\n", "on: is only in project tasks"},
		{use + "tasks:\n  all:\n    steps:\n      - task: nope\n", "tasks:\n  check: {run: [x]}\n", "there is no task nope"},
		{use, "moved:\n  - from: b\n    to: b2\nunits:\n  b: {run: [x]}\n  b2: {run: [x]}\n", "b is still a unit"},
		{use, "removed:\n  - from: b\n    destroy: true\nunits:\n  b: {run: [x]}\n", "b is still a unit; removed:"},
		{use, "units:\n  x:\n    run: [\"${{ units.y.outputs.v }}\"]\n", "there is no unit y"},
		{use + "  d:\n    run: [\"${{ units.c.outputs.nope }}\"]\n", "outputs:\n  v: \"1\"\n", "unit c has no output nope"},
		{use + "  d:\n    run: [x]\nmoved:\n  - from: c/x\n    to: d\n", "units:\n  x: {run: [x]}\n", "c/x is still a unit"},
	}
	for _, tt := range tests {
		got := comp(tt.project, tt.component)
		if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, tt.want) }) {
			t.Errorf("%q with %q: want %q, got:\n%s", tt.project, tt.component, tt.want, strings.Join(got, "\n"))
		}
	}
	// The task of an instance is a task of the units, which a project task
	// calls by name; an internal one is not.
	if got := comp(use+"tasks:\n  all:\n    steps:\n      - task: check\n", "tasks:\n  check: {run: [x]}\n"); len(got) > 0 {
		t.Errorf("unexpected problems:\n%s", strings.Join(got, "\n"))
	}
	got := comp(use+"tasks:\n  all:\n    steps:\n      - task: help\n", "tasks:\n  help: {internal: true, run: [x]}\n")
	contains(t, got, "there is no task help")
}
