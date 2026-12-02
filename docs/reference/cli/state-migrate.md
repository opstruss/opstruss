---
title: opstruss state migrate
---

<!-- Written by go run ./internal/docgen; edit the source, not this page. -->

::: v-pre

# opstruss state migrate

Move the state of the stack, or of the global scope with --global, from the backend that this checkout keeps it in to the backend that the project names now, once you agree to the summary, or with --yes. The backend it leaves keeps a tombstone of each record, and runs there stop. A move that stopped finishes when it runs again.

## Usage

```text
opstruss state migrate [flags]
```

## Examples

```sh
opstruss state migrate --stack prod
opstruss state migrate --global --yes
```

## Flags

| Flag | Description |
|---|---|
| `-y`, `--yes` | move the state without asking, as in CI |

## Global flags

| Flag | Description |
|---|---|
| `-C dir` | run as if OpsTruss started in dir; a -C after another is relative to it |
| `--global` | use the global units, one for every stack, rather than a stack |
| `--input stringArray` | set a project input, as name=value |
| `--json` | print JSON |
| `--locked` | require existing dependency pins without changing opstruss.lock |
| `--stack string` | the stack to use; defaults to the only one, or $OPSTRUSS\_STACK |

:::
