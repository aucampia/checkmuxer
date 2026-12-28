# checkmuxer

[![Validate](https://github.com/aucampia/checkmuxer/actions/workflows/validate.yml/badge.svg?branch=main)](https://github.com/aucampia/checkmuxer/actions/workflows/validate.yml?query=branch%3Amain) [![License](https://img.shields.io/github/license/aucampia/checkmuxer)](LICENSE) [![Go version](https://img.shields.io/github/go-mod/go-version/aucampia/checkmuxer)](go.mod) [![Coverage](https://raw.githubusercontent.com/aucampia/checkmuxer/badges/.badges/main/coverage.svg)](.testcoverage.yml) [![Branch coverage](https://img.shields.io/endpoint?url=https://raw.githubusercontent.com/aucampia/checkmuxer/badges/.badges/main/branch-coverage.json)](tools/branchcover) <!-- rumdl-disable-line MD013 -->

Splits one monolithic CI job into fine-grained GitHub checks: it reports each
step of a Taskfile, a script, a build tool or any other tool that runs steps
as its own check run, uploads SARIF to code scanning, and closes out the checks
a cancelled job leaves behind.

## Install

checkmuxer has no release yet. Build it from a checkout with Go:

```console
go build -o checkmuxer .
```

## Quick start

Try it against a fake GitHub API, with no GitHub involved:

```console
./checkmuxer github fake run -- task validate
```

[`docs/reporting.md`](docs/reporting.md#workflow) shows how to wire it into
a workflow, [`docs/integration.md`](docs/integration.md) how a tool's steps
reach it, and [`docs/tools/README.md`](docs/tools/README.md) how to use it
with each tool.

## Troubleshooting

When checkmuxer runs the command but reports nothing, look in the job log,
where it says why it stopped reporting, such as an API request GitHub
refused. Otherwise it is missing one of the things it needs to report, which
[`docs/reporting.md`](docs/reporting.md) lists.

See [CONTRIBUTING.md](./CONTRIBUTING.md) to work on checkmuxer and
[SPEC.md](./SPEC.md) for its design.
