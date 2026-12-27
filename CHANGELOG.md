# Changelog

Every change to OpsTruss that an operator, or the author of a component or a plugin, can notice is written down here, newest first.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), with one addition: a release that asks something of a project, a component, or a plugin says so first, under "Upgrade notes". OpsTruss follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html) and is at 0.x: a minor release may change files, commands, and contracts, a patch release only fixes them, and every release reads the state of every earlier one, as [Compatibility](docs/reference/compatibility.md) says.

## [Unreleased]

### Upgrade notes

- A step, a task of one call, and a secret name the task that they call in `uses:` and give its inputs in `with:`: write `uses: log` and `with: {msg: hi}` for `log: {msg: hi}`, and `uses: vault.read` for `vault.read:`. A `watch` names the program that it reads in `from:`, as `from: {uses: mqtt.subscribe, with: {topic: alerts}}`. `task:` stays as it is ([#44](https://github.com/opstruss/opstruss/pull/44)).
- `env:` is always a map of variables for a program. An input and a secret that read a variable write `from_env: <NAME>` for `env: <NAME>`, and a plugin asks for variables in its `opstruss.plugin.yaml` with `pass: [<NAME>]` for `env: [<NAME>]`; `pass:` in a project stays as it is ([#44](https://github.com/opstruss/opstruss/pull/44)).
- Each `opstruss.yaml` and `opstruss.plugin.yaml` that writes one of these needs `opstruss: "0.2"`, also when a file of its `include:` writes it, since an included file takes the level of the file that includes it and has none of its own; `validate` names what to write for each old form ([#44](https://github.com/opstruss/opstruss/pull/44)).
- Move to `github.com/opstruss/catalog@v0.2` together with this version: 7 of its plugins at `v0.1`, such as `tofu`, `terraform`, and `compose`, ask with `env:`, which this version refuses, and those at `v0.2` need OpsTruss 0.2. `opstruss uses update` does not leave `v0.1`; write the new ref in `uses:` ([#44](https://github.com/opstruss/opstruss/pull/44)).
- A unit that uses a task of the project runs once more when you rewrite a call, or an input that reads a variable, in that task, since the digest of the unit holds the task as written. So does each unit that uses a plugin of the catalog after the move to `v0.2`, or a plugin of your own whose manifest you change, since the digest holds every file of the plugin. The move of a secret or of an input of the project to `from_env:` runs no unit again ([#44](https://github.com/opstruss/opstruss/pull/44)).
- `opstruss:` is written in `opstruss.yaml`, `opstruss.plugin.yaml`, and `opstruss.catalog.yaml` as text: one that a YAML merge key or an alias gives is refused, since it went unchecked, and a file for a later OpsTruss read as if it were for this one. Merge keys and aliases stay for everything else ([#44](https://github.com/opstruss/opstruss/pull/44)).
- `opstruss runs rerun` refuses a run that a `watch` of a program made before you rewrite it, as after any other change to that trigger ([#44](https://github.com/opstruss/opstruss/pull/44)).

### Changed

- A key that a step, a task, a secret, or a `watch` does not know is an unknown key, with a suggestion, also in an editor with only the published schema, rather than a call of a task that is not there ([#44](https://github.com/opstruss/opstruss/pull/44)).
- A name in `uses:` may be the same as a key of a step or a task, such as `retry`, since names are no longer keys ([#44](https://github.com/opstruss/opstruss/pull/44)).

## [0.1.0] - 2026-12-27

### Upgrade notes

- The v1 series is withdrawn, and OpsTruss continues at 0.x, where a minor release may change files, commands, and contracts. Write `opstruss: "0.1"` in each file: `"1.0"` and `"1.1"` read as 0.1, with a warning in the files of the project ([#42](https://github.com/opstruss/opstruss/pull/42)).
- Write `github.com/opstruss/catalog@v0.1` in `uses:` for `@v1`, which stays at version 1.0.0 of the catalog ([#42](https://github.com/opstruss/opstruss/pull/42)).
- The state that OpsTruss 1.0.0 wrote reads as it is, and the new version alone runs no unit again. A unit whose plugin changes its manifest runs once more: one of the catalog after the move to `@v0.1`, and one of your own plugin after `"0.1"` in its `opstruss.plugin.yaml` ([#42](https://github.com/opstruss/opstruss/pull/42)).
- OpsTruss 1.0.0 takes `opstruss: "0.1"` for an older level, so it refuses a key added since as an unknown key rather than with the version it needs; pin the new version for everyone who runs the project before you use one ([#42](https://github.com/opstruss/opstruss/pull/42)).
- Tasks with `after:` also run after a command that runs without the daemon, as in CI; the command waits for them and exits with 1 when one fails, and `-d` leaves them to the daemon ([#16](https://github.com/opstruss/opstruss/pull/16)).
- The state that `opstruss state migrate` leaves behind keeps its `_meta` at version 2, which OpsTruss 1.0.0 refuses: a checkout or a branch that still runs 1.0.0 stops there rather than using it ([#29](https://github.com/opstruss/opstruss/pull/29)).
- A webhook answers 200 rather than 202 to `respond: accepted` and to a request that `if:` leaves out, since a sender such as Linear takes any other answer as a failed delivery; a client that checks for 202 checks for 200 ([#30](https://github.com/opstruss/opstruss/pull/30)).
- A step that a cancel stops ends `cancelled`, also a `run` step or a call of a built-in or plugin task, as a `task:` step did, rather than `failure`; an `if:` that took a cancel for a failure reads `cancelled`, while a step that its timeout stops still fails ([#30](https://github.com/opstruss/opstruss/pull/30)).

### Added

- Global units and tasks: `global: true` makes one instance for the whole project rather than one per stack, which a run of a stack brings up when its units need it, and `--global` chooses them on the command line ([#16](https://github.com/opstruss/opstruss/pull/16)).
- `after: {task: init}` runs a task once `opstruss init` succeeds, so a fresh clone is ready with one command, and `event.stack` names the stack of the run that a task follows ([#16](https://github.com/opstruss/opstruss/pull/16)).
- A key that a later version adds, in a file whose `opstruss:` is older, fails with the version it needs rather than as an unknown key ([#16](https://github.com/opstruss/opstruss/pull/16)).
- Plugin backends: `backend: {uses, with, pass}` keeps the state of the stacks in a plugin, as `s3` of the catalog, so a team and CI share records and locks; `opstruss init` starts a stack there once a probe of the storage passed ([#17](https://github.com/opstruss/opstruss/pull/17)).
- `opstruss unlock <unit>` releases a lock that a dead holder left in a plugin backend, after a question or with `--yes`; the next run takes over one whose holder died on the same machine ([#17](https://github.com/opstruss/opstruss/pull/17)).
- In a plugin backend, only the daemon that holds the lease of a stack installs its triggers and services ([#17](https://github.com/opstruss/opstruss/pull/17)).
- A plugin backend may serve `scan`, which gives the keys of a stack with their data in one operation, so a plan reads each stack at once; the probe checks it, and that `list` shows the locks that are held ([#18](https://github.com/opstruss/opstruss/pull/18)).
- `opstruss state migrate` moves the state of a stack, or of the global scope, to the backend that the project names now, after a summary and a question or with `--yes`; the backend it leaves keeps a tombstone of each record, runs there stop, and a migrate that stopped finishes when it runs again ([#29](https://github.com/opstruss/opstruss/pull/29)).

### Changed

- `up` neither locks nor reads again a unit whose plan changes nothing, while no unit it needs, directly or through others, ran, so it no longer waits for a lock that another run holds there; a change to the files of such a unit after the plan waits for the next run ([#18](https://github.com/opstruss/opstruss/pull/18)).
- `status` in a project without units says who runs the triggers of its tasks, as `up` does, and in the daemon why their last install failed; while the daemon runs them, both lines name it first, before `the project declares no units` ([#26](https://github.com/opstruss/opstruss/pull/26)).

### Fixed

- A run that waits for a lock of the local backend, just taken by another, names that run rather than an empty holder ([#17](https://github.com/opstruss/opstruss/pull/17)).
- A `kv` write that cannot remove the names whose `ttl` passed now fails before it changes the key, so a `retry` with `expect` tries the same write again, rather than failing after the key was written ([#19](https://github.com/opstruss/opstruss/pull/19)).
- A webhook with `respond: accepted` now answers with the run also when the run ended before the answer, rather than at times with its outcome, or 500, which made a sender that retries after a 500 run the task again ([#23](https://github.com/opstruss/opstruss/pull/23)).
- The daemon starts also when the project is on a filesystem that cannot hold a Unix socket or change its mode, such as virtiofs, with its socket under `$TMPDIR`, rather than failing `up -d` with `chmod …: invalid argument` ([#25](https://github.com/opstruss/opstruss/pull/25)).
- `validate` takes `steps.<id>.outputs.<name>` of a step that calls a task of one call, such as `body` of a task that is one `http:`, and checks the name against the outputs of that call, rather than refusing every name ([#30](https://github.com/opstruss/opstruss/pull/30)).
- `validate` refuses `steps.<id>.outputs.<name>` of a step that runs a task of units, which gives its outputs per unit, and names `steps.<id>.units['<address>'].outputs.<name>`, as the error of the run now does ([#30](https://github.com/opstruss/opstruss/pull/30)).
- A `task:` step with `units:` runs the task of those units also when a task of the project has the same name, rather than that task, which `validate` refused as a cycle when the step was in it ([#30](https://github.com/opstruss/opstruss/pull/30)).
- An input of a task that is no command, a task of a plugin or one with `internal: true`, may take the name of a flag of OpsTruss, such as `event` ([#30](https://github.com/opstruss/opstruss/pull/30)).
- The help of a task whose input takes `args: true` shows `-- [<input>...]`, and words given without `--` get an error that shows the command with them after `--` ([#30](https://github.com/opstruss/opstruss/pull/30)).
- A webhook with `respond: accepted` can now return the run ID as soon as the run is recorded, without waiting for the daemon to scan past runs ([#38](https://github.com/opstruss/opstruss/pull/38)).
- The error for a post-quantum key in `encryption_keys`, the kind that `age-keygen` makes since age 1.4, names `age-keygen -pq=false`, rather than the command that made the refused key ([#41](https://github.com/opstruss/opstruss/pull/41)).

## [1.0.0] - 2026-11-18

The first release of OpsTruss: one binary that runs any tool as the units and tasks of a project, and hands the typed results of one to the next, on one machine.

### Added

- Projects in `opstruss.yaml` with include files and stacks, each stack with its inputs, its state, and `approval: ask` or `auto`.
- Units that run once (`run`), keep running (`service`, with `ready`), or use a plugin, a task, or a component; `for_each`, `protect`, `moved:`.
- Tasks with typed inputs as flags, steps, `rescue`/`always`, `retry`, `${{ }}` expressions in CEL, and built-in tasks such as `http` and `kv`.
- `plan`, `up`, and `destroy` in graph order under a lock per unit: a unit runs again only when it changed, after one approval per run.
- Plugins and components from a path or `github.com/opstruss/catalog`, pinned in `opstruss.lock`, and the program contract for plugins.
- Triggers that the daemon of a stack runs: `schedule`, `every`, `watch`, `webhook`, and `after`; `up -d` starts it and `stop` stops it.
- Secrets from sops, the environment, a program, or a plugin, hidden in every output, and sensitive state encrypted with a data key per stack.
- Runs recorded in `.opstruss/` and read by `runs`, `logs`, and `status`; `runs cancel`, `runs rerun`, and `state` repair them.
- `validate`, `explain`, `doctor`, `list`, `outputs`, `exec`, `init`, `uses`, and shell completion; a schema for editors that completes the inputs of what a project uses.
- Output as blocks at a terminal, groups in GitHub Actions, and JSON events with `--json`.
- `tty: true` gives a tool a terminal of its own while the run shows on one, so its color and progress show as they do in a terminal.
- `sudo: true` runs a program as root through sudo, asking for the password at most once a run; plugins and components from git ask for it, and only the files of the project allow it.
- Release builds for Linux and macOS on amd64 and arm64, with checksums, SBOMs, and build provenance, and a script that installs them; documentation at opstruss.github.io.

[Unreleased]: https://github.com/opstruss/opstruss/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/opstruss/opstruss/compare/v1.0.0...v0.1.0
[1.0.0]: https://github.com/opstruss/opstruss/releases/tag/v1.0.0
