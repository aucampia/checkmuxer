# checkmuxer

[![Validate](https://github.com/aucampia/checkmuxer/actions/workflows/validate.yml/badge.svg?branch=main)](https://github.com/aucampia/checkmuxer/actions/workflows/validate.yml?query=branch%3Amain) [![Release](https://img.shields.io/github/v/release/aucampia/checkmuxer)](https://github.com/aucampia/checkmuxer/releases/latest) [![Release date](https://img.shields.io/github/release-date/aucampia/checkmuxer?display_date=published_at)](https://github.com/aucampia/checkmuxer/releases/latest) [![License](https://img.shields.io/github/license/aucampia/checkmuxer)](https://github.com/aucampia/checkmuxer/blob/main/LICENSE) [![Go version](https://img.shields.io/github/go-mod/go-version/aucampia/checkmuxer)](https://github.com/aucampia/checkmuxer/blob/main/go.mod) [![Coverage](https://raw.githubusercontent.com/aucampia/checkmuxer/badges/.badges/main/coverage.svg)](https://github.com/aucampia/checkmuxer/blob/main/.testcoverage.yml) [![Branch coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/aucampia/checkmuxer/badges/.badges/main/branch-coverage.json)](https://github.com/aucampia/checkmuxer/tree/main/tools/branchcover) <!-- rumdl-disable-line MD013 -->

Splits one monolithic CI job into fine-grained GitHub checks: it reports each
step of a Taskfile, a script, a build tool or any other tool that runs steps
as its own check run, uploads SARIF to code scanning, and closes out the checks
a cancelled job leaves behind.

<!-- demo-video:begin -->
<!-- demo-video:end -->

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
covers pinning a version, as for CI, downloading and verifying a release, and
what each way needs.

## Quick start

Try it against a fake GitHub API, with no GitHub involved:

```console
checkmuxer github fake run -- checkmuxer run -- echo hello
```

[`docs/reporting.md`](https://github.com/aucampia/checkmuxer/blob/main/docs/reporting.md#workflow)
shows how to wire it into a workflow,
[`docs/integration.md`](https://github.com/aucampia/checkmuxer/blob/main/docs/integration.md)
how a tool's steps reach it, and
[`docs/tools/README.md`](https://github.com/aucampia/checkmuxer/blob/main/docs/tools/README.md)
how to use it with each tool.

## Troubleshooting

When checkmuxer runs the command but reports nothing, look in the job log, where
it says why it stopped reporting, such as an API request GitHub refused.
Otherwise it is missing one of the things it needs to report, which
[`docs/reporting.md`](https://github.com/aucampia/checkmuxer/blob/main/docs/reporting.md)
lists.

See
[CONTRIBUTING.md](https://github.com/aucampia/checkmuxer/blob/main/CONTRIBUTING.md)
to work on checkmuxer and
[SPEC.md](https://github.com/aucampia/checkmuxer/blob/main/SPEC.md) for its
design.
