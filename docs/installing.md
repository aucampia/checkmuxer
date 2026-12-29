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
