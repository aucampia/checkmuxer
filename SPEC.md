# checkmuxer

Splits one monolithic CI job into fine-grained GitHub checks: it reports each
step of a Taskfile, a script, a build tool or any other tool that runs steps
as its own check run, uploads SARIF to code scanning, and closes out the checks
a cancelled job leaves behind.

## Why

Validation that runs in CI should run locally too, so it is best written in a
tool that runs anywhere, such as a Taskfile, a makefile, a script or a build
tool, which CI then runs as it is. But a job that runs `task validate` shows
on a PR as one check: a failure says only that something failed, without the
detail each step would have had as a step or job of its own in GitHub
Actions, and branch protection can't require one tool's check without the
others. Writing the pipeline in GitHub Actions instead gets that detail, but
the pipeline then runs only in CI, and one job per tool costs a runner, a
checkout and a tool install each. checkmuxer keeps the best of both: the
validation stays in the tool and runs the same locally and in CI, while in CI
the one job reports each step inside it as its own check run, with as much
detail as GitHub Actions would have given it.

## Goals

In order, so that a later goal gives way to an earlier one. Where the code is
known not to hold to a goal or a design principle yet, a "Not yet" item under
it says so.

- **Each step passes or fails as its own check**: the main goal, as making
  checks is why checkmuxer is there. A tool's run reports each of its steps as a
  check of its own, passing or failing as the step did, in parallel runs too.
- **As transparent as possible, everywhere**: checkmuxer doesn't hinder the
  normal flow of your code, in GitHub Actions or outside it. A command or script
  with checkmuxer in place gets the same signals, input and terminal, gives the
  same output and exit code, and ends when it would without it, but for the time
  reporting takes. In a job, checkmuxer adds what it has to say about its checks
  on stderr. Where a method can't do that, the docs say so. Reading findings is
  such a case, on purpose: `run --findings-format` and `findings` take a
  document to report its findings rather than pass it on, and fail on a finding.
  - Not yet: `run`, `tee`, and in a job the code of `begin --eval`, handle
    signals differently from the command or script alone.
  - Not yet: `run` fails a script without a `#!` line, which a shell runs.
  - Not yet: in a job, `run`, `tee` and the FIFOs read on when their stdout is
    closed, so the command isn't stopped.
  - Not yet: in a job, and with `--findings-format` anywhere, `run` waits for
    background processes that hold its output open. The FIFOs are closed on them
    when the check ends. `run` and the FIFOs can reorder stdout and stderr.
  - Not yet: in a job, the code of `begin --eval` puts the script's stdout and
    stderr on one stream, and replaces its traps and file descriptors 3 and 4.
    `--job-log at-end` puts what goes into the FIFOs on stdout too.
  - Not yet: the docs don't say everywhere that a method can't do this.
- **One prefix for most commands**: the same `checkmuxer run --` goes in front
  of at least 80% of the commands people want as checks, and does the right
  thing for each, with what it needs set once for the whole job. What is said
  for a single command is the exception. checkmuxer knows no tool by name for
  this.
  - Not yet: with some tools, such as mise and npm, each task has to pass its
    name on.
  - Not yet: each command that writes findings has to say that it does.
- **Each check's details and output**: each check also shows its failure's
  details and its own output. Where a tool makes that possible only roughly, a
  way of integrating that gets each check's status right is still enough.
- **The build stays standard**: the tool's files stay ordinary ones that run the
  same everywhere, and checkmuxer can still be made optional.
- **Generic over tool-specific**: each way of integrating works for any tool
  that produces its kind of input, and a tool is a page in
  [`docs/tools/`](docs/tools/README.md) that says which options and patterns
  to use, without a config file.

[`docs/integration.md`](docs/integration.md) has how a tool's steps reach
checkmuxer, and what that gives for each check's status, details and output.

## Design principles

checkmuxer goes in front of your commands and in your scripts once, and stays
there. Whether it reports, and what it says when it doesn't, depends on where
the code runs, and by default your commands alone decide how the job ends.

- **Silent outside GitHub Actions**: not reporting is expected there, so
  checkmuxer doesn't mention it. Your code runs as if checkmuxer weren't there:
  the same output, exit code and terminal, nothing left behind and no noticeable
  delay. It needs no condition around it. The exceptions are reading findings,
  as above, piping into `tee`, which does what any pipe does, such as taking
  the terminal away, and redirecting to what `fifo` prints, which fails where
  the stream is a socket. Errors, and warnings about a bad setting, are still
  printed.
  - Not yet: `run` prints a result line there.
  - Not yet: `findings` and `run --findings-format` say there when they find
    nothing.
  - Not yet: `tee` warns there when its stdout is closed early.
  - Not yet: there, when a script's output goes to a file, what it redirects to
    what `fifo` prints can be overwritten.
- **Never silent in GitHub Actions**: checkmuxer is expected to report there.
  When it can't report a check, whatever the reason, it warns on stderr that the
  check isn't reported, and why. Only a job that turns reporting off itself is
  left in peace. Without strict mode, it doesn't change the outcome: your
  commands run, and their exit code counts. Only findings that checkmuxer was
  asked to read, or a document of them that it can't read, can fail a command
  that passed. A usage error, such as a bad value of an option, still stops a
  command, as does a second `begin --eval` in a shell with a check open.
  - Not yet: a job that lacks a setting reporting needs, such as a token, gets
    no warning.
  - Not yet: a job can't say that it turns reporting off.
  - Not yet: a check is left open without a warning when `end` and `finalize`
    read another state directory than `begin` did, or `finalize` is given
    another namespace.
- **Strict makes that a failure**: a job that must have its checks turns strict
  mode on. Where checkmuxer would warn that a check isn't reported, it then
  prints an error and exits 1.
  - Not yet: there is no strict mode.
- **More on request**: verbose output says anywhere what checkmuxer does and
  doesn't do, also where it is silent by default.
  - Not yet: the commands that report have no verbose output.

## Commands

- `run` runs a command as a check run of its own.
- `begin`, `tee`, `fifo` and `end` make one check run of several commands.
- `findings` reports a SARIF or GitLab Code Quality document, in an open check
  or as a check run of its own.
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
- [`docs/integration.md`](docs/integration.md): how a tool's steps reach
  checkmuxer.
- [`docs/tools/README.md`](docs/tools/README.md): how to use it with each
  tool, and its example.
- [`docs/decisions.md`](docs/decisions.md): settled design decisions.

## State

Commands that report append records to a journal in the state directory, one
`write()` each on a file opened with `O_APPEND`, and take a `flock` where they
decide from the journal before appending. `begin`, `tee`, `fifo`, `findings` and
`end` find their session by check name and the process's session id, so two
terminals running the same tasks don't touch each other's checks. Each
[namespace](docs/cli.md#the-namespace) has a journal of its own. Without
reporting, nothing is read or written. [`docs/state.md`](docs/state.md) has the
records and each command's case.

## Architecture

checkmuxer is one static Go binary whose commands are short-lived processes
called from inside a CI job: `run` wraps a command, `begin`, `tee` and `end`
bracket several, `findings` takes a tool's report, and `finalize` closes the
job. They share
nothing but the journal in the state directory, and reach GitHub through the
REST API with a token picked from the environment or minted from a GitHub
App's key. The `github app` commands run outside CI, with `gh`'s login, and
keep an App record of each owner's app in the data directory.

## Open questions

Settled decisions are in [`docs/decisions.md`](docs/decisions.md), among them
why a GitHub App rather than `GITHUB_TOKEN` or a personal access token.

- [x] Whether a GitHub App's `redirect_url` may be `http://127.0.0.1`, which
  `github app setup` depends on: it may, as the first run of it showed.
