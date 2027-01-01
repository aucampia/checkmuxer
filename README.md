# checkmuxer

[![Validate](https://github.com/aucampia/checkmuxer/actions/workflows/validate.yml/badge.svg?branch=main)](https://github.com/aucampia/checkmuxer/actions/workflows/validate.yml?query=branch%3Amain) [![Release](https://img.shields.io/github/v/release/aucampia/checkmuxer)](https://github.com/aucampia/checkmuxer/releases/latest) [![Release date](https://img.shields.io/github/release-date/aucampia/checkmuxer?display_date=published_at)](https://github.com/aucampia/checkmuxer/releases/latest) [![License](https://img.shields.io/github/license/aucampia/checkmuxer)](https://github.com/aucampia/checkmuxer/blob/main/LICENSE) [![Go version](https://img.shields.io/github/go-mod/go-version/aucampia/checkmuxer)](https://github.com/aucampia/checkmuxer/blob/main/go.mod) [![Coverage](https://raw.githubusercontent.com/aucampia/checkmuxer/badges/.badges/main/coverage.svg)](https://github.com/aucampia/checkmuxer/blob/main/.testcoverage.yml) [![Branch coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/aucampia/checkmuxer/badges/.badges/main/branch-coverage.json)](https://github.com/aucampia/checkmuxer/tree/main/tools/branchcover) <!-- rumdl-disable-line MD013 -->

Run your CI pipeline as one command in a GitHub Actions workflow, and see each
step as its own check on GitHub.

## Why checkmuxer

Nobody likes to push and open a PR, wait for CI, and find out that it failed on
something they could have caught before pushing. One way to avoid that is to
have one validation pipeline, such as `task validate` or `make check`, and to
run that same pipeline on your machine and in CI. You, or your coding agent, can
then find and fix problems without waiting for CI, and when the pipeline passes
locally, you can be confident that it will pass on GitHub too.

The problem is that when a pipeline runs as a single command in a single job,
GitHub shows it as a single check. When it fails, the pull request only tells
you that `validate` failed, and you have to search the log to find out whether
it was a linter, the type checker or a test. You can get more detail by
duplicating your local pipeline in a GitHub Actions workflow, but then you have
to maintain both, and they are unlikely to keep doing the same thing.

checkmuxer gives you the detail of a GitHub Actions workflow directly from the
exact same pipeline you use for local validation. Put `checkmuxer run --` in
front of a command, and the command gets a check of its own on GitHub. The pull
request then shows which commands failed and which passed. A failed check also
has the output of its command, and checkmuxer can show findings from SARIF and
GitLab Code Quality reports as annotations in the PR's diff. On your machine,
`checkmuxer run --` just runs the command as it normally would.

## Always in place

checkmuxer is designed to stay in front of your commands and in your scripts. In
GitHub Actions it reports them as checks. Anywhere else it does nothing and says
nothing, on purpose, and your code runs as if it weren't there. `--verbose`
shows what it does, and [`github fake run`](#try-it-offline) tries it out. The
exceptions include
[`tee`](https://github.com/aucampia/checkmuxer/blob/main/docs/cli.md#tee), as a
command piped into it has no terminal, and
[`run --findings-format`](https://github.com/aucampia/checkmuxer/blob/main/docs/cli.md#run),
which prints findings in place of the document and fails on one.
[What to expect](https://github.com/aucampia/checkmuxer/blob/main/docs/integration.md#what-to-expect)
has them all.

It can still be made optional, which is only needed where it isn't installed,
in `sh`, or bash with its default `IFS`:

```sh
${GITHUB_ACTIONS:+checkmuxer run --name lint --} ruff check .
```

Or with go-task:

```yaml
vars:
  CM: '{{if .GITHUB_ACTIONS}}checkmuxer run --{{end}}'
tasks:
  lint: '{{.CM}} ruff check .'
```

## Example

[`demo/`](https://github.com/aucampia/checkmuxer/tree/main/demo) is a small
project whose job formats, tests and lints. In the video, its pull request gets
a check for each as the job runs, and `lint` fails on an unused import.

<!-- demo-video:begin -->

<!-- rumdl-disable-next-line MD034 -->
https://github.com/user-attachments/assets/132fc03e-4fb8-4628-bb5e-b10edd10543d

<!-- demo-video:end -->

The project takes a Taskfile, a workflow and a `.mise.toml`. Its `ruff` and
`pytest` are stand-ins; put your own commands in their place.

### `Taskfile.yml`

<!-- snippet: demo/Taskfile.yml -->
```yaml
version: '3'

env:
  CHECKMUXER_NAME: '{{.TASK}}'

vars:
  CM: '{{if .GITHUB_ACTIONS}}checkmuxer run --{{end}}'

tasks:
  validate:
    cmds:
      - task: format
      - task: test
      - task: lint
  format: '{{.CM}} ruff format --check .'
  test: '{{.CM}} pytest'
  lint:
    env:
      CHECKMUXER_FINDINGS_FORMAT: sarif
    cmds:
      - '{{.CM}} ruff check {{if .GITHUB_ACTIONS}}--output-format sarif {{end}}.'
```
<!-- endSnippet -->

- `CM` puts `checkmuxer run --` in front of each command in GitHub Actions, and
  nothing elsewhere, so `task validate` also works without checkmuxer.
- `CHECKMUXER_NAME` names each check after its task.
- `validate` runs one task after the other and stops at the first failure.
- `format` and `test` pass or fail with their command's exit code.
- `lint` also has `ruff` write SARIF in Actions, which checkmuxer turns into
  annotations. For a linter that doesn't write SARIF, leave out this `env:` and
  `--output-format sarif`, or the check fails.

### `.github/workflows/checks.yml`

```yaml
name: Checks
on:
  pull_request: {}
permissions: {}
concurrency:
  group: ${{ github.workflow }}-${{ github.ref }}
  cancel-in-progress: true
jobs:
  validate:
    name: validate
    runs-on: ubuntu-latest
    timeout-minutes: 10
    permissions:
      contents: read
      checks: write # checkmuxer reports each check as a check run of its own.
    env:
      CHECKMUXER_HEAD_SHA: ${{ github.event.pull_request.head.sha }}
      GITHUB_TOKEN: ${{ github.token }}
    steps:
      - name: Checkout code
        uses: actions/checkout@<sha> # vX
        with:
          persist-credentials: false
      - name: Install task and checkmuxer
        uses: jdx/mise-action@<sha> # vX
        with:
          version: vX.Y.Z
      - name: Run the checks
        run: task validate
      - name: Cancel the checks left open and write the summary
        if: always()
        run: checkmuxer finalize
```

- `checks: write` lets the job's token create check runs. On pull requests from
  forks it can't: checkmuxer warns, and the commands run without being reported.
- `CHECKMUXER_HEAD_SHA` puts the checks on the PR's head. To run on pushes too,
  add `push: {branches: [main]}` under `on:` and make it
  `${{ github.event.pull_request.head.sha || github.sha }}`. Without the branch
  filter, a PR branch gets two runs whose checks share names on one commit. On
  `main`, the `concurrency` block then lets a newer push cancel the run before.
- `GITHUB_TOKEN` is what checkmuxer reports with.
- `mise-action` installs what `.mise.toml` names. Without `version`, it takes a
  recent release of mise by itself.
- `task validate` runs the checks, and `checkmuxer finalize` then cancels any
  left open and writes the job summary.

Replace `<sha> # vX` with the commit and version of a release of each action,
and `vX.Y.Z` with a [release of mise](https://github.com/jdx/mise/releases).
In a matrix, or with several jobs that run checks of the same names, give each a
[namespace](https://github.com/aucampia/checkmuxer/blob/main/docs/reporting.md#matrix-jobs-and-several-jobs).

### `.mise.toml`

```toml
[tools]
task = "3"
"github:aucampia/checkmuxer" = "X.Y.Z"
```

This installs [go-task](https://taskfile.dev/) and checkmuxer in the job, and
on your machine with `mise install`, after which `task` and `checkmuxer` are on
`PATH` in a shell with
[mise activated](https://mise.jdx.dev/getting-started.html#activate-mise).
Replace `X.Y.Z` with a
[release](https://github.com/aucampia/checkmuxer/releases), without the `v`.
Whatever your tasks run has to be installed too.

## Install

With [mise](https://mise.jdx.dev/):

```sh
mise use -g github:aucampia/checkmuxer
```

Or with Go:

```sh
go install github.com/aucampia/checkmuxer@latest
```

In a GitHub Actions job, on Linux or macOS:

```yaml
- uses: aucampia/checkmuxer@<sha> # vX.Y.Z
```

[`docs/installing.md`](https://github.com/aucampia/checkmuxer/blob/main/docs/installing.md)
covers pinning a version, downloading and verifying a release, what each way
needs, and why mise may pass over a release less than a day old.

## Try it offline

`checkmuxer github fake run` runs a command against a fake GitHub API, with no
GitHub involved. In the project above:

```sh
checkmuxer github fake run -- task validate
```

It logs each request the fake gets, and prints the path of a report of the check
runs as GitHub would show them. With no project at hand:

```sh
checkmuxer github fake run -- checkmuxer run -- echo hello
```

## Tools

There is a page on using checkmuxer with each of
[go-task](https://github.com/aucampia/checkmuxer/blob/main/docs/tools/go-task.md),
[make](https://github.com/aucampia/checkmuxer/blob/main/docs/tools/make.md),
[mise](https://github.com/aucampia/checkmuxer/blob/main/docs/tools/mise.md),
[npm](https://github.com/aucampia/checkmuxer/blob/main/docs/tools/npm.md),
[Bash scripts](https://github.com/aucampia/checkmuxer/blob/main/docs/tools/bash.md)
and
[Python](https://github.com/aucampia/checkmuxer/blob/main/docs/tools/python.md).

## Documentation

- [Reporting](https://github.com/aucampia/checkmuxer/blob/main/docs/reporting.md):
  the environment it reads, workflows, GitHub Apps and matrix jobs.
- [Integration](https://github.com/aucampia/checkmuxer/blob/main/docs/integration.md):
  how a tool's steps reach checkmuxer.
- [Command line](https://github.com/aucampia/checkmuxer/blob/main/docs/cli.md)
  and [output](https://github.com/aucampia/checkmuxer/blob/main/docs/output.md).
- [CONTRIBUTING.md](https://github.com/aucampia/checkmuxer/blob/main/CONTRIBUTING.md)
  to work on checkmuxer, and
  [SPEC.md](https://github.com/aucampia/checkmuxer/blob/main/SPEC.md) for its
  design.

## Troubleshooting

A job that doesn't report warns why in its log, such as a setting that is
missing, which
[`docs/reporting.md`](https://github.com/aucampia/checkmuxer/blob/main/docs/reporting.md)
lists, or an API request GitHub refused. Elsewhere, `--verbose` says why nothing
is reported.
