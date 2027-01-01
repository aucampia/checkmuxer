# Installing checkmuxer

checkmuxer runs on Linux and macOS, on amd64 and arm64, and each
[release](https://github.com/aucampia/checkmuxer/releases) has binaries for
those four. The Linux ones are static, so they also run in containers without
glibc, such as Alpine's. It doesn't build for Windows.

Below, `X.Y.Z` stands for the version of a release.

## mise

[mise](https://mise.jdx.dev/) installs the release's binary, and checks its
[attestation](#download) as it does.

In a project, and so in CI, pin a version in `.mise.toml`:

```toml
[tools]
"github:aucampia/checkmuxer" = "X.Y.Z"
```

`mise install` installs it, and `mise exec -- checkmuxer` runs it, as plain
`checkmuxer` does in a shell with mise activated.

For your own use everywhere, or to run it once:

```sh
mise use -g github:aucampia/checkmuxer
mise exec github:aucampia/checkmuxer@X.Y.Z -- checkmuxer --version
```

Without a version, or with `@latest`, mise by default passes over a release
less than 24 hours old, and fails when every release is that new, as its
[`minimum_release_age`](https://mise.jdx.dev/configuration/settings.html#minimum_release_age)
setting says. Name the version to get it sooner.

## GitHub Actions

In a workflow that uses neither mise nor Go, the repository's action installs a
release on Linux and macOS runners, on amd64 and arm64, and puts `checkmuxer`
on `PATH` for the job's later steps:

```yaml
- uses: aucampia/checkmuxer@<sha> # vX.Y.Z
```

Each release's notes show this step with its commit SHA, ready to paste. The
action installs the release it belongs to, so its ref is the only thing to pin,
and [Renovate](https://docs.renovatebot.com/) and
[Dependabot](https://docs.github.com/en/code-security/dependabot) update it.

Both inputs are optional:

- **`version`**: another release, exactly, such as `0.2.0` or `v0.2.0`. There
  is no `latest` and there are no ranges. Leave the input out, rather than
  passing it empty, to get the action's own release.
- **`token`**: a github.com token, which reads the release and its attestation,
  and needs no permissions. On github.com it defaults to `github.token`.
  Elsewhere, such as on GitHub Enterprise Server, whose own token isn't sent to
  github.com, pass one, or the step fails.

The outputs are `version`, as `vX.Y.Z`, and `path`, the binary's absolute path,
such as for mounting the static Linux binary into a container.

The action needs the [GitHub CLI](https://cli.github.com/) 2.68.0 or newer,
which GitHub's runners have. It checks the archive's [attestation](#download),
which has to be from this repository's release workflow on `main`, and the
binary's version, and fails without adding anything to `PATH` when either is
wrong.

## Go

With Go, build a release from source:

```sh
go install github.com/aucampia/checkmuxer@latest
```

`@vX.Y.Z` in place of `@latest` picks a version. The binary goes to `GOBIN`, or
`$(go env GOPATH)/bin`, which has to be on `PATH`. checkmuxer needs the Go
version its [`go.mod`](../go.mod) names; a Go that is older downloads it,
unless `GOTOOLCHAIN` stops it.

`go run` runs it without installing it:

```sh
go run github.com/aucampia/checkmuxer@latest --version
```

`go run` exits with 1 whenever the program fails, whatever the program's exit
code, so don't use it to wrap a tool whose exit code matters.

## Go tool

A Go project can pin checkmuxer in its `go.mod`, and run it with `go tool`:

```sh
go get -tool github.com/aucampia/checkmuxer@latest
go tool checkmuxer --version
```

checkmuxer's dependencies join the project's `go.mod`, where they can raise the
versions of the ones the project has, and its `go` line is raised to
checkmuxer's if it is older. Unlike `go run`, `go tool` exits with
checkmuxer's exit code.

## Download

With the [GitHub CLI](https://cli.github.com/), download the archive for your
platform from the latest release, here Linux on amd64, into an empty directory,
and check its attestation, which shows that a GitHub Actions workflow of this
repository built it:

```sh
gh release download -R aucampia/checkmuxer -p '*_linux_amd64.tar.gz'
gh attestation verify checkmuxer_*_linux_amd64.tar.gz --repo aucampia/checkmuxer &&
  tar -xzf checkmuxer_*_linux_amd64.tar.gz checkmuxer
```

The other platforms are `linux_arm64`, `darwin_amd64` and `darwin_arm64`. To
get another release than the latest, name its tag after `download`, as in
`gh release download vX.Y.Z -R aucampia/checkmuxer -p '*_linux_amd64.tar.gz'`.
Then move `checkmuxer` to a directory on `PATH`.
Each release also has a `checksums.txt`.

## Shells

[`checkmuxer run`](integration.md#wrapping-a-command) in front of a command
works whatever shell calls it. The bash code on the
[tool pages](tools/README.md) that uses `begin --eval`, the FIFOs or traps
needs bash 4.4 or newer; on Linux it can also be written for
[plain `sh`](#plain-sh-on-linux).

### macOS

The bash that comes with macOS, which is its `/bin/sh` too, is 3.2, which
checkmuxer doesn't support for such scripts. Install a newer one, as with
[Homebrew](https://brew.sh/):

```sh
brew install bash
```

Start a script with `#!/usr/bin/env bash`, which takes the first `bash` on
`PATH`, rather than with `#!/bin/bash` or `#!/bin/sh`. A tool that runs its
steps with `/bin/sh`, as make, mise and npm do by default, has to be told to use
bash.

The repository's [GitHub Action](#github-actions) also runs with the bash that
comes with macOS.

### Plain `sh` on Linux

The [integration methods](integration.md) also work from a script in dash or
busybox `sh`, with two things to mind:

- **`pipefail`**: dash before 0.5.13 has none, unless its distribution added
  it, as Debian 13 did. Without it, a command piped into `checkmuxer tee` loses
  its exit code, so use the FIFOs there, as with `begin --fifo --eval`.
- **Signals**: neither runs the `EXIT` trap when a signal stops the script,
  which the traps that `--eval` prints see to,
  [with an exception](integration.md#traps-and-eval). In traps written by hand,
  keep the traps for `HUP`, `INT` and `TERM`, and in place of `$BASHPID`, which
  neither has, use `$$` in a script of its own, or `$(exec sh -c 'echo $PPID')`
  in a subshell, as [Cancelled runs](integration.md#cancelled-runs) says.
