# Command line

```console
checkmuxer [--color auto|always|never] COMMAND ...
```

`checkmuxer`, `checkmuxer github`, `checkmuxer github app` and
`checkmuxer github fake` alone show their help and subcommands, and exit 0.
Every command takes `-h` or `--help`, and `--color`:

- **`--color auto|always|never`**: whether to colour the output, decided for
  stdout and stderr apart. With `auto`, the default, a stream gets colour when
  `NO_COLOR` is unset or empty and either `FORCE_COLOR` is neither empty nor
  `0`, `GITHUB_ACTIONS` is `true`, or the stream is a terminal. `always` and
  `never` win over the environment. [`output.md`](output.md) says what is
  coloured.

[`usage.md`](usage.md) shows how checkmuxer is wired into a workflow and into
go-task, make, mise tasks, npm scripts, shell scripts, Python, and Maven and
Gradle builds. When it reports to GitHub, and the environment it reads, is in
[`reporting.md`](reporting.md).

## `run`: runs a command as a check run

```console
checkmuxer run [--name NAME] [--findings-format sarif|gitlab [--findings-file PATH]] [--code-scanning] -- COMMAND [ARG...]
```

Runs the command as the check run NAME, and exits with the command's exit
code, or 128+N when signal N kills it. The command's output goes to the job
log as it comes, and its tail, the last 200 lines and at most 60,000 bytes, or
30,000 with `--findings-format`, goes into the check run.

`run` passes `SIGINT`, `SIGTERM` and `SIGHUP` on to the command. A check run so
interrupted, or whose command one of them kills, completes as `cancelled`.
`run` then prints [the result line](output.md#the-result-line).

With `--findings-format`, stdout is a SARIF or GitLab Code Quality document. It
is summarised into the check run and turned into annotations. Any finding, or
output that isn't such a document, fails the check run, and makes `run` exit 1
when the command exited 0. A document over 64 MiB counts as not one.

- **SARIF levels**: `error` gives a failure annotation, `note` and `none` a
  notice, and any other level a warning.
- **Code Quality severities**: `info` gives a notice, `minor` a warning, and
  any other severity a failure.
- **Files**: a finding's file is taken relative to `GITHUB_WORKSPACE`, or
  outside Actions to the working directory, with a relative location read from
  the directory `run` runs in. A finding with no file, or with one outside the
  workspace, gets no annotation and shows only in the check run's text, which
  lists the first 50 findings.
- **Outside Actions**: the findings go to stderr.

Its flags come before `--`, and a flag `run` doesn't know is a usage error:

- **`-n`, `--name NAME`**: the check run's name. Defaults to `MISE_TASK_NAME`,
  then `npm_lifecycle_event`, then the command's base name.
- **`--findings-format sarif|gitlab`**: read stdout as a SARIF or GitLab Code
  Quality document, as described above.
- **`--findings-file PATH`**: with `--findings-format`, the document is the
  file PATH the command writes, relative to the directory `run` runs in, read
  once the command exits. The command's stdout then goes to the job log as
  without `--findings-format`. A file that is missing, or older than the
  command, as one left from an earlier run is, counts as no document, and is
  left in place.
- **`--code-scanning`**: needs `--findings-format sarif`, and also uploads the
  SARIF to code scanning.

## `begin`: opens a check run for the commands until `end`

```console
checkmuxer begin [--fifo [--eval] [--job-log auto|live|at-end]] NAME
```

Opens the check run NAME, which
[`end`](#end-completes-a-check-run-that-begin-opened) completes, so one check
covers every command run between them. Their output reaches the check run
through [`tee`](#tee-copies-stdin-to-the-job-log-and-an-open-check-run), or
through the FIFOs that `--fifo` opens.

- **`--fifo`**: opens a FIFO each for stdout and stderr, read by a collector in
  the background. [`fifo`](#fifo-prints-the-path-of-a-check-runs-fifo) prints
  their paths, for commands to redirect into.
- **`--eval`**: with `--fifo`, prints the shell code that redirects the rest of
  a script into the FIFOs and runs `end` on exit.
- **`--job-log auto|live|at-end`**: with `--fifo`, when the output reaches the
  job log. With `live` the collector echoes it to the job log as it reads, and
  with `at-end` `end` prints it instead. `auto`, the default, is `at-end` under
  mise and `live` elsewhere.

## `end`: completes a check run that `begin` opened

```console
checkmuxer end NAME EXIT_CODE
```

Completes the check run NAME, which
[`begin`](#begin-opens-a-check-run-for-the-commands-until-end) opened, with the
conclusion that EXIT_CODE, the exit code of the commands since `begin`, gives.
The check run completes once every `begin NAME` has its `end`. `end` prints
[the result line](output.md#the-result-line) when it completes the check run.

## `tee`: copies stdin to the job log and an open check run

```console
checkmuxer tee NAME
```

Copies its stdin to the job log and to the log of the open check run NAME, whose
tail [`end`](#end-completes-a-check-run-that-begin-opened) sends. Commands pipe
into it with `2>&1 |`, which keeps the exact order of their output.

## `fifo`: prints the path of a check run's FIFO

```console
checkmuxer fifo NAME stdout|stderr
```

Prints the path of the FIFO for stdout or stderr of the check run NAME, which
[`begin --fifo`](#begin-opens-a-check-run-for-the-commands-until-end) opened,
for commands to redirect into.

## `finalize`: cancels the check runs a job left open

```console
checkmuxer finalize
```

Runs at the end of the job, under `if: always()`. Marks each check run this job
started and didn't complete as `cancelled`, printing
[the result line](output.md#the-result-line) for each, and writes a summary of
all of them to `GITHUB_STEP_SUMMARY`.

## `github app setup`: registers a GitHub App for checkmuxer

```console
checkmuxer github app setup [--org ORG] [--name NAME] [--repo OWNER/NAME]... [--key-file PATH] [--no-browser] [--apply]
```

Registers a GitHub App for checkmuxer through GitHub's manifest flow, for the
user or for `--org`. It listens on a free port of `127.0.0.1` and opens the
browser on a local page that posts the manifest to GitHub: a private app with
no webhook and with `checks: write`, `security_events: write` and
`metadata: read`.

When GitHub sends the browser back with a code and the `state` it was given,
`github app setup` swaps the code for the app's credentials and writes the
private key, readable by its owner alone, never over a file that is there. It
then prints the app's install URL, and the `gh variable set` and
`gh secret set` commands that give each `--repo` the client id and the key. It
uses `GITHUB_SERVER_URL` and `GITHUB_API_URL` when they're set.

- **`--org ORG`**: registers the app for the organization ORG rather than for
  the user.
- **`--name NAME`**: the app's name, unique on GitHub. Defaults to
  `checkmuxer-ORG`, or to `checkmuxer-` and a random suffix.
- **`--repo OWNER/NAME`**: a repository to give the app's credentials.
  Repeatable.
- **`--key-file PATH`**: where to write the private key. Defaults to
  `$XDG_CONFIG_HOME/checkmuxer/SLUG.private-key.pem`.
- **`--no-browser`**: prints the URL to open, without opening a browser.
- **`--apply`**: runs the `gh` commands rather than only printing them.

## `github fake run`: runs a command against a fake GitHub API

```console
checkmuxer github fake run [FAKE FLAG...] [--no-finalize] [-C DIR] [-e VAR=VAL]... [--] COMMAND [ARG...]
```

Serves a fake GitHub API, as the
[fake flags](#fake-flags-the-flags-github-fake-run-and-serve-share) say, so
checkmuxer can be tried without GitHub. Runs the command in the environment that
points checkmuxer at the fake, without the variables of a GitHub Actions job it
runs in, and exits with the command's exit code.

As a workflow that builds checkmuxer does, it runs the command as a job of its
own:

- checkmuxer itself is first on the command's `PATH`.
- the command gets a `RUNNER_TEMP` and a `GITHUB_STEP_SUMMARY` of its own.
- the command gets `GITHUB_REPOSITORY` from `--repository`,
  `CHECKMUXER_HEAD_SHA` from `--head-sha`, and `GITHUB_REF=refs/heads/main`,
  without which `run --code-scanning` uploads nothing.
- `checkmuxer finalize` runs after the command, so check runs it left open are
  cancelled and the report holds the step summary too.

Under Actions, the command's output is wrapped in `::stop-commands::`, so the
job doesn't act on workflow commands meant for the fake job.

Its flags come before the command, or before `--`, so the command's own flags
reach it. Besides the
[fake flags](#fake-flags-the-flags-github-fake-run-and-serve-share):

- **`--no-finalize`**: doesn't run `checkmuxer finalize` after the command.
- **`-C`, `--dir DIR`**: runs the command in DIR.
- **`-e`, `--env VAR=VAL`**: sets VAR for the command, expanding `$VAR` in its
  value. Repeatable.

## `github fake serve`: serves a fake GitHub API until interrupted

```console
checkmuxer github fake serve [FAKE FLAG...] [--env-file FILE]
```

Serves a fake GitHub API, as the
[fake flags](#fake-flags-the-flags-github-fake-run-and-serve-share) say, until
interrupted, printing the environment that points checkmuxer at it as shell
exports.

- **`--env-file FILE`**: also writes that environment to FILE.

## Fake flags: the flags `github fake run` and `serve` share

```console
[--addr ADDR] [--repository OWNER/NAME] [--head-sha SHA] [--fail SPEC]...
[--report FILE | --no-report] [--report-format markdown|json] [--quiet]
```

[`github fake run`](#github-fake-run-runs-a-command-against-a-fake-github-api)
and
[`github fake serve`](#github-fake-serve-serves-a-fake-github-api-until-interrupted)
both take these. Both log each request the fake gets to stderr, with its method,
path, status and what it did or why it was refused. When the command ends, or
`serve` is interrupted, they write a report of the check runs and code scanning
uploads, as GitHub would show them. The report leaves out what changes from run
to run, such as IDs, times, durations and the directory's absolute path, so it
can be committed and compared.

- **`--addr ADDR`**: the address the fake listens on, a free port of
  `127.0.0.1` by default.
- **`--repository OWNER/NAME`**: the repository the fake poses as,
  `octo/example` by default. It answers 404 for any other.
- **`--head-sha SHA`**: the commit the check runs go on, forty zeros by
  default.
- **`--fail 'METHOD PATH STATUS [xTIMES]'`**: fails the matching requests, so
  checkmuxer's retries can be watched. PATH is below `/repos/OWNER/NAME/`
  unless it starts with `/`, and `METHOD` `*` matches any. A request fails once,
  or TIMES times, or with `x*` always. `429` comes with `Retry-After`, and `403`
  as a spent rate limit. Repeatable.
- **`--report FILE`**: writes the report to FILE, creating its directory,
  rather than to a new temporary file. That file is named
  `checkmuxer-fake-report-*.md`, or `.json` for JSON, and its path is the last
  line on stderr.
- **`--no-report`**: writes no report.
- **`--report-format markdown|json`**: the report's format, Markdown by
  default.
- **`-q`, `--quiet`**: doesn't log each request the fake gets.

A malformed `--repository`, `--head-sha` or `--fail` is a usage error.
