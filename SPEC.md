# checkmuxer

Splits one monolithic CI job into fine-grained GitHub checks: it reports each
step of a Taskfile, a script, a build tool or any other tool that runs steps
as its own check run, uploads SARIF to code scanning, and closes out the checks
a cancelled job leaves behind.

## Why

One job that runs `task validate` is quick to set up and cheap to run, but a
PR shows it as one check: a failure says only that something failed, and
branch protection can't require one tool's check without the others. One job
per tool fixes that at the cost of a runner, a checkout and a tool install
each. checkmuxer keeps the one job and reports each step inside it as its own
check run, whether the steps are commands a runner calls one by one or steps
a build tool, monorepo runner or container build runs itself.

## Goals

In order, so that a later goal gives way to an earlier one:

- **Each step passes or fails as its own check**: the main goal. A tool's
  run reports each of its steps as a check of its own, passing or failing as
  the step did, in parallel runs too.
- **Each check's details and output**: a secondary goal. Each check also
  shows its failure's details and its own output. Where a tool makes that
  possible only roughly, a way of integrating that gets each check's status
  right is still enough.
- **The build stays standard**: whatever hooks checkmuxer into a tool is
  opt-in from the command line, and the build works without checkmuxer.
- **Generic over tool-specific**: each way of integrating works for any tool
  that produces its kind of input, and a tool is a preset of it rather than a
  special case. Flags cover what a preset doesn't, without a config file.

[`docs/integration.md`](docs/integration.md) has the ways of integrating and
what each gives for the first two goals.

## Commands

- `run` runs a command as a check run of its own.
- `begin`, `tee`, `fifo` and `end` make one check run of several commands.
- `finalize` closes out, at the end of the job, the check runs it left open.
- `github app create`, `install`, `uninstall` and `delete` register a GitHub
  App for checkmuxer, install it on repositories with their credentials, and
  take it away; `github app key list`, `rotate` and `forget` look after its
  keys; and `github app setup` does `create` and `install` in one go.
- `github fake run` and `github fake serve` serve a fake GitHub API, to try
  checkmuxer without GitHub.

The details are in these docs:

- [`docs/cli.md`](docs/cli.md): the command line, and what each command does.
- [`docs/output.md`](docs/output.md): the result line and colour.
- [`docs/reporting.md`](docs/reporting.md): when checkmuxer reports to GitHub,
  the environment it reads, and wiring it into a workflow.
- [`docs/state.md`](docs/state.md): the journal, sessions and each command's
  case.
- [`docs/github-app.md`](docs/github-app.md): what the `github app` commands
  rely on GitHub for, and why they behave as they do.
- [`docs/integration.md`](docs/integration.md): the ways a tool's steps
  reach checkmuxer.
- [`docs/tools/`](docs/tools/): each tool, the ways that work with it, which
  suits it best, and its example.
- [`docs/decisions.md`](docs/decisions.md): settled design decisions.

## State

Commands that report append records to a journal in the state directory,
one `write()` each on a file opened with `O_APPEND`, and take a `flock` where
they decide from the journal before appending. `begin`, `tee`, `fifo` and
`end` find their session by check name and the process's session id, so two
terminals running the same tasks don't touch each other's checks. Without
reporting, nothing is read or written. [`docs/state.md`](docs/state.md) has
the records and each command's case.

## Architecture

checkmuxer is one static Go binary whose commands are short-lived processes
called from inside a CI job: `run` wraps a command, `begin`, `tee` and `end`
bracket several, and `finalize` closes the job. They share
nothing but the journal in the state directory, and reach GitHub through the
REST API with a token picked from the environment or minted from a GitHub
App's key. The `github app` commands run outside CI, with `gh`'s login, and
keep an App record of each owner's app in the data directory.

## Open questions

Settled decisions are in [`docs/decisions.md`](docs/decisions.md), among them
why a GitHub App rather than `GITHUB_TOKEN` or a personal access token.

- [x] Whether a GitHub App's `redirect_url` may be `http://127.0.0.1`, which
  `github app setup` depends on: it may, as the first run of it showed.
