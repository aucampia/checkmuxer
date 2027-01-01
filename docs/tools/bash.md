# Bash

## Summary

A bash script can run a project's checks itself, each a command or a stretch
of commands, and all three [methods](../integration.md) work in it. Making
each check a function, run in a subshell, scopes its traps and redirects to
that check. The examples need bash
4.4 or newer; see [Shells](../installing.md#shells), for macOS and plain `sh`
too.

## Integration methods

### Wrapping a command

Each command that should be a check runs under `checkmuxer run`.
`run_checks` runs each check function it is given, carries on after a
failure, so every check reports, and fails if any failed; a script ends by
calling it with the names of its checks, as `run_checks lint test_`:

<!-- snippet: bash/code/checks.sh#wrap -->
```bash
set -Eeuo pipefail

lint() { checkmuxer run --name lint -- ruff check .; }
test_() { checkmuxer run --name test -- pytest tests; }
shellcheck_() {
    checkmuxer run --name shellcheck -- bash -Eeuo pipefail -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
}

run_checks() {
    local check status=0
    for check in "$@"; do
        set +e
        (
            set -e
            "${check}"
        )
        [[ $? -eq 0 ]] || status=1
        set -e
    done
    return "${status}"
}
```
<!-- endSnippet -->

`run_checks` turns `-e` off around the subshell so that it can read the
subshell's `$?`, and the subshell turns it on again. Calling the check as
`f || status=1` instead would make bash ignore `-e` in `f`, so a failing
command wouldn't stop the check. The functions below are run the same way.

### Bracketing commands

A stretch of commands makes one check with `begin` and `end`, with an `EXIT`
trap doing the end, so it runs after a failure too. A brace group sends the
whole stretch through one `tee`, and `pipefail` keeps a failing command's
exit code through the pipe. The traps for `HUP`, `INT` and `TERM` give the
`EXIT` trap the signal's exit code, and after `end` it has the shell,
`$BASHPID` as the check may be a subshell, die of that signal, as
[Cancelled runs](../integration.md#cancelled-runs) says:

<!-- snippet: bash/code/checks.sh#bracket-tee -->
```bash
docs_tee() {
    checkmuxer begin docs-tee
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'rc=$?
        trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
        checkmuxer end docs-tee "$rc" || [ "$rc" -ge 129 ]
        case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) "$BASHPID" ;; esac' EXIT
    {
        uv sync --group docs
        sphinx-build -W -b html docs build/html
    } 2>&1 | checkmuxer tee docs-tee
}
```
<!-- endSnippet -->

A brace group on the left of a pipe runs in a subshell, so variables it sets
are gone after it.

### Redirecting a script

A function that is one check can redirect the rest of itself into the FIFOs
instead. It saves its stdout and stderr on fds 3 and 4, points them at the
FIFOs with `exec`, and puts them back before `end`. There is no pipe and no
subshell, so variables survive and no `pipefail` is needed:

<!-- snippet: bash/code/checks.sh#redirect-exec -->
```bash
docs_fifo() {
    checkmuxer begin --fifo docs-fifo
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'rc=$?
        trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
        exec >&3 2>&4; checkmuxer end docs-fifo "$rc" || [ "$rc" -ge 129 ]
        case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) "$BASHPID" ;; esac' EXIT
    exec 3>&1 4>&2 \
        >>"$(checkmuxer fifo docs-fifo stdout)" \
        2>>"$(checkmuxer fifo docs-fifo stderr)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
}
```
<!-- endSnippet -->

`eval "$(checkmuxer begin --fifo --eval NAME)"` does that setup in one line,
as [Redirecting a script](../integration.md#redirecting-a-script) shows:

<!-- snippet: bash/code/checks.sh#redirect-eval -->
```bash
docs_eval() {
    eval "$(checkmuxer begin --fifo --eval docs-eval)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
}
```
<!-- endSnippet -->

Its traps replace any the function already has, so a function with its own
writes the lines itself, as above.

### Findings

A tool that writes SARIF or GitLab Code Quality to stdout is piped into
[`checkmuxer findings`](../cli.md#findings), which adds its findings to the
open check, as [Findings](../integration.md#findings) says. Each method takes
it the same way. After `--eval`, which unsets `CHECKMUXER_NAME`, give it
the check's name:

<!-- snippet: bash/code/checks.sh#findings -->
```bash
workflows() {
    checkmuxer begin workflows
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'rc=$?
        trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
        checkmuxer end workflows "$rc" || [ "$rc" -ge 129 ]
        case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) "$BASHPID" ;; esac' EXIT
    uv sync --group lint 2>&1 | checkmuxer tee workflows
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows
}

workflows_fifo() {
    checkmuxer begin --fifo workflows-fifo
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'rc=$?
        trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
        exec >&3 2>&4; checkmuxer end workflows-fifo "$rc" || [ "$rc" -ge 129 ]
        case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) "$BASHPID" ;; esac' EXIT
    exec 3>&1 4>&2 \
        >>"$(checkmuxer fifo workflows-fifo stdout)" \
        2>>"$(checkmuxer fifo workflows-fifo stderr)"
    uv sync --group lint
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows-fifo
}

workflows_eval() {
    eval "$(checkmuxer begin --fifo --eval workflows-eval)"
    uv sync --group lint
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows-eval
}
```
<!-- endSnippet -->

A report that already exists, such as one an earlier step wrote, is a check
of its own with `findings` and `--file`, with no `begin` or `end`:

<!-- snippet: bash/code/checks.sh#report -->
```bash
workflows_report() {
    zizmor --format sarif .github/workflows >report.sarif
    checkmuxer findings --format sarif --file report.sarif workflows-report
}
```
<!-- endSnippet -->

## Example

[`examples/bash/`](../../examples/bash/) has a `checks.sh` that uses each of
these, and runs against a fake GitHub API with, for all checks or those
named:

```sh
task example:bash:gha:exec -- ./checks.sh
task example:bash:gha:exec -- ./checks.sh lint docs-fifo
```

The code above is copied from
[`bash/code/checks.sh`](bash/code/checks.sh), which runs the same way, with
`task doc-example:bash:gha:exec`, and with `task doc-examples` along with the
other pages' code.
