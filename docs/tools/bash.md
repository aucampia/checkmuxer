# Bash scripts

## Summary

A bash script that runs a project's checks, one after another, is the tool
here: each check is a command or a stretch of commands in the script, and all
three [methods](../integration.md) work in it.
[`examples/bash/`](../../examples/bash/) is its example, and the other pages
point here for `begin`, `tee` and `end` in a script, which a shell script
shows most plainly.

## Wrapping a command

The script runs in strict mode, `set -Eeuo pipefail`, makes each check a
function and runs each in a subshell, carrying on after a failure so every
check reports, then exits non-zero if any failed. `./checks.sh NAME...` runs
only the checks named:

<!-- example: examples/bash/checks.sh -->

```bash
set -Eeuo pipefail

lint() { checkmuxer run --name lint -- ruff check .; }

shellcheck_() {
    checkmuxer run --name shellcheck -- bash -Eeuo pipefail -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
}

...
status=0
for check in "$@"; do
    ...
    set +e
    (
        set -e
        "${function}"
    )
    [[ $? -eq 0 ]] || status=1
    set -e
done
exit "${status}"
```

The subshell scopes each check's traps and redirects, and runs its `EXIT`
trap when the check ends. `set -e` is switched back on inside it, since bash
ignores `-e` in a function called as `f || status=1`, so a failing command
wouldn't stop the check.

- **Benefits**: one prefix per command.
- **Drawbacks**: the script carries the error handling a task runner would
  do for it: a subshell per check, and `set -e` again inside it.

## Bracketing commands

A stretch of commands makes one check with `begin` and `end`. An `EXIT`
trap does the end, and a brace group sends the whole stretch through one
`tee`, and the script's `pipefail` keeps a failing command's exit code
through the pipe. The traps for `HUP`, `INT` and `TERM` give the `EXIT` trap
the signal's exit code, as
[Cancelled runs](../integration.md#cancelled-runs) says:

<!-- example: examples/bash/checks.sh -->

```bash
docs() {
    checkmuxer begin docs
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'checkmuxer end docs "$?"' EXIT
    {
        uv sync --group docs
        sphinx-build -W -b html docs build/html
        sphinx-build -b doctest docs build/doctest
    } 2>&1 | checkmuxer tee docs
}
```

- **Benefits**: stdout and stderr keep the order they were written in.
- **Drawbacks**: a brace group on the left of a pipe runs in a subshell, so
  variables it sets are gone after it.

## Redirecting a script

A function that is one check can redirect the rest of itself instead. It
saves its stdout and stderr on fds 3 and 4, points them at the FIFOs with
`exec`, and puts them back before `end`. There is no pipe and no subshell, so
variables survive and no `pipefail` is needed. The redirects append, with
`>>`:

<!-- example: examples/bash/checks.sh -->

```bash
docs_fifo() {
    checkmuxer begin --fifo docs-fifo
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    # shellcheck disable=SC2154 # rc is set in the trap itself.
    trap 'rc=$?; exec >&3 2>&4; checkmuxer end docs-fifo "$rc"' EXIT
    exec 3>&1 4>&2 \
        >>"$(checkmuxer fifo docs-fifo stdout)" \
        2>>"$(checkmuxer fifo docs-fifo stderr)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
    sphinx-build -b doctest docs build/doctest
}
```

`begin --fifo --eval NAME` prints that `exec` and `trap` as shell code, so
`eval` does the setup in one line:

<!-- example: examples/bash/checks.sh -->

```bash
docs_eval() {
    eval "$(checkmuxer begin --fifo --eval docs-eval)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
    sphinx-build -b doctest docs build/doctest
}
```

It prints:

<!-- example: begin-fifo-eval-output -->

```sh
exec 3>&1 4>&2 >'/path/to/stdout' 2>'/path/to/stderr'
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'rc=$?; exec >&3 2>&4 3>&- 4>&-; checkmuxer end docs-eval "$rc"' EXIT
```

The traps replace any the script already has, so a script with its own
writes the lines itself. Since `$(...)` captures `begin`'s
stdout, the collector writes both streams to the job log through `begin`'s
stderr, or `$(...)` would wait for it to exit.

- **Benefits**: the commands are written as they are, after one line of
  setup, and variables they set survive.
- **Drawbacks**: stdout and stderr keep their order only as checkmuxer reads
  them, and the traps replace the script's own.

## The example

[`examples/bash/`](../../examples/bash/) has every check as a function in
`checks.sh`, which runs them all, or those named:

```sh
task example:bash:gha:exec -- ./checks.sh
task example:bash:gha:exec -- ./checks.sh lint docs-fifo
```
