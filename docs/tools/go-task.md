# go-task

## Summary

[go-task](https://taskfile.dev/) runs the tasks of a `Taskfile.yml`, each a
list of shell commands, with dependencies run in parallel. All three
[methods](../integration.md) work with it, and `defer:` makes bracketing
commands simplest.

[Shells](../installing.md#shells) says which bash the shell code here needs,
as on macOS.

## Integration methods

### Wrapping a command

go-task doesn't export the task's name to the environment, so the Taskfile's
`env:` sets [`CHECKMUXER_NAME`](../cli.md#variables-of-one-check) from
`{{.TASK}}`, which names each task's check, for `run`, `begin`, `tee`, `fifo`
and `end` alike, and a var gives the prefix:

<!-- snippet: go-task/code/Taskfile.yml#wrap -->
```yaml
version: '3'

set: [errexit, nounset, pipefail]

# Each task's check run is named after the task.
env:
  CHECKMUXER_NAME: '{{.TASK}}'

vars:
  CM: checkmuxer run --

tasks:
  validate:
    desc: Run the checks in parallel
    deps: [lint, test]
  lint:
    desc: Lint
    cmds:
      - '{{.CM}} ruff check .'
  test:
    desc: Run the unit and integration tests, as a check each
    cmds:
      - checkmuxer run --name test-unit -- pytest tests/unit
      - checkmuxer run --name test-integration -- pytest tests/integration
```
<!-- endSnippet -->

The checks appear as `lint`, `test-unit` and `test-integration`; a task with
more than one command names each. `validate` runs the checks in parallel, and
`task --concurrency 1 validate` one at a time. With `task --output group`,
go-task's own `::group::` lines also fold each task's output in the job log. A
task whose tool writes SARIF to stdout sets
`CHECKMUXER_FINDINGS_FORMAT: sarif` in its own `env:`, which is for that
task alone, not for a task it calls, as
[Wrapping a command](../integration.md#wrapping-a-command) says. A variable
already set in the environment wins over the Taskfile's `env:`, so a `task`
started as a command of another task takes the outer task's
[variables of one check](../cli.md#variables-of-one-check), its name and
findings format among them, unless a `run` around it removed them.

A pipeline or a script goes to `bash` on stdin through a heredoc, as one
command. It starts with `set -Eeuo pipefail`, since the Taskfile's `set:`
doesn't reach a script handed to another shell, and the quoted `'SCRIPT'`
keeps the shell from expanding anything in it; go-task still expands
`{{...}}` in it first:

<!-- snippet: go-task/code/Taskfile.yml#pipeline -->
```yaml
shellcheck:
  desc: Check the shell scripts, a pipeline as one check
  cmds:
    - |
      {{.CM}} bash <<'SCRIPT'
      set -Eeuo pipefail
      git ls-files '*.sh' | xargs shellcheck --severity=error
      SCRIPT
```
<!-- endSnippet -->

A command in an `sh:` var runs while the task's vars are resolved, before any
of its `cmds:`, so a failure there can't be reported as a check: it has to
move into `cmds:` to be one.

### Bracketing commands

`defer:` runs the `end` even when a command fails, and `{{.EXIT_CODE}}` holds
the failing command's code, so a task's `cmds:` bracket as one check with no
traps. Each `cmds:` entry runs in a shell of its own, so each pipes into
`tee` itself, and the Taskfile's `set: [pipefail]` keeps each command's exit
code through the pipe:

<!-- snippet: go-task/code/Taskfile.yml#bracket-tee -->
```yaml
docs-tee:
  desc: Build the docs, the commands piped into checkmuxer tee
  vars:
    TEE: 2>&1 | checkmuxer tee
  cmds:
    - checkmuxer begin
    - defer: checkmuxer end {{.EXIT_CODE | default 0}}
    - uv sync --group docs {{.TEE}}
    - sphinx-build -W -b html docs build/html {{.TEE}}
```
<!-- endSnippet -->

A command that doesn't pipe into `tee` still counts towards the check's
conclusion, but its output shows only in the job log.

With `begin --fifo`, each command redirects into the FIFOs instead, which
keeps stdout and stderr apart:

<!-- snippet: go-task/code/Taskfile.yml#bracket-fifo -->
```yaml
docs-fifo:
  desc: Build the docs, each command redirected into the FIFOs
  vars:
    IO: >-
      >>"$(checkmuxer fifo stdout)" 2>>"$(checkmuxer fifo stderr)"
  cmds:
    - checkmuxer begin --fifo
    - defer: checkmuxer end {{.EXIT_CODE | default 0}}
    - uv sync --group docs {{.IO}}
    - sphinx-build -W -b html docs build/html {{.IO}}
```
<!-- endSnippet -->

A Ctrl-C or a cancelled job's signal that lands in the few milliseconds a
`$(checkmuxer fifo ...)` runs kills it before it prints a path, and go-task's
shell, unlike bash, carries on and fails the redirect with exit code 1, so the
check reports `failure` rather than `cancelled`. The `eval` form never runs
`checkmuxer fifo`, so it doesn't have this gap.

A tool that writes SARIF or GitLab Code Quality to stdout is piped into
[`checkmuxer findings`](../cli.md#findings), which adds its findings to the
task's open check. It exits 1 on a finding, so the task fails there and
`defer:` ends the check with that code:

<!-- snippet: go-task/code/Taskfile.yml#findings -->
```yaml
workflows:
  desc: Audit the workflows, two commands as one check through tee
  cmds:
    - checkmuxer begin
    - defer: checkmuxer end {{.EXIT_CODE | default 0}}
    - uv sync --group lint 2>&1 | checkmuxer tee
    - zizmor --format sarif .github/workflows | checkmuxer findings --format sarif

workflows-fifo:
  desc: Audit the workflows, two commands as one check through FIFOs
  cmds:
    - checkmuxer begin --fifo
    - defer: checkmuxer end {{.EXIT_CODE | default 0}}
    - uv sync --group lint >>"$(checkmuxer fifo stdout)" 2>>"$(checkmuxer fifo stderr)"
    - zizmor --format sarif .github/workflows | checkmuxer findings --format sarif

```
<!-- endSnippet -->

### Redirecting a script

go-task's own shell rejects file descriptors above 2, which the redirect
needs, and each command runs in a shell of its own, so bracketing stays with
`defer:`. `--eval`, with `--fifo` or without, is for a task that hands all its
commands to one `bash`,
through a heredoc as one `cmds:` entry:

<!-- snippet: go-task/code/Taskfile.yml#redirect -->
```yaml
docs-eval:
  desc: Build the docs, the whole script redirected into the FIFOs
  cmds:
    - |
      bash <<'SCRIPT'
      set -Eeuo pipefail
      eval "$(checkmuxer begin --fifo --eval)"
      uv sync --group docs
      sphinx-build -W -b html docs build/html
      SCRIPT
```
<!-- endSnippet -->

Findings are piped into `findings` the same way, with the name, which `--eval`
unsets:

<!-- snippet: go-task/code/Taskfile.yml#findings-eval -->
```yaml
workflows-eval:
  desc: Audit the workflows, two commands as one check set up by eval
  cmds:
    - |
      bash <<'SCRIPT'
      set -Eeuo pipefail
      eval "$(checkmuxer begin --fifo --eval)"
      uv sync --group lint
      zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows-eval
      SCRIPT
```
<!-- endSnippet -->

## Example

[`examples/go-task/`](../../examples/go-task/) has a `Taskfile.yml` that uses
each of these, and runs against a fake GitHub API with, for all checks in
parallel, one at a time, or one task:

```sh
task example:go-task:gha:exec -- task validate
task example:go-task:gha:exec -- task --concurrency 1 validate
task example:go-task:gha:exec -- task docs-fifo
```

The code above is copied from
[`go-task/code/Taskfile.yml`](go-task/code/Taskfile.yml), which runs the same
way, with `task doc-example:go-task:gha:exec`, and with `task doc-examples`
along with the other pages' code.
