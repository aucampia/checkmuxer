# Usage

How checkmuxer is wired into a workflow and into each kind of task runner.
The command line itself is in [`cli.md`](cli.md).

Every runner follows the same pattern. Each step that should become a check
is prefixed with `checkmuxer run --name NAME --`, and the workflow runs
`checkmuxer finalize` at the end under `if: always()`. Outside GitHub Actions
`run` only runs the command, so the prefix can stay in place for local runs,
as long as checkmuxer is installed there too. Where it isn't, the prefix can
be made conditional on `GITHUB_ACTIONS`, as signalsmith's Taskfile does.

A prefix wraps one command, so it can't cover a pipeline, a script, or a
task whose commands together make one check. A private port of the
script left tasks unreported for that reason: a `find | xargs shellcheck`
pipeline, a multi-line version check with an `if`, and a check spread over
seven `cmds:`. Three patterns cover these, shown under each
tool below. A script can go to `sh` on stdin, or through `sh -c`, as one
`run`. Or `begin NAME` and `end NAME EXIT_CODE` bracket any number of
commands, which pipe their output into `checkmuxer tee NAME` to put it in
the check run. One pipe keeps stdout and stderr in the order they were
written, and `set -o pipefail` keeps the command's own exit code.
`begin --fifo NAME` instead opens a FIFO for stdout and one for stderr,
which `checkmuxer fifo NAME stdout|stderr` names, and a collector reads them
in the background. Commands redirect into them, which keeps stdout and
stderr apart and needs no pipe, so no `pipefail`. Their order relative to
each other is only kept as checkmuxer reads them. The collector echoes the
output to the job log as it reads it, through the output `begin` was given.
Under mise, which waits for a command's output to close before running the
next `run` entry when it runs tasks in parallel, that would hang, so there
the collector holds no pipe and `end` prints the output instead.
`--job-log live` or `--job-log at-end` chooses either. checkmuxer's spec
tests try the FIFOs in each shell and under go-task, make, mise, npm and
Python. The
examples are plain POSIX shell, and the go-task ones were tried in go-task
3.54.0's own shell.

Each tool's section below is taken from a runnable example in
[`examples/`](../examples/), which uses fake tools, or for Maven and Gradle
builds a real Java project, and can run against a fake GitHub API. A comment
before each such block names its file, and a spec test checks that the block
still matches it.

## Workflow

The job installs checkmuxer, runs the runner once, and finalizes. checkmuxer
has no release yet, so until it does, the job builds it from a checkout, as
this repository's own workflow does; once released, mise installs it:

```yaml
env:
  CHECKMUXER_HEAD_SHA: ${{ github.event.pull_request.head.sha || github.sha }}
jobs:
  validate:
    runs-on: ubuntu-latest
    permissions:
      contents: read
      checks: write
      security-events: write
    steps:
      - uses: actions/checkout@<sha> # vX
      - uses: jdx/mise-action@<sha> # vX, installs checkmuxer from .mise.toml
      - run: task validate
        env:
          GITHUB_TOKEN: ${{ github.token }}
      - if: always()
        run: checkmuxer finalize
        env:
          GITHUB_TOKEN: ${{ github.token }}
```

Once released, `.mise.toml` pins checkmuxer as
`"github:aucampia/checkmuxer" = "X.Y.Z"`. Each
check appears on the PR when it starts. When the runner runs inside a container,
as signalsmith's `docker compose run devtools` does, the `CHECKMUXER_*` and
`GITHUB_*` variables have to be passed into the container, and checkmuxer has to
be installed in the container rather than on the runner.

With a GitHub App rather than `GITHUB_TOKEN`, register one once per owner and
install it on a repository with
`checkmuxer github app setup --repo OWNER/NAME --apply`, adding
`--owner ORG` for an organization's repositories, and install it on more
repositories with `checkmuxer github app install --repo OWNER/NAME --apply`.
These give each repository the app's variables and its
`CHECKMUXER_APP_PRIVATE_KEY` secret, as [`cli.md`](cli.md#github-app) says.

The job then mints a token for the app in a step of its own, so that the
app's private key, which lasts until it is revoked, stays out of reach of the
tools the runner runs. Those get a token for the one repository that expires
within the hour. Fork PRs get no secrets, so the step is skipped there, and
checkmuxer reports with `GITHUB_TOKEN`. This repository's own
[`validate.yml`](../.github/workflows/validate.yml) also skips the step outside
pull requests, [to list the checks in the run's
sidebar](decisions.md):

```yaml
    env:
      CHECKMUXER_APP_KEY_SET: ${{ secrets.CHECKMUXER_APP_PRIVATE_KEY != '' }}
    steps:
      - id: app
        if: env.CHECKMUXER_APP_KEY_SET == 'true'
        uses: actions/create-github-app-token@<sha> # vX
        with:
          client-id: ${{ vars.CHECKMUXER_APP_CLIENT_ID }}
          private-key: ${{ secrets.CHECKMUXER_APP_PRIVATE_KEY }}
          permission-checks: write
          permission-security-events: write
      - run: task validate
        env:
          CHECKMUXER_TOKEN: ${{ steps.app.outputs.token }}
          GITHUB_TOKEN: ${{ github.token }}
```

checkmuxer can also mint the token itself from `CHECKMUXER_APP_CLIENT_ID` and
`CHECKMUXER_APP_PRIVATE_KEY`, for a job with no other step to do it, such as
one in a container; every tool in that step can then read the key.

## Tool-specific usage

Every example but Maven and Gradle makes the same eight checks, so their reports
in `examples/EXAMPLE/reports/` can be compared line for line: `lint`,
`typecheck`, `test-unit` and `test-integration` are one command each,
`shellcheck` is a pipeline, and `docs` runs three commands as one check through
`tee`, `docs-fifo` through FIFOs, and `docs-eval` through `begin --fifo --eval`.

### go-task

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
task's output in the job log.

`CM_SARIF` is for a tool that writes SARIF to stdout. Its findings become
annotations on the lines they name, and are listed in the check run, and a
finding fails the check even when the tool exits 0, as zizmor does.
`--findings-format gitlab` does the same for GitLab Code Quality JSON,
which ty writes. A tool that writes its report to a file rather than to
stdout, as many linters do, names it with `--findings-file`, and its
stdout goes to the job log as usual:

```sh
checkmuxer run --name checkstyle --findings-format sarif --code-scanning \
  --findings-file target/checkstyle-result.sarif -- mvn checkstyle:check
```

A report left from an earlier run doesn't count: the file has to be written
while the command runs, or the check fails. `--code-scanning` also uploads the
SARIF to code scanning, which needs `security-events: write`, and on a private
repository GitHub Code Security; without it, the annotations still show in the
pull request.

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
command carries the redirect. It appends, with `>>`, since outside GitHub
Actions `checkmuxer fifo` names `/dev/stdout`, and `>` would truncate a file
the output goes to:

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

The `eval` form, which the Shell scripts section shows, needs a real shell,
so the commands go to `sh` through a heredoc as one `cmds:` entry:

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

### make

`$@` names the target, and a recursively expanded variable (`=`, not `:=`)
expands it inside each recipe. A pipeline goes through `sh -c`:

<!-- example: examples/make/Makefile -->

```make
CM = checkmuxer run --name $@ --

lint:
	$(CM) ruff check .

test:
	checkmuxer run --name test-unit -- pytest tests/unit
	checkmuxer run --name test-integration -- pytest tests/integration

shellcheck:
	$(CM) sh -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
```

`make -k lint typecheck ...` keeps going after a failure, so every check
reports rather than only those before the first failure.

A recipe of several lines that make one check needs an `end` after a failing
line, and each line runs in its own shell, with nothing like go-task's
`defer:`. GNU make's `.ONESHELL:` runs each recipe as one script, so an
`EXIT` trap can do the end, as in a shell script. It applies to every recipe
in the makefile, which changes how the others run. `SHELL := bash` with
`pipefail` in `.SHELLFLAGS` keeps a command's exit code when it pipes into
`tee`, since make's `/bin/sh` may be dash, which lacks it before 0.5.13, and
`-e` stops the recipe at its first failing line:

<!-- example: examples/make/Makefile -->

```make
SHELL := bash
.SHELLFLAGS := -eu -o pipefail -c

TEE = 2>&1 | checkmuxer tee $@
IO = >>"$$(checkmuxer fifo $@ stdout)" 2>>"$$(checkmuxer fifo $@ stderr)"

.ONESHELL:
docs:
	checkmuxer begin $@
	trap 'exit 129' HUP
	trap 'exit 130' INT
	trap 'exit 143' TERM
	trap 'checkmuxer end $@ "$$?"' EXIT
	uv sync --group docs $(TEE)
	sphinx-build -W -b html docs build/html $(TEE)
	sphinx-build -b doctest docs build/doctest $(TEE)
```

`docs-fifo` is the same with `$(IO)` in place of
`$(TEE)` and `begin --fifo`, and needs no `pipefail`. Under `.ONESHELL:`,
`eval` can also redirect the rest of the recipe at once:

<!-- example: examples/make/Makefile -->

```make
docs-eval:
	eval "$$(checkmuxer begin --fifo --eval $@)"
	uv sync --group docs
	sphinx-build -W -b html docs build/html
	sphinx-build -b doctest docs build/doctest
```

### mise tasks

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

A list of commands that together make one check has no clear solution: mise
has nothing like go-task's `defer:` to run an `end` after a failing command.
A multi-line `run` string runs as one script, so it can do the end with an
`EXIT` trap instead, as in a shell script, as tried with mise 2026.12.3.
`set -o pipefail` needs a shell that has it, which dash before 0.5.13,
Debian's and Ubuntu's `sh`, doesn't, so the task runs under bash:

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

### npm scripts

npm sets `npm_lifecycle_event` to the script's name, which `run` also takes
as the check name. A script that makes two checks names them:

<!-- example: examples/npm/package.json -->

```json
{
  "scripts": {
    "validate": "run-p --continue-on-error lint typecheck test shellcheck docs docs-fifo docs-eval",
    "lint": "checkmuxer run -- ruff check .",
    "typecheck": "checkmuxer run -- mypy src",
    "test": "checkmuxer run --name test-unit -- pytest tests/unit && checkmuxer run --name test-integration -- pytest tests/integration",
    "shellcheck": "checkmuxer run -- sh -c 'git ls-files \"*.sh\" | xargs shellcheck --severity=error'",
    "docs": "checkmuxer run -- npm run -s docs:build",
    "docs-fifo": "checkmuxer run -- npm run -s docs:build",
    "docs-eval": "eval \"$(checkmuxer begin --fifo --eval docs-eval)\" && npm run -s docs:build",
    "docs:build": "uv sync --group docs && sphinx-build -W -b html docs build/html && sphinx-build -b doctest docs build/doctest"
  },
  "devDependencies": {
    "npm-run-all2": "^9.1.0"
  }
}
```

Several commands make one check by going in a script of their own,
`docs:build` here, which the check's script runs under `checkmuxer run`.
`run` takes the check name from the outer script, and keeps stdout and
stderr apart, so `docs-fifo` needs nothing more. `docs-eval` does the same
with `begin --fifo --eval`, whose `EXIT` trap ends the check when the
script's shell exits, after a failure too. `begin`, `tee` and `end` inline
need traps and `pipefail`, which a one-line script can't hold readably: the
Shell scripts section shows them.

`validate` runs every script in parallel with `run-p` from
[npm-run-all2](https://github.com/bcomnes/npm-run-all2), a dev dependency;
`--continue-on-error` carries on after a failure so every check reports,
which chaining them with `&&` wouldn't. `run-s --continue-on-error` runs them
one at a time.

### Shell scripts

A POSIX shell script makes each check a function and runs each in a
subshell, carrying on after a failure so every check reports, then exits
non-zero if any failed. `./checks.sh NAME...` runs only the checks named:

<!-- example: examples/shell/checks.sh -->

```sh
lint() { checkmuxer run --name lint -- ruff check .; }

shellcheck_() {
    checkmuxer run --name shellcheck -- sh -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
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
    [ "$?" -eq 0 ] || status=1
    set -e
done
exit "${status}"
```

The subshell scopes each check's traps and redirects, and runs its `EXIT`
trap when the check ends. `set -e` is switched back on inside it, since a
shell ignores `-e` in a function called as `f || status=1`, so a failing
command wouldn't stop the check.

A stretch of commands makes one check with `begin` and `end`. An `EXIT`
trap does the end, and a brace group sends the whole stretch through one
`tee`. The traps for `HUP`, `INT` and `TERM` give the `EXIT` trap the
signal's exit code, 129, 130 or 143, so a cancelled run reports as
`cancelled`: without them, bash runs the `EXIT` trap with `$?` 0 when a
signal stops the script, which `end` would report as `success`, and
busybox `sh` doesn't run it at all. mise sends `SIGTERM` to a task's
process group when another task fails, so this matters there too. The same
holds for every `EXIT` trap above. `pipefail` needs bash, or dash 0.5.13 or
later:

<!-- example: examples/shell/checks.sh -->

```sh
docs() {
    set -o pipefail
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

A brace group on the left of a pipe runs in a subshell, so variables it sets
are gone after it.

With FIFOs, the check saves its stdout and stderr on fds 3 and 4, points
them at the FIFOs with `exec` for the whole stretch, and puts them back
before `end`. There is no pipe and no subshell, so variables survive and no
`pipefail` is needed. The redirects append, with `>>`: outside GitHub
Actions there is no collector, `checkmuxer fifo` names `/dev/stdout` and
`/dev/stderr`, and `>` onto those would truncate a file the output goes to:

<!-- example: examples/shell/checks.sh -->

```sh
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

<!-- example: examples/shell/checks.sh -->

```sh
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

### Python runners

A Python runner wraps the command it would run, for example with a
`checked` helper:

<!-- example: examples/python/checks.py -->

```python
def checked(name: str, command: list[str]) -> list[str]:
    return ["checkmuxer", "run", "--name", name, "--", *command]
```

Several commands as one check run `checkmuxer begin` before them and
`checkmuxer end` in a `finally:`, passing the exit code of the command that
failed, or 0, with their output piped into `checkmuxer tee`. A Ctrl-C
passes 130, so the check reports as `cancelled` rather than `success`:

<!-- example: examples/python/checks.py -->

```python
def docs_check() -> int:
    name = "docs"
    subprocess.run(["checkmuxer", "begin", name], check=True)
    tee = subprocess.Popen(["checkmuxer", "tee", name], stdin=subprocess.PIPE)
    exit_code = 0
    try:
        for command in DOCS:
            exit_code = subprocess.run(command, stdout=tee.stdin, stderr=subprocess.STDOUT).returncode
            if exit_code != 0:
                break
    except KeyboardInterrupt:
        exit_code = 130
        raise
    finally:
        tee.stdin.close()
        tee.wait()
        subprocess.run(["checkmuxer", "end", name, str(exit_code)], check=True)
    return exit_code
```

With FIFOs, the commands write to the files `checkmuxer fifo` names instead,
keeping stdout and stderr apart:

<!-- example: examples/python/checks.py -->

```python
def fifo_path(name: str, stream: str) -> str:
    return subprocess.run(["checkmuxer", "fifo", name, stream], check=True, capture_output=True, text=True).stdout.strip()


def docs_check_fifo() -> int:
    name = "docs-fifo"
    subprocess.run(["checkmuxer", "begin", "--fifo", name], check=True)
    exit_code = 0
    try:
        with open(fifo_path(name, "stdout"), "a") as stdout, open(fifo_path(name, "stderr"), "a") as stderr:
            for command in DOCS:
                exit_code = subprocess.run(command, stdout=stdout, stderr=stderr).returncode
```

The `eval` form needs a shell, so a Python runner hands it the script.

### Maven and Gradle

A Maven or Gradle build runs its steps in one JVM, so checkmuxer can't wrap
them one by one from inside the build. Instead each step the checks should
show runs as an invocation of its own, from a script, a Taskfile or the
workflow: build, test, each checker the project adds, and package. Each
finds the earlier steps' output up to date rather than redoing it. The
build itself stays standard, with nothing of checkmuxer's in it:

<!-- example: examples/maven/checks.sh -->

```sh
build() { checkmuxer run --name build -- mvn -B -q compile; }
test_() { checkmuxer run --name test -- mvn -B -q test; }

checkstyle() {
    checkmuxer run --name checkstyle --findings-format sarif --code-scanning \
        --findings-file target/checkstyle-result.sarif -- mvn -B -q checkstyle:check
}

pmd() {
    checkmuxer run --name pmd --findings-format sarif --code-scanning \
        --findings-file target/pmd.sarif.json -- mvn -B -q pmd:check
}

# The tests ran in test, so package skips them.
package() { checkmuxer run --name package -- mvn -B -q package -DskipTests; }
```

Checkstyle and PMD write their findings as SARIF to a file, which
`--findings-file` reads, so they become annotations and go to code
scanning. The project's own configuration asks for SARIF, in `pom.xml`:

<!-- example: examples/maven/pom.xml -->

```xml
        <configuration>
          <configLocation>config/checkstyle/checkstyle.xml</configLocation>
          <includeTestSourceDirectory>true</includeTestSourceDirectory>
          <outputFileFormat>sarif</outputFileFormat>
          <outputFile>${project.build.directory}/checkstyle-result.sarif</outputFile>
        </configuration>
...
        <configuration>
          <printFailingErrors>true</printFailingErrors>
          <format>net.sourceforge.pmd.renderers.SarifRenderer</format>
        </configuration>
```

Gradle's steps are its tasks, through the project's wrapper:

<!-- example: examples/gradle/checks.sh -->

```sh
build() { checkmuxer run --name build -- ./gradlew -q classes testClasses; }
test_() { checkmuxer run --name test -- ./gradlew -q test; }

checkstyle() {
    checkmuxer run --name checkstyle --findings-format sarif --code-scanning \
        --findings-file build/reports/checkstyle/main.sarif -- ./gradlew -q checkstyleMain
}

pmd() {
    checkmuxer run --name pmd --findings-format sarif --code-scanning \
        --findings-file build/reports/pmd/main.sarif.json -- ./gradlew -q pmdMain
}

# assemble builds the jar without running the tests, which ran in test.
package() { checkmuxer run --name package -- ./gradlew -q assemble; }
```

and `build.gradle.kts` asks for SARIF, and for a failing test's whole
assertion in the output, which the check run's tail then shows:

<!-- example: examples/gradle/build.gradle.kts -->

```kotlin
tasks.test {
    useJUnitPlatform()
    testLogging {
        events("failed")
        exceptionFormat = org.gradle.api.tasks.testing.logging.TestExceptionFormat.FULL
    }
}

tasks.withType<Checkstyle>().configureEach {
    reports { sarif.required = true }
}

tasks.withType<Pmd>().configureEach {
    reports { named("sarif") { required = true } }
}
```

`-q` keeps each check run's output to what went wrong. Each invocation
starts the JVM again, so the steps take longer than one build: about twice
as long without a daemon. The Gradle daemon, and mvnd for Maven, cut that.

## Nesting

`run` inside another `run`, such as a `validate` task wrapped in a check that
calls wrapped subtasks, reports both: the outer check covers the whole run,
and each inner one its own step. Only the leaves are usually wanted, so only
the leaves should be wrapped.

## Colour

checkmuxer prints a line on each check's result, such as
`checkmuxer: ❌ test: failure (exit code 2) in 3.4s`, where it ends in the job
log or the terminal. It colours that line, its warnings and the findings it
prints on a terminal and in a GitHub Actions job log, which renders colour.
`NO_COLOR=1` turns colour off and `FORCE_COLOR=1` on, and
`checkmuxer --color never ...` or `--color always` decides whatever the
environment says. The output of the commands it runs is left as it is.

## Trying it without GitHub

`checkmuxer github fake run` runs a command against a fake GitHub API, so
checkmuxer can be wired into a Taskfile, a makefile or a script and tried
before it reports to GitHub:

```sh
checkmuxer github fake run -- task validate
```

The fake logs each request it gets to stderr, such as
`checkmuxer: fake: POST /repos/octo/example/check-runs 201: check run 1001 "lint": in_progress`,
and when the command ends, writes a report of the check runs and code scanning
uploads, as GitHub would show them, to a new temporary file whose path is the
last line it prints. `--report FILE` writes it to FILE instead,
`--report-format json` writes JSON, and `--no-report` writes none. `-C DIR` runs
the command in DIR, and `-e VAR=VAL` sets a variable for it.

The command runs as a job of its own, as in a workflow that builds
checkmuxer: the checkmuxer running the fake is first on its `PATH`, so
`go run . github fake run -- task validate` in a checkout of checkmuxer
tries that checkout's code, and `checkmuxer finalize` runs after it, so
the report shows the step summary and the check runs it cancelled.
`--no-finalize` leaves it out, for a workflow that doesn't run it.

`--fail` makes chosen requests fail, to watch checkmuxer retry or leave a
check incomplete. This fails the first two updates of a check run with 502,
which checkmuxer retries:

```sh
checkmuxer github fake run --fail 'PATCH check-runs 502 x2' -- task validate
```

The log marks each request `--fail` failed with `(--fail)`, so it can't be
taken for a mistake of checkmuxer's own.

`checkmuxer github fake serve` keeps the fake running until interrupted,
for commands from another shell, and prints the environment that points
checkmuxer at it, or with `--env-file FILE` writes it to FILE to source. It
writes its report when interrupted.
