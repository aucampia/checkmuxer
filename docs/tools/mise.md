# mise

## Summary

[mise](https://mise.jdx.dev/) runs the tasks of a `mise.toml`, each a
command or a list of them, with dependencies run in parallel. Its tasks are
commands, and it names the running task in `MISE_TASK_NAME`, so all three
[methods](../integration.md) work with it, the last two in a multi-line
`run`. [`examples/mise/`](../../examples/mise/) is its
example.

## Wrapping a command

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

- **Benefits**: the check's name comes from `MISE_TASK_NAME`, so a
  one-command task needs only the bare prefix.
- **Drawbacks**: a check of several commands needs one of the methods
  below.

## Bracketing commands

mise has nothing like go-task's `defer:` to run an `end` after a failing
command in a list. A multi-line `run` string runs as one script, so it can
bracket its commands and do the end with an `EXIT` trap instead, as in a
shell script, as tried with mise 2026.12.3. Such a task runs under bash, with
`shell = "bash -c"`, in strict mode. The traps for `HUP`, `INT` and `TERM`
matter here, since mise sends `SIGTERM` to the other tasks when one fails, as
[Cancelled runs](../integration.md#cancelled-runs) says:

<!-- example: examples/mise/mise.toml -->

```toml
[tasks.docs]
shell = "bash -c"
run = """
set -Eeuo pipefail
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

- **Benefits**: the output keeps the order it was written in, through one
  `tee`.
- **Drawbacks**: the traps, and a `tee` on each command.

## Redirecting a script

A multi-line `run` is a real shell with fds above 2, so the whole script can
be redirected into the FIFOs once, with `exec`. Since this runs under mise,
the FIFOs' output reaches the job log when `end` prints it, rather than as
it comes:

<!-- example: examples/mise/mise.toml -->

```toml
[tasks.docs-fifo]
shell = "bash -c"
run = """
set -Eeuo pipefail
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
shell = "bash -c"
run = """
set -Eeuo pipefail
eval "$(checkmuxer begin --fifo --eval docs-eval)"
uv sync --group docs
sphinx-build -W -b html docs build/html
sphinx-build -b doctest docs build/doctest
"""
```

- **Benefits**: with `eval`, the commands are written as they are, after
  one line of setup.
- **Drawbacks**: under mise, the output reaches the job log only when the
  check ends.

## The example

[`examples/mise/`](../../examples/mise/) runs its checks with
`mise run --continue-on-error validate`, so a failure doesn't cancel the
other checks:

```sh
task example:mise:gha:exec -- mise run --continue-on-error validate
task example:mise:gha:exec -- mise run docs-fifo
```
