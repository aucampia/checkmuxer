# go-task

## Summary

[go-task](https://taskfile.dev/) runs the tasks of a `Taskfile.yml`, each a
list of shell commands, with dependencies run in parallel. Its tasks are
commands, so all three [methods](../integration.md) work with it, and
`defer:` makes bracketing commands simplest.
[`examples/go-task/`](../../examples/go-task/) is its example.

## Wrapping a command

go-task doesn't export the task's name to the environment, so the prefix is a
var that takes it from `{{.TASK}}`. The top-level `set:` applies to every
command, and its `pipefail` keeps a command's own exit code when it pipes
into `checkmuxer tee`, as below:

<!-- example: examples/go-task/Taskfile.yml -->

```yaml
set: [errexit, nounset, pipefail]

vars:
  CM: checkmuxer run --name {{shellQuote .TASK}} --
  CM_SARIF: checkmuxer run --findings-format sarif --code-scanning --name {{shellQuote .TASK}} --

tasks:
  lint:
    cmds:
      - "{{.CM}} ruff check ."
  test:
    cmds:
      - checkmuxer run --name test-unit -- pytest tests/unit
      - checkmuxer run --name test-integration -- pytest tests/integration
  zizmor:
    cmds:
      - "{{.CM_SARIF}} zizmor --format sarif .github/workflows"
```

The checks then appear as `lint`, `test-unit`, `test-integration` and
`zizmor`. A task with more than one command names each. A `validate` task
that lists the checks under `deps:` runs them in parallel, and
`task --concurrency 1 validate` runs them one at a time. With
`task --output group`, go-task's own `::group::` lines already fold each
task's output in the job log. `CM_SARIF` is for a tool that writes SARIF to
stdout, as [Findings](../integration.md#findings) says.

A pipeline or script goes to `bash` on stdin through a heredoc, as one
check, starting with `set -Eeuo pipefail`, since the Taskfile's `set:`
doesn't reach a script handed to another shell. `run` passes its stdin to
the child, and the quoted `'SCRIPT'` keeps the shell from expanding anything
in it:

<!-- example: examples/go-task/Taskfile.yml -->

```yaml
tasks:
  shellcheck:
    cmds:
      - |
        {{.CM}} bash <<'SCRIPT'
        set -Eeuo pipefail
        git ls-files '*.sh' | xargs shellcheck --severity=error
        SCRIPT
```

go-task still expands `{{...}}` in the heredoc before the shell sees it.

A go-task `sh:` var runs while the task's vars are resolved, before any of
its `cmds:`, so a failure there can't be reported. Moving the command from
the var into `cmds:` makes it reportable.

- **Benefits**: one prefix per command, which can be made conditional on
  `GITHUB_ACTIONS`, as checkmuxer's own Taskfile does.
- **Drawbacks**: a check of several commands needs one of the methods
  below.

## Bracketing commands

A task whose `cmds:` together make one check brackets them with `begin` and
`end`.
`defer:` runs the end even when a command fails, and `{{.EXIT_CODE}}` holds
the failing command's code:

<!-- example: examples/go-task/Taskfile.yml -->

```yaml
tasks:
  docs:
    vars:
      TEE: 2>&1 | checkmuxer tee {{shellQuote .TASK}}
    cmds:
      - checkmuxer begin {{shellQuote .TASK}}
      - defer: checkmuxer end {{shellQuote .TASK}} {{.EXIT_CODE | default 0}}
      - uv sync --group docs {{.TEE}}
      - sphinx-build -W -b html docs build/html {{.TEE}}
      - sphinx-build -b doctest docs build/doctest {{.TEE}}
```

Each `cmds:` entry runs in a fresh shell, so each needs its own `{{.TEE}}`;
the top-level `set: [pipefail]` reaches every one of them. A command that
doesn't pipe into `tee` still counts towards the check's conclusion, but its
output shows only in the job log.

With FIFOs, each command redirects into them rather than piping. go-task's
shell rejects fds above 2 and each `cmds:` entry is a fresh shell, so each
command carries the redirect, appending with `>>`:

<!-- example: examples/go-task/Taskfile.yml -->

```yaml
tasks:
  docs-fifo:
    vars:
      IO: >-
        >>"$(checkmuxer fifo {{shellQuote .TASK}} stdout)" 2>>"$(checkmuxer fifo {{shellQuote .TASK}} stderr)"
    cmds:
      - checkmuxer begin --fifo {{shellQuote .TASK}}
      - defer: checkmuxer end {{shellQuote .TASK}} {{.EXIT_CODE | default 0}}
      - uv sync --group docs {{.IO}}
      - sphinx-build -W -b html docs build/html {{.IO}}
      - sphinx-build -b doctest docs build/doctest {{.IO}}
```

A Ctrl-C or a cancelled job's signal that lands in the few milliseconds a
`$(checkmuxer fifo ...)` runs kills it before it prints a path, and go-task's
shell, unlike bash, carries on and fails the redirect with exit code 1, so the
check reports `failure` rather than `cancelled`. The `eval` form never runs
`checkmuxer fifo`, so it doesn't have this gap.

- **Benefits**: `defer:` and `{{.EXIT_CODE}}` end the check after a
  failing command, with no traps.
- **Drawbacks**: every command carries its `{{.TEE}}` or `{{.IO}}`, since
  each `cmds:` entry is a fresh shell.

## Redirecting a script

go-task's own shell rejects fds above 2, so a script redirected as a whole
goes to `bash` through a heredoc as one `cmds:` entry:

<!-- example: examples/go-task/Taskfile.yml -->

```yaml
tasks:
  docs-eval:
    cmds:
      - |
        bash <<'SCRIPT'
        set -Eeuo pipefail
        eval "$(checkmuxer begin --fifo --eval {{shellQuote .TASK}})"
        uv sync --group docs
        sphinx-build -W -b html docs build/html
        sphinx-build -b doctest docs build/doctest
        SCRIPT
```

- **Benefits**: the commands are written as they are, with one line of
  setup.
- **Drawbacks**: the commands become a script in a heredoc rather than
  `cmds:` entries of their own.

## The example

[`examples/go-task/`](../../examples/go-task/) runs its checks with
`task validate`, which lists them under `deps:`. As
[`examples/README.md`](../../examples/README.md#running-them) says, all checks
in parallel, then one at a time, then one task:

```sh
task example:go-task:gha:exec -- task validate
task example:go-task:gha:exec -- task --concurrency 1 validate
task example:go-task:gha:exec -- task docs-fifo
```
