# Examples

Runnable examples of checkmuxer with each supported tool. The first six
all do the same thing, each in its own tool's way, so they can be compared
side by side, and so can the check runs they report, which `reports/` in
each holds:

- [`go-task/`](go-task/): `Taskfile.yml`
- [`make/`](make/): `Makefile`, for GNU make
- [`mise/`](mise/): `mise.toml`
- [`npm/`](npm/): `package.json`, with `npm-run-all2` to run every script
- [`bash/`](bash/): `checks.sh`, a bash script with a function for each
  check
- [`python/`](python/): `checks.py`, a Python runner that uv runs as a
  script

The last two build a real Java project, and differ from the others (see
[Maven and Gradle](#maven-and-gradle)):

- [`maven/`](maven/): a standard Maven project, with `checks.sh`
- [`gradle/`](gradle/): a standard Gradle project, with `checks.sh`

## What they do

Each example's `validate`, or its script run without arguments, but for Maven's
and Gradle's, makes checks with the same names, running the same commands:
eleven in go-task; nine in make, mise and bash, which have no `docs-fifo` or
`workflows-fifo`; nine in Python, which has no `docs-eval` or
`workflows-eval`; and in npm, whose one `workflows` check is `workflows-eval`:

- **`lint`**: `ruff check .`, one command, the simplest case.
- **`typecheck`**: `mypy src`, likewise.
- **`test-unit`** and **`test-integration`**: `pytest tests/unit` and
  `pytest tests/integration`, two checks from one task, which shows naming
  each command.
- **`shellcheck`**: `git ls-files '*.sh' | xargs shellcheck`, a pipeline,
  which a command prefix can't wrap, so it runs as one check through `bash`.
- **`docs`**: `uv sync --group docs`, then a strict Sphinx HTML build, then
  its doctests, three commands as one check, with their output piped into
  `checkmuxer tee`. bash, make and mise start it with
  `eval "$(checkmuxer begin --eval NAME)"`.
- **`docs-fifo`**: the same three commands, with their output redirected
  into the FIFOs `checkmuxer begin --fifo` opens, which keeps stdout and
  stderr apart and needs no pipe.
- **`docs-eval`**: the same again, set up in one line with
  `eval "$(checkmuxer begin --fifo --eval NAME)"`. Python redirects in
  process instead, so it has none.
- **`workflows`**, **`workflows-fifo`** and **`workflows-eval`**:
  `uv sync --group lint`, with its output through `tee`, the FIFOs or
  `--fifo --eval` as in the three above, then `zizmor`'s SARIF piped into
  `checkmuxer findings`.

So `reports/passing.md` is the same in every example that makes the same checks,
but for its first lines, which name the command run and its exit code, and so is
`reports/failing.md`, where `sphinx-build` fails, so the docs checks fail, and
`zizmor` reports a finding, so the workflows checks do. npm's and Python's have
fewer checks, and Python's also hold the `INFO:root:building the docs` line that
its docs checks log. Where a tool can't express something directly, the example
does it the nearest way it can, such as handing a script to `bash`, and its page
in [`docs/tools/`](../docs/tools/README.md) explains each.

They do no real work. The tools they call, such as `ruff`, `uv` and
`sphinx-build`, are the fake script [`bin/fake-tool`](bin/fake-tool), linked
under each tool's name, which prints something like the real tool would;
only `uv run`, which runs the Python example, goes to the real uv.
Naming tools in `CHECKMUXER_EXAMPLE_FAIL`, separated by commas, makes them
fail, to show failing checks, `zizmor` with a finding and exit code 0 as the
real one does, and naming them in `CHECKMUXER_EXAMPLE_SLOW`
makes them take a minute, to show a cancelled run. `task examples` runs
them, as [Reports](#reports) says; checkmuxer's spec tests don't, but test
each way of using checkmuxer with fixtures of their own.

## Maven and Gradle

`maven/` and `gradle/` are standard Java projects, set up as their tool's
docs say, with nothing of checkmuxer's in the build: a `Greeter` class, a
JUnit test, Checkstyle with the rules in `config/checkstyle/checkstyle.xml`,
PMD with its default rules, and a jar. Their `checks.sh` runs each step as
a check run of its own, the same five in both: `build`, `test`,
`checkstyle`, `pmd` and `package`, with Checkstyle's and PMD's findings
read from the SARIF files they write.

So they differ from the other examples:

- **Real tools**: they run Maven, or Gradle through its wrapper, with the
  JDK and Maven from the repository's `.mise.toml`, and download their
  plugins and dependencies on the first run.
- **Breaking them**: `CHECKMUXER_EXAMPLE_FAIL` has no fake tool to fail, so
  `failing.patch` adds an empty catch block, which Checkstyle and PMD both
  reject. `reports/failing.md` is written with it applied, by
  `git apply failing.patch`.

## Running them

`task example:EXAMPLE:gha:exec` runs a command in `examples/EXAMPLE` as on
GitHub Actions, against the fake GitHub API, and
`task example:EXAMPLE:local:exec` runs it as outside GitHub Actions, where
checkmuxer only runs the commands. Both build checkmuxer into `.cache/bin`,
put it and the fake tools on `PATH`, and print the commands and environment
they use. With no command after `--`, they run the example's usual one.

Every run, `task examples`'s too, is in a temporary copy of the example, so
runs at the same time share no files, and what a run writes, such as
`node_modules/`, `target/` or `build/`, is removed with it:

```sh
task example:go-task:gha:exec -- task validate
task example:go-task:local:exec -- task validate
CHECKMUXER_EXAMPLE_FAIL=sphinx-build task example:go-task:gha:exec
```

The `gha` tasks run `checkmuxer github fake run`. It starts the fake, runs the
command after `--` in the directory `-C` names, here the copy, with the
environment that points checkmuxer at the fake and the variables `-e` sets, and
logs each request the fake gets. It exits with the command's exit code. Run in a
GitHub Actions job, it wraps the command's output in `::stop-commands::`, so the
job ignores the workflow commands the command prints for its fake job, such as
go-task's `::error` when a task fails.

## Reports

Each example's `reports/` holds what checkmuxer reported for its usual command,
every field of each check run as the GitHub API takes it, with ✅ for success
and ❌ for failure: `passing.md` with every tool passing, and `failing.md` with
one tool failing. `checkmuxer github fake run --report FILE` writes them,
leaving out what changes from run to run, such as IDs, times and durations, so
they change only when what checkmuxer reports does. `task examples` runs
each example whose tools are installed, saying which it skips, writes its
reports again, and fails if any changed, showing the change, to be checked
and committed. Neither `task validate` nor CI runs it: run it before a PR
that changes how checks are reported, run or named, and after any large
change.

## Running several commands against one fake

To run several commands against one fake, `checkmuxer github fake serve` keeps
it running and prints the environment to paste into another shell, or writes it
to a file to source:

```sh
checkmuxer github fake serve --env-file .cache/fake.env
```

Against real GitHub, the same variables point at a repository instead:
`GITHUB_ACTIONS=true`, `GITHUB_REPOSITORY=OWNER/REPO`,
`CHECKMUXER_HEAD_SHA` set to a commit in it, and a token that can create
check runs, which only a GitHub App's has, in `CHECKMUXER_TOKEN`. The check
runs then show on that commit.

## Each example

Each runs the same way with `local` in place of `gha`, and
`CHECKMUXER_EXAMPLE_FAIL=sphinx-build` fails the docs checks, apart
from Maven and Gradle, which `failing.patch` breaks instead. Each tool's page
in [`docs/tools/`](../docs/tools/README.md) says how its example works.

go-task, all checks in parallel, then one at a time, then one task:

```sh
task example:go-task:gha:exec -- task validate
task example:go-task:gha:exec -- task --concurrency 1 validate
task example:go-task:gha:exec -- task docs-fifo
```

make, whose `validate` uses `make -k` so every check runs:

```sh
task example:make:gha:exec -- make -s validate
task example:make:gha:exec -- make -s docs
```

mise, with `--continue-on-error` so a failure doesn't cancel the other
checks:

```sh
task example:mise:gha:exec -- mise run --continue-on-error validate
task example:mise:gha:exec -- mise run docs-eval
```

npm, whose tasks run `npm ci` first to install `npm-run-all2`:

```sh
task example:npm:gha:exec -- npm run -s validate
task example:npm:gha:exec -- npm test -s
task example:npm:gha:exec -- npm run -s docs-eval
```

bash, with every check a function in `checks.sh`, which runs them all or
those named:

```sh
task example:bash:gha:exec -- ./checks.sh
task example:bash:gha:exec -- ./checks.sh lint docs-eval
```

Python, through uv, which the fake `uv` hands `uv run` to:

```sh
task example:python:gha:exec -- ./checks.py
```

Maven and Gradle, all the steps or those named:

```sh
task example:maven:gha:exec -- ./checks.sh
task example:gradle:gha:exec -- ./checks.sh checkstyle pmd
```
