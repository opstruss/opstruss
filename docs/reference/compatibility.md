# Compatibility

OpsTruss is at 0.x: its files, commands, and contracts still change, and a
minor release, such as from 0.1 to 0.2, may ask you to change yours. The
state on your machines does not break: every release reads what any
earlier release wrote.

| Release | May change | Keeps |
|---|---|---|
| Minor, 0.1 to 0.2 | Files, commands, `--json`, and the program contract, each with its upgrade in the [changelog](https://github.com/opstruss/opstruss/blob/main/CHANGELOG.md) under "Upgrade notes" | The data of every earlier release |
| Patch, 0.1.0 to 0.1.1 | Only what does not work as these pages say, or is a security problem | Everything else |

Pin the version, as [Structure a project](../guides/structure-a-project#versions-in-mise-toml)
shows, and read the upgrade notes before you move to another minor.

## What stays

Records, the `_meta` of each stack, `kv`, sensitive values, the runs, and
`opstruss.lock` have a version of their own, which goes up only when an
older OpsTruss would read the data wrong.

- A newer OpsTruss reads every older version, from every release, 1.0.0
  included, and migrates it when it writes.
- An upgrade runs no unit again that did not change.
- An older OpsTruss refuses a newer version, and says to upgrade. Going
  back to an earlier release is not promised.
- A release candidate, such as `1.0.0-rc.1`, and a build of `main` or of
  any other commit are not releases: the data that they write may stop
  reading.

## What a minor release may change

- The keys of `opstruss.yaml`, `opstruss.plugin.yaml`, and
  `opstruss.catalog.yaml`, what they mean, and their defaults; built-in
  tasks; the keywords and functions of expressions.
- Commands, built-in flags, exit codes, the fields of `--json` that
  [Exit codes and JSON](./exit-codes-and-json) lists, and the
  [variables](./environment) that OpsTruss reads.
- The [program contract](./program-contract) and the
  [backend protocol](./backend-protocol).
- The answers of a [webhook](../guides/triggers#the-daemon), and the names
  of the files of a release.

The upgrade notes name each change that can break what worked. An addition
needs nothing from you: readers of events, plugins, and OpsTruss itself
ignore fields and kinds of events they do not know, and a list of values
may grow, as [Exit codes and JSON](./exit-codes-and-json#json) says.

These may change in any release, also a patch, without a note:

- What OpsTruss prints for people: the text at a terminal, colors, the
  layout of lines, and error messages. Scripts read `--json` instead.
- Behavior that these pages do not describe, and fields of `--json` that
  they do not list.
- Where files lie under `.opstruss/runs/`, `logs/`, and `work/`, and the
  cache in `~/.opstruss/`.
- The API between the command line and the daemon, which both come from
  one binary, and what `OPSTRUSS_LOG=debug` prints.
- The order of the events and lines of units that run at once, how long a
  run takes, and the memory and disk it uses.

GitHub, the sources in `uses:`, and the tools that plugins run are outside
OpsTruss. Plugins and components have versions of their own, as
[Plugins](../plugins) says.

## The level in `opstruss:`

Each `opstruss.yaml`, `opstruss.plugin.yaml`, and `opstruss.catalog.yaml`
names the version of OpsTruss it is written for, such as
`opstruss: "0.2"`. It is the oldest version that reads the file:

- An older OpsTruss refuses the file before it reads the rest, so what a
  newer version added fails as the version it needs.
- A newer OpsTruss reads the file. What was added after that level needs
  the later level in the file, and `validate` names it. In 0.x the level
  does not keep the old meaning of what a minor release changed.
- A file without it has the level `0.1`.
- A file of `include:` has the level of the `opstruss.yaml` that includes
  it, and does not write one.
- It is written in the file itself, as text: OpsTruss reads it before the
  rest, so `validate` refuses one that a merge key (`<<`) or an alias
  gives.

## The withdrawn v1 series

OpsTruss 1.0.0 promised too early that its files, commands, and contracts
stay as they are, so the v1 series is withdrawn, and 0.1.0 follows it with
all that it had. The releases and [their docs](https://opstruss.github.io/v1.0/)
stay where they are, but get no fixes, and the Go command marks every v1
version as retracted.

To move from 1.0.0, change two lines for 0.1.0, then follow the upgrade
notes of each later minor release:

- `opstruss: "0.1"` in each file. The levels `1.0` and `1.1` read as
  `0.1`, and `validate` and each run warn about them in the files of the
  project.
- `github.com/opstruss/catalog@v0.1` in `uses:`. `v1` of the catalog stays
  at its 1.0.0.

The state of 1.0.0 reads as it is, and the new version alone runs no unit
again. The two changes above do run some: a unit whose plugin changes its
manifest runs once more, one of the catalog after the move to `@v0.1`, and
one of your own plugin after `"0.1"` in its `opstruss.plugin.yaml`.

OpsTruss 1.0.0 takes a file with a level of 0.x too, and fails at a key
that came later as an unknown key, not as the version it needs.

## Platforms and tools

- Releases are for Linux and macOS on amd64 and arm64. The oldest version
  of each operating system follows the Go release that builds OpsTruss.
- The oldest `sops` that OpsTruss works with is 3.10.0; `opstruss doctor`
  checks it.
- A minor release may raise the oldest version of a system, `sops`, or
  `git`, as its upgrade notes say; a patch does not.

## Limits

| Limit | Value |
|---|---|
| Outputs of a program, from a file or a stream | 1 MiB |
| An input in a variable of the environment; a larger one is only in the file of `OPSTRUSS_INPUTS` | 64 KiB |
| `OPSTRUSS_RESULT` | 64 KiB |
| The output of programs that a run stores; the middle of more is dropped | 10 MiB |
| A value of `kv`, and keys per stack | 1 MiB, 1000 |
| The body of a webhook request | 1 MiB |
| An event of `--event` | 4 MiB |
| What `file()` reads | 1 MiB |
| Runs that a daemon keeps waiting or running per task | 100 |
| Finished runs kept per task and stack, and the size of `runs/` per stack | 100, 1 GiB |
