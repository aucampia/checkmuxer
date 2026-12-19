# go-task

## Summary

[go-task](https://taskfile.dev/) runs the tasks of a `Taskfile.yml`, each a
list of shell commands, with dependencies run in parallel. Its tasks are
commands, so wrapping each command suits it best.
[`examples/go-task/`](../../examples/go-task/) is its example.

## Wrapping each command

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

A pipeline or script goes to `sh` on stdin through a heredoc, as one check.
`run` passes its stdin to the child, and the quoted `'SCRIPT'` keeps the
shell from expanding anything in it:

<!-- example: examples/go-task/Taskfile.yml -->

```yaml
tasks:
  shellcheck:
    cmds:
      - |
        {{.CM}} sh -eu <<'SCRIPT'
        git ls-files '*.sh' | xargs shellcheck --severity=error
        SCRIPT
```

go-task still expands `{{...}}` in the heredoc before the shell sees it. A
script that needs bash, such as one using `${var@Q}`, runs under `bash`
rather than `sh`.

A task whose `cmds:` together make one check uses `begin` and `end`.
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
check reports `failure` rather than `cancelled`. The `eval` form below never
runs `checkmuxer fifo`, so it doesn't have this gap.

The `eval` form needs a real shell, so the commands go to `sh` through a
heredoc as one `cmds:` entry:

<!-- example: examples/go-task/Taskfile.yml -->

```yaml
tasks:
  docs-eval:
    cmds:
      - |
        sh -eu <<'SCRIPT'
        eval "$(checkmuxer begin --fifo --eval {{shellQuote .TASK}})"
        uv sync --group docs
        sphinx-build -W -b html docs build/html
        sphinx-build -b doctest docs build/doctest
        SCRIPT
```

A go-task `sh:` var runs while the task's vars are resolved, before any of
its `cmds:`, so a failure there can't be reported. Moving the command from
the var into `cmds:` makes it reportable.

- **Benefits**: exact status and output per check; `defer:` and
  `{{.EXIT_CODE}}` make `begin` and `end` straightforward; the prefix can be
  made conditional on `GITHUB_ACTIONS`, as checkmuxer's own Taskfile does.
- **Drawbacks**: every command that should be a check carries the prefix,
  and a task of several commands carries a redirect on each.
- **Each step passes or fails as its own check**: exactly.
- **Each check's details and output**: exactly.

## Splitting by prefixes

**Planned**, as [Splitting by prefixes](../integration.md#splitting-by-prefixes)
describes. `task --output prefixed` puts the task's name in front of each
line of its output, live, and a task's `prefix:` replaces the name. Tried
with go-task 3.55.0, where a task that fails is named only in go-task's last
line, on stderr:

```text
[test] test out
[lint] lint out
[lint] lint err
[test] test err
task: Failed to run task "all": task: Failed to run task "test": exit status 3
```

- **Benefits**: no checkmuxer in the Taskfile; one `checkmuxer run --split`
  around `task --output prefixed validate`.
- **Drawbacks**: nothing marks a task that passed, a task that prints
  nothing has no lines to make a check of, and a task of several checks,
  such as `test`, reports as one. Prefixed stderr goes to stdout.
- **Each step passes or fails as its own check**: only approximately: the
  failing task from go-task's last line, and every other task that printed
  something as passing.
- **Each check's details and output**: per task, from the prefixes.

## Marker lines

**Planned**, as [Marker lines](../integration.md#marker-lines) describes.
`{{.EXIT_CODE}}` is set in a `defer:` command, so a task can print its own
markers, with its name and exit code:

```yaml
tasks:
  lint:
    cmds:
      - echo '::checkmuxer begin {{.TASK}}::'
      - defer: echo '::checkmuxer end {{.TASK}} {{.EXIT_CODE | default 0}}::'
      - ruff check .
```

Tried with go-task 3.55.0, where a task failing with exit code 4 printed
`::checkmuxer end fail 4::`; `EXIT_CODE` is unset on success, hence the
`default 0`.

- **Benefits**: exact status per task, with nothing but `echo` in the
  Taskfile, so it runs without checkmuxer installed.
- **Drawbacks**: two lines in every task, against one prefix for `run`, and
  parallel tasks' output still needs `--output prefixed` to be told apart.
- **Each step passes or fails as its own check**: exactly.
- **Each check's details and output**: exact one task at a time, and as
  split by prefix in parallel.

## Methods that don't work

- **Splitting by delimiters**: `--output group` prints a line from a
  template before and after each command's output, with `{{.TASK}}`, but in
  go-task 3.55.0 `{{.EXIT_CODE}}` is empty in the end template, even when
  the command failed. Its groups are also per `cmds:` entry rather than per
  task, and a command with no output prints none, so they can't say whether
  a task passed.
- **OpenTelemetry spans and JSON event streams**: go-task exports no spans
  and writes no events.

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
