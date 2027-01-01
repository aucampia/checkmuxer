# mise

## Summary

[mise](https://mise.jdx.dev/) runs the tasks of a `mise.toml`, each a
command or a list of them, with dependencies run in parallel, and names the
running task in `MISE_TASK_NAME`. All three [methods](../integration.md)
work with it, the last two in a task whose `run` is one multi-line script.

A task can also set
[the variables of one check](../cli.md#variables-of-one-check) in its own `env`,
which is for that task alone, not its dependencies. `[env]` can't hold the
task's name, as `MISE_TASK_NAME` isn't set when it is read.

[Shells](../installing.md#shells) says which bash the shell code here needs,
as on macOS.

## Integration methods

### Wrapping a command

Without `--name`, `run` names a check after the command, so a one-command task
passes mise's name for it on, with `--name "$MISE_TASK_NAME"`:

<!-- snippet: mise/code/mise.toml#wrap -->
```toml
[tasks.validate]
depends = ["lint", "test"]

[tasks.lint]
run = 'checkmuxer run --name "$MISE_TASK_NAME" -- ruff check .'

[tasks.test]
run = [
  "checkmuxer run --name test-unit -- pytest tests/unit",
  "checkmuxer run --name test-integration -- pytest tests/integration",
]
```
<!-- endSnippet -->

A task with more than one command spells out a name for each, or they report
as one check twice. `mise run --continue-on-error validate` keeps going after a
failure, so every check reports. Without it, mise stops the other tasks
running in parallel, whose checks then report as `cancelled`.

### Bracketing commands

mise has nothing like go-task's `defer:` to run the `end` after a failing
command in a list, but a multi-line `run` string runs as one script, so an
`EXIT` trap can do the end, as tried with mise 2026.12.3. `shell = "bash -c"`
runs it under bash, which the traps and `pipefail` need. The traps for `HUP`,
`INT` and `TERM` matter here, since mise sends `SIGTERM` to the other tasks
when one fails, and the end of the `EXIT` trap has the script die of the signal,
as [Cancelled runs](../integration.md#cancelled-runs) says:

<!-- snippet: mise/code/mise.toml#bracket-tee -->
```toml
[tasks.docs-tee]
shell = "bash -c"
run = """
set -Eeuo pipefail
checkmuxer begin docs-tee
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'rc=$?
    trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
    checkmuxer end docs-tee "$rc" || [ "$rc" -ge 129 ]
    case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) $$ ;; esac' EXIT
uv sync --group docs 2>&1 | checkmuxer tee docs-tee
sphinx-build -W -b html docs build/html 2>&1 | checkmuxer tee docs-tee
"""
```
<!-- endSnippet -->

### Redirecting a script

The same kind of task can redirect the rest of its script into the FIFOs at
once:

<!-- snippet: mise/code/mise.toml#redirect -->
```toml
[tasks.docs-eval]
shell = "bash -c"
run = """
set -Eeuo pipefail
eval "$(checkmuxer begin --fifo --eval docs-eval)"
uv sync --group docs
sphinx-build -W -b html docs build/html
"""
```
<!-- endSnippet -->

The collector echoes the output to the job log as it reads it, through the
output of the `begin` that opened the check. That works in a task that is one
script and has its check to itself, as here. With `begin` and `end` as separate
`run` entries, or with tasks running in parallel sharing one check, mise waits
for that output to close, goes on after 10 seconds, and leaves what the
collector echoes after that out of the job log, so set
`CHECKMUXER_JOB_LOG = "at-end"` under `[env]` there, and `end` prints the
output.

### Findings

A tool that writes SARIF or GitLab Code Quality to stdout is piped into
[`checkmuxer findings`](../cli.md#findings), which adds its findings to the
open check, as [Findings](../integration.md#findings) says. It exits 1 on a
finding, so the script fails there:

<!-- snippet: mise/code/mise.toml#findings -->
```toml
[tasks.workflows]
shell = "bash -c"
run = """
set -Eeuo pipefail
checkmuxer begin workflows
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'rc=$?
    trap "rc=129" HUP; trap "rc=130" INT; trap "rc=143" TERM
    checkmuxer end workflows "$rc" || [ "$rc" -ge 129 ]
    case $rc in 129|130|143) trap - HUP INT TERM; kill -$((rc - 128)) $$ ;; esac' EXIT
uv sync --group lint 2>&1 | checkmuxer tee workflows
zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows
"""

[tasks.workflows-eval]
shell = "bash -c"
run = """
set -Eeuo pipefail
eval "$(checkmuxer begin --fifo --eval workflows-eval)"
uv sync --group lint
zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows-eval
"""
```
<!-- endSnippet -->

## Example

[`examples/mise/`](../../examples/mise/) has a `mise.toml` that uses each of
these, and runs against a fake GitHub API with:

```sh
task example:mise:gha:exec -- mise run --continue-on-error validate
task example:mise:gha:exec -- mise run docs-fifo
```

The code above is copied from
[`mise/code/mise.toml`](mise/code/mise.toml), which runs the same way, with
`task doc-example:mise:gha:exec`, and with `task doc-examples` along with the
other pages' code.
