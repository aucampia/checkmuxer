# Integration

How a tool's steps reach checkmuxer, and what that gives for its two main
goals in [`SPEC.md`](../SPEC.md#goals): each step passing or failing as its
own check, and each check showing its failure's details and its own output.
[`tools/`](tools/) has a page per tool. The command line is in
[`cli.md`](cli.md).

Today a tool's steps reach checkmuxer one way: by wrapping each command,
with `run` around a command, or `begin`, `tee`, `fifo` and `end` around
several. That works with anything that runs commands.

## Wrapping each command

The tool runs each step as a command of its own, and the command, or the
commands around it, call checkmuxer. Nothing of checkmuxer's is in the tool
itself, but each step that should be a check has to be a command the tool
runs, rather than a step the tool runs inside itself.

- **Each step passes or fails as its own check**: exactly, from the
  command's exit code.
- **Each check's details and output**: exactly, the command's own output,
  with findings from SARIF or GitLab Code Quality as annotations.

### One command: `run`

`checkmuxer run --name NAME -- COMMAND...` runs the command as a check of its
own. Under GitHub Actions it reports the check when the command starts and
when it ends, with its exit code and the tail of its output; elsewhere it
only runs the command, so the prefix can stay in place for local runs, as
long as checkmuxer is installed there too. Where it isn't, the prefix can be
made conditional on `GITHUB_ACTIONS`, as checkmuxer's own Taskfile does.
`run` passes its stdin to the command, and keeps the command's stdout and
stderr apart.

Without `--name`, `run` takes the check's name from the tool, where the tool
says which of its tasks is running: `MISE_TASK_NAME` under mise, and
`npm_lifecycle_event` under npm.

A prefix wraps one command, so it can't cover a pipeline or a script. Those
go to a shell as one command, `bash -c '...'` or `bash` with the script on
stdin, under one `run`:

```sh
checkmuxer run --name shellcheck -- bash -Eeuo pipefail -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
```

### Findings

A tool that writes SARIF to stdout, as zizmor does, is run with
`--findings-format sarif`. Its findings become annotations on the lines they
name and are listed in the check run, and a finding fails the check even when
the tool exits 0. `--findings-format gitlab` does the same for GitLab Code
Quality JSON, which ty writes. A tool that writes its report to a file rather
than to stdout, as Checkstyle and PMD do, names it with `--findings-file`,
and its stdout goes to the job log as usual:

```sh
checkmuxer run --name checkstyle --findings-format sarif --code-scanning \
  --findings-file target/checkstyle-result.sarif -- mvn checkstyle:check
```

A report left from an earlier run doesn't count: the file has to be written
while the command runs, or the check fails. `--code-scanning` also uploads the
SARIF to code scanning, which needs `security-events: write`, and on a private
repository GitHub Code Security; without it, the annotations still show in the
pull request.

### Several commands: `begin`, `tee` and `end`

`checkmuxer begin NAME` and `checkmuxer end NAME EXIT_CODE` bracket any
number of commands as one check. The commands pipe their output into
`checkmuxer tee NAME` to put it in the check run. One pipe keeps stdout and
stderr in the order they were written, and `set -o pipefail` keeps the
command's own exit code. The `end` has to run after a failing command too,
from the tool's own way of running something at the end, such as go-task's
`defer:`, a shell's `EXIT` trap or Python's `finally:`, with the exit code of
the command that failed. The script stops at its first failure, with
`set -e`, so that failure's exit code is what the trap passes on.

```sh
set -Eeuo pipefail
checkmuxer begin docs
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'checkmuxer end docs "$?"' EXIT
{
    uv sync --group docs
    sphinx-build -W -b html docs build/html
} 2>&1 | checkmuxer tee docs
```

### FIFOs: `begin --fifo` and `fifo`

`begin --fifo NAME` instead opens a FIFO for stdout and one for stderr, which
`checkmuxer fifo NAME stdout|stderr` names, and a collector reads them in the
background. Commands redirect into them, which keeps stdout and stderr apart
and needs no pipe, so no `pipefail`. Their order relative to each other is
only kept as checkmuxer reads them. The redirects append, with `>>`: outside
GitHub Actions there is no collector, `checkmuxer fifo` names `/dev/stdout`
and `/dev/stderr`, and `>` onto those would truncate a file the output goes
to.

The collector echoes the output to the job log as it reads it, through the
output `begin` was given. Under mise, which waits for a command's output to
close before running the next `run` entry when it runs tasks in parallel,
that would hang, so there the collector holds no pipe and `end` prints the
output instead. `--job-log live` or `--job-log at-end` chooses either.

### One line: `begin --fifo --eval`

`begin --fifo --eval NAME` prints the shell code that sets the FIFOs up for
the rest of a script, with `exec`, and ends the check from an `EXIT` trap, so
`eval` does the setup in one line. It sets no shell options, so `set -e`
stops the script at its first failure, whose exit code the trap passes on:

```sh
set -Eeuo pipefail
eval "$(checkmuxer begin --fifo --eval docs-eval)"
uv sync --group docs
sphinx-build -W -b html docs build/html
```

It needs a real shell, and its traps replace any the script already has;
[`tools/bash.md`](tools/bash.md) shows what it prints.

### Cancelled runs

A check ended from an `EXIT` trap also traps `HUP`, `INT` and `TERM`, with
`exit 129`, `exit 130` and `exit 143`, so a cancelled run reports as
`cancelled`: without them, bash runs the `EXIT` trap with `$?` 0 when a
signal stops the script, which `end` would report as `success`, and busybox
`sh` doesn't run it at all. mise sends `SIGTERM` to a task's process group
when another task fails, so this matters there too. A Python runner passes
130 to `end` on `KeyboardInterrupt` for the same reason.

### Nesting

`run` inside another `run`, such as a `validate` task wrapped in a check that
calls wrapped subtasks, reports both: the outer check covers the whole run,
and each inner one its own step. Only the leaves are usually wanted, so only
the leaves should be wrapped.
