---
title: opstruss.yaml
---

<!-- Written by go run ./internal/docgen; edit the source, not this page. -->

::: v-pre

# opstruss.yaml

An OpsTruss project, or a component when used through uses:.

Keys that start with x- are left for your own use.

| Key | Type | Description |
|---|---|---|
| `name` | string | The name of the project: lowercase letters, digits, - and \_, starting with a letter. |
| `description` | string | What the project is for. |
| `opstruss` | string | The oldest OpsTruss version that reads this file, as MAJOR.MINOR. |
| `include` | list of string | Files merged into the project, as globs relative to this file. |
| `uses` | map of string or [Uses](#uses) | Plugins, components, and catalogs that the project uses, by the name it calls them. |
| `inputs` | map of [Input](#input) | Inputs of the project, which stacks, --input, or a prompt give. |
| `locals` | object | Named values computed from inputs and other locals, read as locals.&lt;name&gt;. |
| `outputs` | map of string or [Project outputs](#project-outputs) | Outputs of the project, which opstruss outputs prints and a project that uses it as a component reads. They are evaluated when read, from the stored outputs of the units and the inputs of that command; an output that reads inputs or locals needs the same --input as the up. |
| `stacks` | map of [Stack](#stack) | The stacks of the project: copies of its units, each with its inputs and its own state. |
| `backend` | `local` or [Backend](#backend) | Where the state of the stacks and of the global scope is kept: local, in .opstruss/state/, or a plugin backend. |
| `secrets` | map of [Secret](#secret) | Secrets of the project, read as secrets.&lt;name&gt; and hidden in what OpsTruss writes. |
| `encryption_keys` | list of string or [Encryption keys](#encryption-keys) | What opens the data key of each stack, which encrypts sensitive values in the state. |
| `daemon` | [Daemon](#daemon) | Settings of the daemon of each stack. |
| `mcp` | `false` or [MCP](#mcp) | Reserved for opstruss mcp, which a later version brings; not supported in this version, which refuses it. |
| `units` | map of [Unit](#unit) | The units of the project, which up brings up and destroy takes away. |
| `tasks` | map of [Task](#task) | The tasks of the project, each also a command of opstruss. |
| `moved` | list of [Moved](#moved) | Units that changed address, so that their records move rather than being destroyed. |
| `removed` | list of [Removed](#removed) | Units gone from the files, and whether destroy takes away what they made or their records are forgotten. |

## Include file {#include-file}

A file merged into a project through include:.

| Key | Type | Description |
|---|---|---|
| `uses` | map of string or [Uses](#uses) | What a project uses, by name: a source, or an object with source and what every use of it gets. |
| `inputs` | map of [Input](#input) | Inputs by name. |
| `locals` | object | Named values, each an expression, read as locals.&lt;name&gt;. |
| `secrets` | map of [Secret](#secret) | Secrets by name. |
| `units` | map of [Unit](#unit) | Units by name. |
| `tasks` | map of [Task](#task) | Tasks by name. |
| `moved` | list of [Moved](#moved) | Addresses that changed, from the old to the new. |
| `removed` | list of [Removed](#removed) | Units gone from the files. |

## Env {#env}

Variables set for programs: a value, or {file: &lt;value&gt;} to write the value to a file and set the variable to its path.

| Key | Type | Description |
|---|---|---|
| `file` (required) | string | The value, written to a file whose path the variable gets. |

## Stdin {#stdin}

What a program reads on its standard input.

| Key | Type | Description |
|---|---|---|
| `value` (required) | any | The value: text, or data that format writes. |
| `format` | one of `text`, `json`, `yaml`, `lines`, `dotenv` | How the value is written; text by default. |

## Paths {#paths}

Paths and globs relative to this file, read as written, without shell variables; {exclude: &lt;glob&gt;} leaves files out of those before it.

| Key | Type | Description |
|---|---|---|
| `exclude` (required) | string | A glob of files to leave out of the patterns before it. |

## Retry {#retry}

Running a program again when it fails.

| Key | Type | Description |
|---|---|---|
| `attempts` (required) | integer | How many times the program runs at most, the first one included. |
| `delay` | string | The wait before the second attempt. |
| `backoff` | number | What each wait is multiplied by for the next one. |
| `until` | string or boolean | A condition on the outputs that ends the attempts when true. |

## Stop {#stop}

How a program is stopped, at cancel, timeout, or the end of a service.

| Key | Type | Description |
|---|---|---|
| `signal` | string | The signal that asks the program to stop; SIGINT by default, SIGTERM for a service. |
| `grace` | string | How long the program has after the signal before it is killed; 1m by default, 10s for a service. |
| `run` | string or list of string | A program that stops a service, instead of the signal. |

## Input {#input}

An input: its type, its default, and the checks of its value.

| Key | Type | Description |
|---|---|---|
| `type` | one of `string`, `number`, `integer`, `boolean`, `object`, `array` | The type of the value. |
| `description` | string | What the input is for, which help shows. |
| `required` | boolean | Whether the input must be given. |
| `default` | any | The value when none is given. |
| `from_env` (since 0.2) | string | A variable of the environment that gives the value; only in the files of a project. |
| `enum` | array | The values allowed. |
| `pattern` | string | A regular expression that a string must match. |
| `minimum` | number | The smallest number allowed. |
| `maximum` | number | The largest number allowed. |
| `items` | [Input](#input) | What each item of an array is. |
| `properties` | map of [Input](#input) | The keys of an object, each one an input; other keys are refused. |
| `sensitive` | boolean | Hide the value in what OpsTruss writes, and keep it encrypted in the state. |
| `literal` | boolean | Refuse ${{ }} in the value. |
| `args` | boolean | Fill the array with the arguments after -- on the command line. |

## Output {#output}

An output of a program or a task, and where its value comes from.

| Key | Type | Description |
|---|---|---|
| `type` | one of `string`, `number`, `integer`, `boolean`, `object`, `array` | The type of the value. |
| `description` | string | What the output is. |
| `sensitive` | boolean | Hide the value in what OpsTruss writes, and keep it encrypted in the state. |
| `from` | one of `stdout`, `stderr`, `file`, `output` | Where the value comes from: stdout, stderr, the file at path, or output, the lines name=value written to $OPSTRUSS\_OUTPUT; output by default. |
| `path` | string | The file that from: file reads, relative to the directory of the program. |
| `format` | one of `text`, `json`, `yaml`, `lines`, `dotenv` | How the text is read: text, json, yaml, lines, or dotenv. |
| `value` | any | The value, as an expression of the steps of the task. |
| `items` | [Input](#input) | What each item of an array is. |

## Project outputs {#project-outputs}

Outputs of a project by name: an expression, or an object with value.

| Key | Type | Description |
|---|---|---|
| `value` (required) | any | The value, as an expression of the outputs of units. |
| `description` | string | What the output is. |
| `sensitive` | boolean | Hide the value in what OpsTruss writes. |

## Uses {#uses}

What a project uses, by name: a source, or an object with source and what every use of it gets.

| Key | Type | Description |
|---|---|---|
| `source` (required) | string | Where it comes from: a path, github.com/&lt;owner&gt;/&lt;repo&gt;[/&lt;path&gt;]@&lt;ref&gt;, &lt;catalog&gt;.&lt;name&gt;, or opstruss.&lt;task&gt; for a built-in task. |
| `with` | object | Inputs given to every use of it, under those of the use. |
| `env` | map of string or [Env](#env) | Variables set for its programs, under those of the use. |
| `pass` | list of string | Variables of the environment that its programs get when it asks for them, by name or pattern; not \* alone, since the units that use it keep their values in their digest. |
| `sudo` | boolean | Allows its tasks, and the units and tasks of a component from git, that ask for sudo to run their programs as root, in every use of it, as sudo: true on each unit or step that uses it does. |

## Stack {#stack}

A stack: a copy of the units of the project with its own inputs and state.

| Key | Type | Description |
|---|---|---|
| `description` | string | What the stack is for. |
| `with` | object | Values of the inputs of the project in this stack. |
| `secrets` | map of [Secret](#secret) | Secrets of this stack, over those of the project. |
| `encryption_keys` | list of string or [Encryption keys](#encryption-keys) | What opens the data key of this stack, instead of those of the project. |
| `daemon` | [Daemon](#daemon) | Settings of the daemon of this stack. |
| `mcp` | `false` or [MCP](#mcp) | Reserved for opstruss mcp in this stack; not supported in this version, which refuses it. |
| `backend` | `local` or [Backend](#backend) | Where the state of this stack is kept, in place of the backend of the project: local, or a plugin backend. |
| `approval` | one of `ask`, `auto` | ask to wait for approval of changes in this stack, auto to apply them without asking. |
| `include` | list of string | Files merged into the project in this stack only. |

## Backend {#backend}

Where the state of a stack is kept: local, in .opstruss/state/, or a plugin backend that keeps it elsewhere, such as in S3.

| Key | Type | Description |
|---|---|---|
| `uses` (required) | string | The plugin of the backend: a source, or a name in uses:, pinned in opstruss.lock. |
| `with` | object | Inputs of the backend plugin, read before the state opens: inputs, secrets from sops or from\_env, and locals of those only. |
| `pass` | list of string | Variables of the environment that the backend plugin gets. |

## Secret {#secret}

One source: sops, from\_env, run, or uses, a task of a plugin whose output is value.

| Key | Type | Description |
|---|---|---|
| `sops` | string | A file encrypted with sops, relative to this file; a dotenv, JSON, or YAML file is a map. |
| `field` | string | One field of the decrypted file, as a dotted path. |
| `from_env` (since 0.2) | string | The variable of the environment that holds the secret. |
| `env` | map of string or [Env](#env) | Variables set for the program of run: or of the task. |
| `run` | string or list of string | A program whose standard output is the secret, such as op read. |
| `uses` (since 0.2) | string | The task of a plugin whose output value is the secret, as &lt;name in uses:&gt;.&lt;task&gt;. |
| `with` (since 0.2) | object | Inputs of the task that uses: names. |
| `pass` | list of string | Variables of the environment that the program of run: or of the task gets. |
| `dir` | string | The directory the program of run: starts in, relative to this file. |
| `shell` | one of `sh`, `bash`, `python`, `node`, `pwsh` or list of string | The shell that runs run: when it is a script. A list is a program and its arguments, which gets the script as its last argument, as [python3, -c]. |

## Encryption keys {#encryption-keys}

What opens the data key of each stack: age recipients (age1...), opened by OpsTruss, and keys that the sops program wraps it for.

| Key | Type | Description |
|---|---|---|
| `kms` | string | An AWS KMS key ARN. |
| `gcp_kms` | string | A Google Cloud KMS key resource ID. |
| `azure_keyvault` | string | An Azure Key Vault key URL. |
| `hc_vault_transit_uri` | string | A HashiCorp Vault transit key URI. |
| `pgp` | string | A PGP key fingerprint. |

## Daemon {#daemon}

Settings of the daemon of a stack.

| Key | Type | Description |
|---|---|---|
| `listen` | string | The address where the daemon serves webhooks, as host:port; on: webhook needs it. |

## MCP {#mcp}

What opstruss mcp offers, or false for nothing; not supported in this version.

| Key | Type | Description |
|---|---|---|
| `tasks` | list of string | The tasks that opstruss mcp offers as tools. |

## Unit {#unit}

A unit: something that up brings up and destroy takes away, with exactly one of run, service, or uses.

| Key | Type | Description |
|---|---|---|
| `description` | string | What the unit is. |
| `run` | string or list of string | The program that brings the unit up. |
| `service` | string or list of string | A program that keeps running, which the daemon of the stack supervises. |
| `uses` | string | The plugin, task, or component that the unit uses. |
| `with` | object | Inputs of what the unit uses. |
| `tasks` | map of [Task](#task) | Tasks of the unit, run as opstruss &lt;task&gt; [unit]... |
| `requires` | string or list of string | Programs that must be in PATH before the unit runs. |
| `shell` | one of `sh`, `bash`, `python`, `node`, `pwsh` or list of string | The shell that runs a script; sh by default. A list is a program and its arguments, which gets the script as its last argument, as [python3, -c]. |
| `dir` | string | The directory that the programs start in, relative to this file. |
| `env` | map of string or [Env](#env) | Variables set for the programs of the unit. |
| `pass` | list of string | Variables of the environment that the programs of the unit get; not \* alone, since the unit keeps their values in its digest and destroy context. |
| `stdin` | [Stdin](#stdin) | What the program reads on its standard input. |
| `tty` | boolean | Gives each program of the unit a terminal of its own while the run shows on one, over the tty of what the unit uses, for tools that draw color and progress there, such as docker compose; its stderr then comes with its stdout. In CI, in the daemon, with --json, or when an output reads its stream, it gets pipes. Not for a service, which runs in the daemon. |
| `sudo` | boolean | Runs the program of the unit, and of its destroy, as root through sudo. On a unit that uses a plugin, a task, or a component, it allows what they ask for: the tasks of a plugin that write sudo: true, and the units and tasks of a component from git that write it, also through the components it uses; the rest runs as the operator. OpsTruss asks for the password of sudo once a run, when the first such program starts, unless sudo needs none; a run without a terminal fails then. Not for a service, which runs in the daemon. |
| `sources` | list of string or [Paths](#paths) | Files whose content is part of the definition, so a change to one runs the unit again. |
| `generates` | list of string | Files that the unit makes, relative to this file and read as written; a missing one runs the unit again. |
| `revision` | string | A value whose change runs the unit again. |
| `outputs` | map of [Output](#output) | Outputs of the program, which other units read as units.&lt;name&gt;.outputs.&lt;output&gt;. |
| `destroy` | string or list of string | The program that takes the unit away, which its record keeps. |
| `restart` | one of `no`, `on-failure`, `always` | When the daemon starts the service again after it exits: no, on-failure, or always; on-failure by default. |
| `stop` | [Stop](#stop) | How each program of the unit is stopped; each key it gives wins over the stop of what the unit uses. |
| `ready` | [Unit › ready](#unit-ready) | When the service counts as started: a URL, a port, or a program; up waits for it. |
| `needs` | list of string | Units that come before this one, besides those its expressions read. |
| `if` | string or boolean | A condition that decides whether the unit is in the stack; one that leaves it is destroyed. |
| `for_each` | array or object or string | A list or a map: one instance of the unit per item, read as each.key and each.value. A key is part of the address of its instance: lowercase letters, digits, ., -, and \_; a list holds strings, each its own key. |
| `approval` | one of `ask`, `auto` | ask to wait for approval of changes to this unit, auto to apply them without asking. |
| `timeout` | string | How long a program of the unit may run; 6h by default. |
| `protect` | boolean | Refuse to destroy the unit, and a plan of its plugin that deletes or replaces it. |
| `global` | boolean | One instance of the unit for the whole project rather than one per stack, which a run of a stack brings up when its units need it. |
| `retry` | [Retry](#retry) | Running the program again when it fails. |

## Unit › ready {#unit-ready}

When the service counts as started: a URL, a port, or a program; up waits for it.

| Key | Type | Description |
|---|---|---|
| `http` | string | A URL that answers with a 2xx status once the service is ready. |
| `tcp` | string | A host:port that accepts a connection once the service is ready. |
| `run` | string or list of string | A program that exits with 0 once the service is ready. |
| `interval` | string | How often the check runs; 1s by default. |
| `timeout` | string | How long up waits for the service to be ready; 1m by default. |

## Task {#task}

Exactly one of run, steps, or uses.

| Key | Type | Description |
|---|---|---|
| `description` | string | What the task does, which help and list show. |
| `inputs` | map of [Input](#input) | Inputs of the task, each also a flag of its command. |
| `outputs` | map of [Output](#output) | Outputs of the task. |
| `run` | string or list of string | The program of the task. |
| `steps` | list of [Step](#step) | The steps of the task. |
| `uses` (since 0.2) | string | A built-in task, a name in uses: that stands for one, or a task of a plugin, as &lt;name in uses:&gt;.&lt;task&gt;, that this task runs; its outputs are those of this task. |
| `with` (since 0.2) | object | Inputs of the task that uses: names. |
| `shell` | one of `sh`, `bash`, `python`, `node`, `pwsh` or list of string | The shell that runs a script, also for each step; sh by default. A list is a program and its arguments, which gets the script as its last argument, as [python3, -c]. |
| `dir` | string | The directory that the programs start in, relative to this file, also for each step. |
| `env` | map of string or [Env](#env) | Variables set for the programs of the task and its steps. |
| `pass` | list of string | Variables of the environment that the programs of the task and its steps get. |
| `stdin` | [Stdin](#stdin) | What the program reads on its standard input. |
| `tty` | boolean | Gives the program a terminal of its own while the run shows on one, also each step's program, for tools that draw color and progress there, such as docker compose; its stderr then comes with its stdout. In CI, in the daemon, with --json, or when an output reads its stream, it gets pipes. |
| `sudo` | boolean | Runs the program of the task as root through sudo, also each step's program, unless the step writes sudo: false. In a plugin or a component from git, the task asks for it, and its programs run as root only when the unit or step that uses it, or the declaration in uses:, writes sudo: true. |
| `requires` | string or list of string | Programs that must be in PATH before the task runs. |
| `needs` | list of string | Tasks that run before this one. |
| `if` | string or boolean | A condition that skips the task when false. |
| `for_each` | array or object or string | A list or a map: the task runs once per item, read as each.key and each.value; a string of a list is its own key, and another item has its index. |
| `max_parallel` | integer | How many items of for\_each run at once; OPSTRUSS\_PARALLEL by default. |
| `on` | [Triggers](#triggers) | Triggers that run the task from the daemon of the stack. |
| `approval` | one of `ask`, `auto` | ask to wait for approval of the changes that the task makes, auto to apply them without asking; auto by default. |
| `concurrency` | one of `queue`, `cancel`, `skip`, `parallel` or [Task › concurrency](#task-concurrency) | What a new run of the task does while another run of it goes on; queue by default. |
| `timeout` | string | How long the task may run; 6h by default. |
| `stop` | [Stop](#stop) | How the program is stopped, also each step's program and the task a step calls by name; each key it gives wins over the stop of the task it calls. always: has its grace after a cancel. |
| `retry` | [Retry](#retry) | Running the task again when it fails. |
| `failed_when` | string or boolean | A condition on the outputs that marks the task failed. |
| `changed_when` | string or boolean | A condition on the outputs that says whether the task changed something. |
| `continue_on_error` | boolean | Record a failure and go on. |
| `internal` | boolean | Leave the task out of the commands and the MCP tools; other tasks and its own on: still run it. |
| `global` | boolean | Run the task once for the whole project rather than in a stack, reading only what is the same for every stack. |

## Task › concurrency {#task-concurrency}

What a new run of the task does while another run of it goes on; queue by default.

| Key | Type | Description |
|---|---|---|
| `group` (required) | string | Runs of the task with the same group wait for one another, and runs with another group go in parallel; it may read the inputs of the call. A group is its task's own: tasks that must not overlap call one internal task. |
| `mode` | one of `queue`, `cancel`, `skip`, `parallel` | What a new run does: queue, cancel, skip, or parallel; queue by default. |

## Step {#step}

Exactly one of run, uses, task, or block.

| Key | Type | Description |
|---|---|---|
| `name` | string | The name that the output shows for the step. |
| `id` | string | The id that later steps read as steps.&lt;id&gt;. |
| `if` | string or boolean | A condition that skips the step when false. |
| `run` | string or list of string | A program. |
| `uses` (since 0.2) | string | A built-in task, a name in uses: that stands for one, or a task of a plugin, as &lt;name in uses:&gt;.&lt;task&gt;, to run. A task of the project goes in task:. |
| `task` | string | A task of the project, or a standard task such as up, to run. |
| `block` | list of [Step](#step) | Steps that rescue and always go with. |
| `rescue` | list of [Step](#step) | Steps that run when a step of block fails, which then counts as handled. |
| `always` | list of [Step](#step) | Steps that run after block and rescue, whether they failed or not. |
| `with` | object | Inputs of the task that uses: or task: names. |
| `units` | list of string | The units whose task task: runs, such as up, destroy, status, or logs, also when a task of the project has the same name. |
| `yes` | boolean | Approve the changes of task: up or destroy, as --yes does. |
| `force` | boolean | As --force for task: up or destroy. |
| `env` | map of string or [Env](#env) | Variables set for the program. |
| `pass` | list of string | Variables of the environment that the program gets. |
| `shell` | one of `sh`, `bash`, `python`, `node`, `pwsh` or list of string | The shell that runs a script. A list is a program and its arguments, which gets the script as its last argument, as [python3, -c]. |
| `dir` | string | The directory that the program starts in, relative to this file. |
| `stdin` | [Stdin](#stdin) | What the program reads on its standard input. |
| `tty` | boolean | Gives the program of the step, or of the task it calls by name, a terminal of its own while the run shows on one, for tools that draw color and progress there, such as docker compose; in a block, also each step's program. Its stderr then comes with its stdout. In CI, in the daemon, with --json, or when an output reads its stream, it gets pipes. |
| `sudo` | boolean | Runs the program of the step, or of the command it calls, as root through sudo; in a block, also each step's program; false runs it as the operator, over the sudo of the task or block around it. On a step that calls a task of a plugin, it allows that task to run as root when it asks. Not for a task: step, whose task keeps its own sudo, or a call of a built-in task other than command. |
| `timeout` | string | How long the step may run. |
| `for_each` | array or object or string | A list or a map: the step runs once per item, read as each.key and each.value; a string of a list is its own key, and another item has its index. |
| `retry` | [Retry](#retry) | Running the step again when it fails. |
| `failed_when` | string or boolean | A condition on the outputs that marks the step failed. |
| `changed_when` | string or boolean | A condition on the outputs that says whether the step changed something. |
| `continue_on_error` | boolean | Record a failure and go on with the next step. |
| `outputs` | map of [Output](#output) | Outputs of the program of the step. |

## Triggers {#triggers}

What runs a task from the daemon of the stack.

| Key | Type | Description |
|---|---|---|
| `schedule` | string or [Schedule](#schedule) or list of string or [Schedule](#schedule) | Cron schedules, in the time zone of the machine unless timezone names another. |
| `every` | string or list of string | Intervals, such as 5m, from when the daemon starts. |
| `webhook` | [Webhook](#webhook) or list of [Webhook](#webhook) | HTTP requests to the daemon that run the task. |
| `watch` | [Watch](#watch) or list of [Watch](#watch) | Events from files, the output of a service, or a program that writes a line per event. |
| `after` | [After](#after) or list of [After](#after) | Runs of other tasks or commands that this task follows. |

## Schedule {#schedule}

A cron schedule, as a string or with its options.

| Key | Type | Description |
|---|---|---|
| `cron` (required) | string | A cron expression of five fields, or a shorthand such as @daily. |
| `timezone` | string | An IANA time zone, such as Asia/Jakarta; the time zone of the machine by default. |
| `persistent` | boolean | Run once what was missed while the daemon was not running or the machine slept. |
| `if` | string or boolean | A condition on the event that skips the run when false. |
| `with` | object | Inputs of the task for runs of this trigger. |

## Webhook {#webhook}

An HTTP request to the daemon that runs the task, checked by its signature.

| Key | Type | Description |
|---|---|---|
| `path` (required) | string | The path that the daemon serves the webhook at. |
| `method` | one of `GET`, `POST`, `PUT`, `PATCH`, `DELETE` | The HTTP method; POST by default. |
| `secret` (required) | string | The secret that signs the requests, as ${{ secrets.&lt;name&gt; }}. |
| `signature` (required) | one of `github`, `gitlab`, `slack`, `stripe`, `standard`, `bearer` or [Webhook › signature](#webhook-signature) | How a request is checked: the scheme of github, gitlab, slack, stripe, standard webhooks, or bearer, or a header of your own. |
| `respond` | one of `accepted`, `wait` | accepted to answer 200 with the id of the run at once, or wait to answer with the outputs of the task; accepted by default. |
| `if` | string or boolean | A condition on the event that skips the run when false. |
| `with` | object | Inputs of the task for runs of this trigger. |

## Webhook › signature {#webhook-signature}

How a request is checked: the scheme of github, gitlab, slack, stripe, standard webhooks, or bearer, or a header of your own.

| Key | Type | Description |
|---|---|---|
| `header` (required) | string | The header that holds the signature. |
| `algorithm` | one of `sha256`, `sha512` | The hash of the HMAC. |
| `encoding` | one of `hex`, `base64` | How the signature is written. |
| `prefix` | string | Text before the signature in the header, such as sha256=. |

## Watch {#watch}

Exactly one source: unit, paths, or from.

| Key | Type | Description |
|---|---|---|
| `unit` | string | A service whose output lines are the events. |
| `paths` | list of string or [Paths](#paths) | Files to watch, relative to this file. |
| `from` (since 0.2) | [Watch › from](#watch-from) | A program that keeps running and writes a line per event: the built-in task command, or a task of a plugin. |
| `stream` | one of `stdout`, `stderr`, `both` | Which output of the service: stdout, stderr, or both; both by default. |
| `if` | string or boolean | A condition on the event that skips the run when false. |
| `batch` | string | Gather the events of this long into one run. |
| `debounce` | string | Run once no event has come for this long. |
| `with` | object | Inputs of the task for runs of this trigger. |

## Watch › from {#watch-from}

A program that keeps running and writes a line per event: the built-in task command, or a task of a plugin.

| Key | Type | Description |
|---|---|---|
| `uses` (required) | string | command, or a task of a plugin, as &lt;name in uses:&gt;.&lt;task&gt;. |
| `with` | object | Inputs of the task that uses: names. |

## After {#after}

Running after a run of another task or command ends.

| Key | Type | Description |
|---|---|---|
| `task` (required) | string | The task, or the command such as up or init, whose runs this task follows. |
| `unit` | string | Only runs that touched this unit. |
| `outcome` | one of `success`, `failure`, `any` | Which runs: success, failure, or any; success by default. |
| `if` | string or boolean | A condition on the event that skips the run when false. |
| `with` | object | Inputs of the task for runs of this trigger. |

## Moved {#moved}

Addresses that changed, from the old to the new.

| Key | Type | Description |
|---|---|---|
| `from` (required) | string | The old address. |
| `to` (required) | string | The new address. |

## Removed {#removed}

Units gone from the files.

| Key | Type | Description |
|---|---|---|
| `from` (required) | string | The address of the unit that left the files. |
| `destroy` (required) | boolean | true to destroy what the unit made, false to forget its record and leave it. |

:::
