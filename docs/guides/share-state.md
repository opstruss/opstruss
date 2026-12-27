# Share the state with a team and CI

Each stack keeps its records in `.opstruss/state/` of the machine that
runs it, unless the project names a plugin backend. With one, as `s3`
from the catalog, every checkout of the project, on a laptop or in CI,
reads and locks the same records, so a unit that one made, another finds.

## A backend for the project

```yaml
opstruss: "0.2"
name: platform

uses:
  ops: github.com/opstruss/catalog@v0.2

backend:
  uses: ops.s3
  with:
    bucket: acme-opstruss
    prefix: platform/
    region: ap-southeast-1
  pass: [AWS_PROFILE]

stacks:
  dev:
    backend: local       # dev stays on each machine
  prod: {}
```

- `backend:` at the top is the backend of every stack, and of the global
  scope; a stack may name its own, or `backend: local`.
- `with:` is read before the state opens, so it reads only inputs, secrets
  from `sops` or `env`, and locals of those; so do the `sops` and `field`
  of a secret that it reads. `init` needs only the inputs that `with:`
  reads.
- A project with [global units or tasks](./structure-a-project) and a
  stack with a plugin backend keeps the global scope in a plugin backend
  too: write `backend:` at the top rather than in the stacks.

## Start a stack there

A stack starts in a plugin backend with `init`, never with a first run:

```sh
opstruss init --stack prod    # checks the bucket, then writes prod/_meta there
opstruss init                 # the same for the global scope, when the project has global units or tasks
```

`init` first runs a probe of the backend: a few writes, deletes, and
locks on keys of its own, which a storage that ignores a condition fails.
A run before `init` stops, with the location it looked at, so a bucket or
a prefix that is wrong never starts a second, empty copy of a stack that
would make every resource again.

Another checkout needs no `init`. Its first command finds the state there
and keeps the backend in `.opstruss/state/<stack>/backend.json`; when the
project later names another place, the commands of that checkout stop and
name `opstruss state migrate`.

## Move the state

A stack that already keeps its state in the local backend, or in another
bucket or prefix, moves it once `backend:` names the new place: the
commands of the checkout stop until `opstruss state migrate` moves the
state of the stack, or of the global scope with `--global`, from where
this checkout keeps it to where the project names now.

```sh
opstruss state migrate --stack prod     # says what moves, and asks first
opstruss state migrate --global --yes   # the global scope, without asking, as in CI
```

- It marks the state that it leaves first, so a run there, from any
  checkout, stops and names the new place; OpsTruss 1.0.0 refuses that
  state as newer. Then it copies each record and
  kv key as it is, sensitive values encrypted with the same data key, and
  leaves a tombstone in its place; `_meta` comes last.
- A run that holds a unit meanwhile finishes it, and the record moves
  with what the run did; a run that reaches a unit that moved stops there.
- A migrate that stopped, as when its machine went down, finishes when it
  runs again.
- It opens the backend that it leaves as this checkout last kept it, so
  keep the secrets and inputs that the old `with:` reads in the project
  files until the move is done.
- Each other checkout runs `opstruss state migrate` too, with the project
  files that name the new place: it finds the state moved and copies
  nothing. Records that it kept in its own local backend stay there,
  unused.
- A unit that keeps the state of its tool in `tool/` of the local backend
  stops the move. While the project still keeps the stack in the local
  backend, give the unit a backend of its tool, move the tool's state
  there with `opstruss exec <unit> --`, and run
  `opstruss state rm <unit> --tool`.
- The records of runs in `.opstruss/runs/` stay on the machine. A daemon
  of the stack keeps the backend it started with until
  `opstruss stop` and `opstruss up -d`.

The bucket can be a global unit of the project itself: make it while the
global scope keeps its state in the local backend, then name it in
`backend:` and move the global scope and each stack there. Move the state
back to the local backend before a `destroy` takes the bucket away.

## In CI

```yaml
secrets:
  key: {from_env: AWS_ACCESS_KEY_ID}
  secret: {from_env: AWS_SECRET_ACCESS_KEY}
  session: {from_env: AWS_SESSION_TOKEN}

backend:
  uses: ops.s3
  with:
    bucket: acme-opstruss
    prefix: platform/
    region: ap-southeast-1
    access_key_id: ${{ secrets.key }}
    secret_access_key: ${{ secrets.secret }}
    session_token: ${{ secrets.session }}
```

Credentials that change each session come through secrets, which stay
out of every record and log; `pass:` is for what names the target, as a
profile. A runner that starts empty runs `up` as a laptop does: the
records, the locks, and the memory of `kv` are in the bucket.

## Locks

A run locks each unit that it changes in the backend, and another run
waits for it, from any machine. A plan reads the records and the locks of
a stack at once and shows a unit that another run holds as `locked by`
that run, without waiting; `up` takes no lock of a unit that it leaves as
it is. A lock in a bucket stays when its holder dies:

- A holder that died on this machine is taken over by the next run, which
  says so.
- One of another machine stays until `opstruss unlock <unit>` lets it go,
  after a question with the age of the lock, or with `--yes` in CI. A
  holder of this machine that still runs keeps its lock.
- One that a run could not release, as the storage failed, stays as well;
  the run warns and still succeeds. The next run on this machine takes it
  over, also in the daemon that left it, and `opstruss unlock <unit>`
  lets it go.

```sh
opstruss unlock web --stack prod        # the lock of a unit
opstruss unlock _daemon --stack prod    # the lease of the daemon
```

## Daemons

The daemon of a stack whose state is shared holds the lease of the
stack, `_daemon`, while it runs: only that daemon installs the triggers
and keeps the services, so a schedule runs once. A daemon of another
checkout runs what it is asked, as an `up`, and says which machine holds
the lease. A daemon keeps the backend that it took the lease from: once
`opstruss.yaml` keeps the state of its stack in another backend, its
runs stop until it starts again, with `opstruss stop` and then `up`. A
service runs from the checkout whose daemon started it, and an `up` that
writes its record, whatever the unit is now, or a `destroy` of it from
another checkout, on that machine or another, is refused with its
directory and machine.
