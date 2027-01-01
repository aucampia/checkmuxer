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

Each command that should be a check runs under `checkmuxer run`, which
[takes findings](../integration.md#wrapping-a-command) with `--findings-format`.
`run_checks` runs each check function it is given, names each that fails,
carries on after a failure, so every check reports, and fails if any failed; a
script ends by calling it with the names of its checks, as
`run_checks lint test_`:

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
        if [[ $? -ne 0 ]]; then
            echo "${check} failed" >&2
            status=1
        fi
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

A stretch of commands makes one check with `begin` and `end`.
`eval "$(checkmuxer begin --eval NAME)"`, which is recommended, starts it and
runs the `end` on exit, [keeping the function's own
traps](../integration.md#traps-and-eval). A brace group sends the whole stretch
through one `tee`, and `pipefail` keeps a failing command's exit code through
the pipe:

<!-- snippet: bash/code/checks.sh#bracket-eval -->
```bash
docs_tee() {
    eval "$(checkmuxer begin --eval docs-tee)"
    {
        uv sync --group docs
        sphinx-build -W -b html docs build/html
    } 2>&1 | checkmuxer tee docs-tee
}
```
<!-- endSnippet -->

A brace group on the left of a pipe runs in a subshell, so variables it sets
are gone after it.

A tool that writes SARIF or GitLab Code Quality to stdout is piped into
[`checkmuxer findings`](../cli.md#findings), which adds its findings to the
open check. `--eval` unsets `CHECKMUXER_NAME`, so give it the check's name:

<!-- snippet: bash/code/checks.sh#bracket-findings -->
```bash
workflows() {
    eval "$(checkmuxer begin --eval workflows)"
    uv sync --group lint 2>&1 | checkmuxer tee workflows
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows
}
```
<!-- endSnippet -->

**By hand**: an `EXIT` trap does the `end`, and the traps for `HUP`, `INT` and
`TERM` give it the signal's exit code, and after `end` have the shell,
`$BASHPID` as the check may be a subshell, die of that signal, as
[Cancelled runs](../integration.md#cancelled-runs) says:

<!-- snippet: bash/code/checks.sh#bracket-tee -->
```bash
docs_tee_by_hand() {
    checkmuxer begin docs-tee-by-hand
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'rc=$?
        trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
        checkmuxer end docs-tee-by-hand "$rc" || [ "$rc" -ge 129 ]
        case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) "$BASHPID" ;; esac' EXIT
    {
        uv sync --group docs
        sphinx-build -W -b html docs build/html
    } 2>&1 | checkmuxer tee docs-tee-by-hand
}
```
<!-- endSnippet -->

### Redirecting a script

A function that is one check can redirect the rest of itself into the FIFOs
instead, with `--fifo --eval`, as recommended. There is no pipe and no
subshell, so variables survive and no `pipefail` is needed:

<!-- snippet: bash/code/checks.sh#redirect-eval -->
```bash
docs_eval() {
    eval "$(checkmuxer begin --fifo --eval docs-eval)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
}
```
<!-- endSnippet -->

Findings are piped into `findings` the same way:

<!-- snippet: bash/code/checks.sh#redirect-findings -->
```bash
workflows_eval() {
    eval "$(checkmuxer begin --fifo --eval workflows-eval)"
    uv sync --group lint
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows-eval
}
```
<!-- endSnippet -->

**By hand**: it saves its stdout and stderr on fds 3 and 4, points them at the
FIFOs with `exec`, and puts them back before `end`:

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

## Example

[`examples/bash/`](../../examples/bash/) has a `checks.sh` that uses these
methods, with `--eval` rather than by hand, and runs against a fake GitHub API
with, for all checks or those named:

```sh
task example:bash:gha:exec -- ./checks.sh
task example:bash:gha:exec -- ./checks.sh lint docs-eval
```

The code above is copied from
[`bash/code/checks.sh`](bash/code/checks.sh), which runs the same way, with
`task doc-example:bash:gha:exec`, and with `task doc-examples` along with the
other pages' code.
