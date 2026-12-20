# Bash

## Summary

A bash script can run a project's checks itself, each a command or a stretch
of commands, and all three [methods](../integration.md) work in it. Making
each check a function, run in a subshell, scopes its traps and redirects to
that check.

## Wrapping a command

Each command that should be a check runs under `checkmuxer run`. The script
carries on after a failure, so every check reports, and exits non-zero if
any failed:

```bash
#!/usr/bin/env bash
set -Eeuo pipefail

lint() { checkmuxer run --name lint -- ruff check .; }
test() { checkmuxer run --name test -- pytest tests; }
shellcheck_() {
    checkmuxer run --name shellcheck -- bash -Eeuo pipefail -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
}

status=0
for check in lint test shellcheck_; do
    set +e
    (
        set -e
        "${check}"
    )
    [[ $? -eq 0 ]] || status=1
    set -e
done
exit "${status}"
```

`set -e` is switched back on inside the subshell, since bash ignores `-e` in
a function called as `f || status=1`, so a failing command wouldn't stop the
check. The functions below are run the same way.

## Bracketing commands

A stretch of commands makes one check with `begin` and `end`, with an `EXIT`
trap doing the end, so it runs after a failure too. A brace group sends the
whole stretch through one `tee`, and `pipefail` keeps a failing command's
exit code through the pipe. The traps for `HUP`, `INT` and `TERM` give the
`EXIT` trap the signal's exit code, as
[Cancelled runs](../integration.md#cancelled-runs) says:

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
    } 2>&1 | checkmuxer tee docs
}
```

A brace group on the left of a pipe runs in a subshell, so variables it sets
are gone after it.

## Redirecting a script

A function that is one check can redirect the rest of itself into the FIFOs
instead. It saves its stdout and stderr on fds 3 and 4, points them at the
FIFOs with `exec`, and puts them back before `end`. There is no pipe and no
subshell, so variables survive and no `pipefail` is needed:

```bash
docs() {
    checkmuxer begin --fifo docs
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'rc=$?; exec >&3 2>&4; checkmuxer end docs "$rc"' EXIT
    exec 3>&1 4>&2 \
        >>"$(checkmuxer fifo docs stdout)" \
        2>>"$(checkmuxer fifo docs stderr)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
}
```

`eval "$(checkmuxer begin --fifo --eval NAME)"` does that setup in one line,
as [Redirecting a script](../integration.md#redirecting-a-script) shows:

```bash
docs() {
    eval "$(checkmuxer begin --fifo --eval docs)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
}
```

Its traps replace any the function already has, so a function with its own
writes the lines itself, as above.

## Example

[`examples/bash/`](../../examples/bash/) has a `checks.sh` that uses each of
these, and runs against a fake GitHub API with, for all checks or those
named:

```sh
task example:bash:gha:exec -- ./checks.sh
task example:bash:gha:exec -- ./checks.sh lint docs-fifo
```
