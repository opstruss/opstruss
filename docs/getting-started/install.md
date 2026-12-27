# Install

OpsTruss is one binary, for Linux and macOS on amd64 and arm64. On
Windows it runs in WSL2.

## Requirements

OpsTruss runs programs with `sh`, and fetches the
[catalog](../plugins) with `git`. Each plugin needs the programs of its
tool in `PATH`: `tofu` and `jq` for `tofu`, and `docker` with Compose v2
and `jq` for `compose`. `opstruss doctor` checks them for a project.

## With the install script

```sh
curl -fsSL https://opstruss.github.io/install.sh | sh
```

The script installs the latest release for this machine in
`~/.local/bin`, after it checks the archive against the `checksums.txt`
of the release. `OPSTRUSS_VERSION` picks a release, and
`OPSTRUSS_INSTALL_DIR` another directory:

```sh
curl -fsSL https://opstruss.github.io/install.sh | OPSTRUSS_VERSION=0.1.0 sh
```

It leaves the profile of the shell as it is: when the directory is not in
`PATH`, as `~/.local/bin` is not on macOS, it prints the line to add. To
read the script before it runs:

```sh
curl -fsSLO https://opstruss.github.io/install.sh
less install.sh
sh install.sh
```

The checksums come from the same release as the archive, so they catch a
broken download; the build attestation of a [release](#from-a-release)
also says where the archive was built.

## With mise

[mise](https://mise.jdx.dev) pins the version of OpsTruss in the
`mise.toml` of a project, next to the versions of the tools that the
project runs, such as `tofu`:

```sh
mise use github:opstruss/opstruss@0.1.0
```

`mise use -g` installs it for every directory.

## From a release

Every [release](https://github.com/opstruss/opstruss/releases) has an
archive per platform, `checksums.txt`, and a build attestation of each
archive. With the [GitHub CLI](https://cli.github.com):

```sh
version=0.1.0
archive=opstruss_${version}_linux_amd64.tar.gz
gh release download "v$version" --repo opstruss/opstruss --pattern "$archive" --pattern checksums.txt
sha256sum --ignore-missing -c checksums.txt
gh attestation verify "$archive" --repo opstruss/opstruss
tar -xzf "$archive" opstruss
mkdir -p ~/.local/bin
install opstruss ~/.local/bin/
```

On macOS, `shasum -a 256 --ignore-missing -c checksums.txt` checks the
archive, and the archive is `opstruss_${version}_darwin_arm64.tar.gz` on
Apple silicon. `~/.local/bin` must be in `PATH`, which macOS does not do
by itself: add `export PATH="$HOME/.local/bin:$PATH"` to the profile of
the shell, or install it with `sudo install opstruss /usr/local/bin/`.

## With Go

Go 1.27 or newer builds it from source:

```sh
go install github.com/opstruss/opstruss@latest
```

## Check

```sh
opstruss version
```

`opstruss --version` prints the same. `opstruss doctor`, in a project,
says whether the programs that the project needs are in `PATH`, and where
the key of this machine is.

## Upgrade

Install the new version the same way: run the install script again, or
`mise use github:opstruss/opstruss@<version>`. A patch release keeps every
project, component, and plugin working; a minor one, such as from 0.1 to
0.2, may ask for a change, which the upgrade notes of the
[changelog](https://github.com/opstruss/opstruss/blob/main/CHANGELOG.md)
name, and always reads the state of an earlier one, as
[Compatibility](../reference/compatibility) says. A daemon keeps running the binary
that started it: run `opstruss stop`, then `opstruss up -d`, in each
project whose daemon runs.

## Shell completion

`opstruss --completion <shell>` prints the completion script for bash,
zsh, or fish, which completes commands, the tasks of the project, units,
stacks, and runs:

```sh
# bash, in ~/.bashrc
source <(opstruss --completion bash)
# zsh, in ~/.zshrc
source <(opstruss --completion zsh)
# fish
opstruss --completion fish > ~/.config/fish/completions/opstruss.fish
```

## Editor support

The schema of `opstruss.yaml` gives completion and checks in editors
that use the YAML language server, such as VS Code with the YAML
extension. `opstruss init` writes the line that names it at the top of
the file:

```yaml
# yaml-language-server: $schema=.opstruss/schema.json
```

Each command that reads the project writes that file again when what
the project uses changes, so each `uses:` completes the names, and each
`with:` the inputs of the plugin, component, or task beside it, with
their descriptions. In a fresh clone, `opstruss init`, or any command
that reads the project, writes it. An include file in a
subdirectory names it from there, as `$schema=../.opstruss/schema.json`.

The schema without what a project uses is
`https://opstruss.github.io/v0.2/schema/project.json`, and that of
`opstruss.plugin.yaml` is `plugin.json` in the same place.

## Files and directories

| Path | Holds | Back up |
|---|---|---|
| `.opstruss/` of a project | the state of its stacks, the records and logs of its runs, the daemon of each stack, the schema for editors | `.opstruss/state/` |
| `~/Library/Application Support/opstruss/age/keys.txt` on macOS, `~/.config/opstruss/age/keys.txt` on Linux | the age key of this machine, which opens the sensitive values of the state; `$OPSTRUSS_AGE_KEY_FILE` names another file | yes |
| `~/.opstruss/` | the cache of fetched plugins, and the id of this machine | no |

`opstruss doctor` shows where the age key is.

## Uninstall

Take the stacks down first, with `opstruss destroy --stack <stack>` in
each project, and stop their daemons with `opstruss stop`. Then remove
the binary (`mise uninstall github:opstruss/opstruss`, or the file you
installed) and `~/.opstruss/`. The age key and `.opstruss/` of each
project are the only way to open what the state keeps; remove them only
when no stack of any project needs them.

## Without mise

mise is one way to put OpsTruss and the tools of a project in `PATH`, and
to load a `.env` file. OpsTruss needs neither: any package manager can
install the tools, since `requires:` only checks that a program is in
`PATH`, and `doctor` shows where each one is. The pages that use mise say
what to do without it.
