# mise

## Summary

[mise](https://mise.jdx.dev/) runs the tasks of a `mise.toml`, each a
command or a list of them, with dependencies run in parallel. Its tasks are
commands, and it names the running task in `MISE_TASK_NAME`, so wrapping
each command suits it best. [`examples/mise/`](../../examples/mise/) is its
example.

## Wrapping each command

mise sets `MISE_TASK_NAME` in each task's environment, so `run` takes the
check name from it when `--name` isn't given:

<!-- example: examples/mise/mise.toml -->

```toml
[tasks.lint]
run = "checkmuxer run -- ruff check ."

[tasks.test]
run = [
  "checkmuxer run --name test-unit -- pytest tests/unit",
  "checkmuxer run --name test-integration -- pytest tests/integration",
]
```

A task with more than one command needs `--name` on each, or they report as
one check name twice. `mise run --continue-on-error` keeps going after a
failure, so every check reports, as `make -k` does. Without it, mise stops
the other tasks running in parallel, whose checks then report as
`cancelled`.

mise has nothing like go-task's `defer:` to run an `end` after a failing
command in a list. A multi-line `run` string runs as one script, so it can
do the end with an `EXIT` trap instead, as in a shell script, as tried with
mise 2026.12.3. `set -o pipefail` needs a shell that has it, which dash
before 0.5.13, Debian's and Ubuntu's `sh`, doesn't, so the task runs under
bash. The traps for `HUP`, `INT` and `TERM` matter here, since mise sends
`SIGTERM` to the other tasks when one fails, as
[Cancelled runs](../integration.md#cancelled-runs) says:

<!-- example: examples/mise/mise.toml -->

```toml
[tasks.docs]
shell = "bash -c"
run = """
set -eu -o pipefail
checkmuxer begin docs
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'checkmuxer end docs "$?"' EXIT
uv sync --group docs 2>&1 | checkmuxer tee docs
sphinx-build -W -b html docs build/html 2>&1 | checkmuxer tee docs
sphinx-build -b doctest docs build/doctest 2>&1 | checkmuxer tee docs
"""
```

The same with FIFOs, where a whole stretch is redirected once with `exec`,
since the script is a real shell with fds above 2. Since this runs under
mise, the FIFOs' output reaches the job log when `end` prints it, rather
than as it comes:

<!-- example: examples/mise/mise.toml -->

```toml
[tasks.docs-fifo]
run = """
set -eu
checkmuxer begin --fifo docs-fifo
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'rc=$?; exec >&3 2>&4; checkmuxer end docs-fifo "$rc"' EXIT
exec 3>&1 4>&2 \
  >>"$(checkmuxer fifo docs-fifo stdout)" \
  2>>"$(checkmuxer fifo docs-fifo stderr)"
uv sync --group docs
sphinx-build -W -b html docs build/html
sphinx-build -b doctest docs build/doctest
"""
```

The `begin`, `trap` and `exec` lines can also be one `eval`:

<!-- example: examples/mise/mise.toml -->

```toml
[tasks.docs-eval]
run = """
set -eu
eval "$(checkmuxer begin --fifo --eval docs-eval)"
uv sync --group docs
sphinx-build -W -b html docs build/html
sphinx-build -b doctest docs build/doctest
"""
```

- **Benefits**: exact status and output per check, with the check's name
  from `MISE_TASK_NAME`, so a one-command task needs only the bare prefix.
- **Drawbacks**: a check of several commands needs a script with traps, and
  under mise the FIFOs' output reaches the job log only at the end.
- **Each step passes or fails as its own check**: exactly.
- **Each check's details and output**: exactly.

## Splitting by prefixes

**Planned**, as [Splitting by prefixes](../integration.md#splitting-by-prefixes)
describes. `mise run --output prefix` puts the task's name in front of each
line, live, keeping stdout and stderr apart, and adds lines of its own, on
stderr, that start and end each task. Tried with mise 2026.12.11, with
`--continue-on-error`:

```text
[lint] $ echo lint out; echo lint err >&2
[test] $ echo test out; sleep 0.3; echo test err >&2; exit 3
[lint] lint out
[lint] lint err
[lint] Finished in 3.7ms
[test] test out
[test] test err
ERROR 1 task(s) failed:
[test] exited with status 3
[test] ERROR task failed
```

So `[task] $ ...` starts a task's check, `[task] Finished in ...` passes it,
and `[task] exited with status N` fails it with its exit code.

- **Benefits**: no checkmuxer in `mise.toml`; one
  `checkmuxer run --split -- mise run -c -o prefix validate` makes a check
  per task, with exact status.
- **Drawbacks**: a task of several checks, such as `test`, reports as one.
  `--no-timings` drops the `Finished` line that marks a pass, and without
  `--continue-on-error` mise kills the other tasks when one fails, with no
  line to end them.
- **Each step passes or fails as its own check**: exactly, per task.
- **Each check's details and output**: exactly, per task.

## Marker lines

**Planned**. mise has no template for a line after each task, so a task
would print its markers itself, from an `EXIT` trap, as it ends a check with
`checkmuxer end` today. That keeps checkmuxer out of the task but costs as
many lines as `begin` and `end`, and
[splitting by prefixes](#splitting-by-prefixes) needs none.

## Methods that don't work

- **Splitting by delimiters alone**: `--output keep-order` prints each
  task's lines together, but within a task stderr can come before stdout,
  and `--output summary` hides the output of tasks that pass. The prefixes
  are what keep tasks apart.
- **OpenTelemetry spans and JSON event streams**: mise exports no spans and
  writes no events about the tasks it runs.

## The example

[`examples/mise/`](../../examples/mise/) runs its checks with
`mise run --continue-on-error validate`, so a failure doesn't cancel the
other checks:

```sh
task example:mise:gha:exec -- mise run --continue-on-error validate
task example:mise:gha:exec -- mise run docs-fifo
```
