# Integration

The ways a tool's steps reach checkmuxer, and what each gives for its two
main goals in [`SPEC.md`](../SPEC.md#goals): each step passing or failing as
its own check, and each check showing its failure's details and its own
output. [`tools/`](tools/) has a page per tool, with the ways that work with
it and which suits it best. The command line is in [`cli.md`](cli.md).

- **Wrapping each command**: `run` around a command, or `begin`, `tee`,
  `fifo` and `end` around several. Works with anything that runs commands.
- **Splitting by delimiters**, planned: a line in the tool's output that
  starts a step, such as Gradle's `> Task :test`.
- **Splitting by prefixes**, planned: a prefix on every line naming its step,
  such as mise's `[lint]`.
- **Marker lines**, planned: lines the tool prints to begin and end a check.
- **OpenTelemetry spans**, planned: checkmuxer receives the spans a tool
  exports, one check per step.
- **JSON event streams**, planned: checkmuxer reads the events a tool writes
  as JSON lines, such as Bazel's Build Event Protocol.

The planned ways are described as they are meant to work, so that each tool's
page can say which would suit it; their flags may change before they are
built.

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
go to a shell as one command, `sh -c '...'` or `sh` with the script on stdin,
under one `run`:

```sh
checkmuxer run --name shellcheck -- sh -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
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
set -eu -o pipefail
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
set -eu
eval "$(checkmuxer begin --fifo --eval docs-eval)"
uv sync --group docs
sphinx-build -W -b html docs build/html
```

It needs a real shell, and its traps replace any the script already has;
[`tools/shell.md`](tools/shell.md) shows what it prints.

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

## Splitting by delimiters

**Planned.** `checkmuxer run --split PRESET|PATTERN -- COMMAND...` would read
the output of one command that runs many steps, and start a new check at
each line that matches the delimiter pattern, such as Gradle's
`> Task :app:test`. The lines up to the next delimiter are that check's
output. An optional status pattern marks a check failed, such as Gradle's
`> Task :app:test FAILED`;
when the command exits non-zero and no check was marked failed, every check
still open fails. Lines before the first delimiter go to a check named as
`run` names one now. Presets would hold the patterns for common tools, and
`--split-name FROM=TO` rename a step's check, so that it keeps a name such as
`checkstyle`. Findings for a split check would come from
`--findings-file NAME=FORMAT:PATH`, read when the check named `NAME` ends.

- **Each step passes or fails as its own check**: as exact as the tool's
  output says which step failed, which build tools' summaries generally do.
- **Each check's details and output**: exact when steps run one after
  another; approximate in a parallel build, where steps' lines interleave
  unless the tool groups them, and a line a step writes outside the tool's
  logging can land in the wrong check.

## Splitting by prefixes

**Planned.** The same `--split`, with `--split-key PATTERN` taking a key from
a prefix on each line, such as mise's `[lint]` under `--output prefix` or a
monorepo runner's task name. The key keeps interleaved steps apart; with no
delimiter, the key alone names the check. Delimiters and prefixes combine,
as for a build that prefixes each line with its module and starts each step
within a module with a delimiter.

- **Each step passes or fails as its own check**: exact where the tool's
  output or a summary it writes says which step failed; with only the
  command's exit code, every step still open when it fails fails.
- **Each check's details and output**: exact, as long as every line of a
  step carries its prefix, which holds for output the tool relays from the
  step's process.

## Marker lines

**Planned.** Any split would also recognise `::checkmuxer begin NAME::` and
`::checkmuxer end NAME CODE::`, printed by the tool or by the commands it
runs, and `--split markers` would split on them alone. Lines between them go
to check `NAME`, which ends with exit code `CODE`, and the marker lines
appear in no check's output. They suit a tool that can print a line from a
template before and after each step, with the step's name and its exit code.

- **Each step passes or fails as its own check**: exact, from `CODE`.
- **Each check's details and output**: exact when steps run one after
  another, and as split by prefix when they run in parallel.

## OpenTelemetry spans

**Planned.** `checkmuxer run --otlp -- COMMAND...` would listen for OTLP
over HTTP on a local port, and set `OTEL_EXPORTER_OTLP_ENDPOINT` and
`OTEL_TRACES_EXPORTER=otlp` for the command, and a variable with the full
traces URL for tools that take it from their own settings. Each span a
preset recognises becomes a check, named from its attributes, passing or
failing as the span's status or a failure attribute says. A span is
exported once it ends, so a check would appear when its step ends, with the
span's start time, rather than when the step starts. Presets would cover
tools whose spans are known; `--otlp-name TEMPLATE` names checks from
attributes for others.

- **Each step passes or fails as its own check**: exact, from the span.
- **Each check's details and output**: none from the span itself, which
  carries no output, so output would come from splitting the same command's
  output, given together with `--split`.

## JSON event streams

**Planned.** `checkmuxer run --events PRESET|@FILE -- COMMAND...` would read
JSON lines that the command writes to its stdout, or to a FIFO checkmuxer
creates and names in `CHECKMUXER_EVENTS_FIFO`, and map each record with a
[jq](https://jqlang.org/) program, built into checkmuxer, to a check
beginning, ending with a status, or getting output. Presets would be jq
programs for known streams, and `@FILE` the user's own.

- **Each step passes or fails as its own check**: exact, as the events say.
- **Each check's details and output**: as much as the stream carries: some
  carry each step's output, others only a path to a log file.

## Several ways in one run

The planned ways would combine in one `run`: a check's status would come
from events, then spans, then splitting, and its output from events, then
splitting, with checks from different ways being one check when their names
are equal. A way that gives nothing usable is ignored, so the next decides.
