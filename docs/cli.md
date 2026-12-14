# Command line

```console
checkmuxer [--color auto|always|never] COMMAND ...
checkmuxer run [--name NAME] [--findings-format sarif|gitlab [--findings-file PATH]] [--code-scanning] -- COMMAND [ARG...]
checkmuxer begin [--fifo [--eval] [--job-log auto|live|at-end]] NAME
checkmuxer tee NAME
checkmuxer fifo NAME stdout|stderr
checkmuxer end NAME EXIT_CODE
checkmuxer finalize
checkmuxer github app setup [--org ORG] [--name NAME] [--repo OWNER/NAME]... [--key-file PATH] [--no-browser] [--apply]
checkmuxer github fake run [FAKE FLAG...] [--no-finalize] [-C DIR] [-e VAR=VAL]... [--] COMMAND [ARG...]
checkmuxer github fake serve [FAKE FLAG...] [--env-file FILE]
```

The fake flags, which `github fake run` and `serve` both take:

```console
[--addr ADDR] [--repository OWNER/NAME] [--head-sha SHA] [--fail SPEC]...
[--report FILE | --no-report] [--report-format markdown|json] [--quiet]
```

`checkmuxer`, `checkmuxer github`, `checkmuxer github app` and
`checkmuxer github fake` alone show their help and subcommands, and exit 0.

- **`run`**: runs the command as the check run NAME, which defaults to
  `MISE_TASK_NAME`, then `npm_lifecycle_event`, then the command's base
  name, and exits with the command's exit code, or 128+N when signal N
  kills it. Its output goes to the job log as it comes, and its tail, the
  last 200 lines and at most 60,000 bytes, or 30,000 with
  `--findings-format`, goes into the check run. `run` passes `SIGINT`,
  `SIGTERM` and `SIGHUP` on to the command, and a check run so
  interrupted, or whose command one of them kills, completes as
  `cancelled`. It then prints [the result line](output.md#the-result-line).
  With `--findings-format`, stdout is a SARIF or GitLab Code Quality
  document: it is summarised into the check run and turned into
  annotations, and any finding, or output that isn't such a document,
  fails the check run, and makes `run` exit 1 when the command exited 0.
  A document over 64 MiB counts as not one. SARIF's `error` level gives a
  failure annotation, `note` and `none` a notice, and any other level a
  warning; Code Quality's `info` severity gives a notice, `minor` a
  warning, and any other a failure. A finding's file is taken relative to
  `GITHUB_WORKSPACE`, or outside Actions to the working directory, with a
  relative location read from the directory `run` runs in; a finding with
  no file, or with one outside the workspace, gets no annotation and shows
  only in the check run's text, which lists the first 50 findings.
  Outside Actions the findings go to stderr. With `--findings-file PATH`,
  the document is the file PATH the command writes, relative to the
  directory `run` runs in, read once it exits,
  and its stdout goes to the job log as without `--findings-format`; a file
  that is missing, or older than the command, as one left from an earlier
  run is, counts as no document, and is left in place.
  `--code-scanning`, which needs `--findings-format sarif`, also uploads
  the SARIF to code scanning. A flag `run` doesn't know, before `--`, is a
  usage error.
- **`begin`** and **`end`**: open the check run NAME, and complete it with
  the conclusion EXIT_CODE gives, so one check covers every command run
  between them. `end` prints the result line when it completes the check run.
- **`tee`**: copies its stdin to the job log and to the log of the open
  check run NAME, whose tail `end` sends. Commands pipe into it with
  `2>&1 |`, which keeps the exact order of their output.
- **`begin --fifo`** and **`fifo`**: `begin --fifo` opens a
  FIFO each for stdout and stderr, read by a collector in the background,
  and `fifo` prints their paths for commands to redirect into. With
  `--eval`, `begin` prints the shell code that redirects the rest of a
  script into them and runs `end` on exit.
  The collector echoes to the job log as it reads, or with `--job-log
  at-end`, the default under mise, `end` prints the output instead.
- **`finalize`**: run at the end of the job under `if: always()`. Marks each
  check run this job started and didn't complete as `cancelled`, printing
  the result line for each, and writes a summary of all of them to
  `GITHUB_STEP_SUMMARY`.
- **`github app setup`**: registers a GitHub App for checkmuxer through GitHub's
  manifest flow, for the user or for `--org`. It listens on a free port of
  `127.0.0.1` and opens the browser on a local page that posts the manifest to
  GitHub: a private app named `checkmuxer-ORG`, or `checkmuxer-` and a random
  suffix, with no webhook and with `checks: write`, `security_events: write` and
  `metadata: read`. When GitHub sends the browser back with a code and the
  `state` it was given, `github app setup` swaps the code for the app's
  credentials and writes the private key, readable by its owner alone, to
  `--key-file` or to `$XDG_CONFIG_HOME/checkmuxer/SLUG.private-key.pem`, never
  over a file that is there. It then prints the app's install URL and the
  `gh variable set` and `gh secret set` commands that give each `--repo` the
  client id and the key, and runs them only with `--apply`. It uses
  `GITHUB_SERVER_URL` and `GITHUB_API_URL` when they're set.
- **`github fake run`** and **`github fake serve`**: serve a fake GitHub API on
  `--addr`, a free port of `127.0.0.1` by default, so checkmuxer can be tried
  without GitHub. `run` runs the command, in `-C DIR` and with each
  `-e VAR=VAL` set, in the environment that points checkmuxer at the fake,
  without the variables of a GitHub Actions job it runs in, and exits with the
  command's exit code. As a workflow that builds checkmuxer does, it runs the
  command as a job of its own: checkmuxer itself is first on its `PATH`, it gets
  a `RUNNER_TEMP` and a `GITHUB_STEP_SUMMARY` of its own, and
  `checkmuxer finalize` runs after it, unless `--no-finalize`, so check runs it
  left open are cancelled and the report holds the step summary too. Its flags
  come before the command, or before `--`, so the command's own flags reach it.
  Under Actions, the command's output is wrapped in `::stop-commands::`, so the
  job doesn't act on workflow commands meant for the fake job. `serve` runs
  until interrupted, printing that environment as shell exports, and writes it
  to `--env-file`. Both log each request the fake gets to stderr, with its
  method, path, status and what it did or why it was refused, unless `--quiet`.
  They pose as `--repository`, `octo/example` by default, and answer 404 for any
  other, and the check runs go on `--head-sha`, forty zeros by default.
  `--fail 'METHOD PATH STATUS [xTIMES]'` fails the matching requests, PATH below
  `/repos/OWNER/NAME/` unless it starts with `/`, `METHOD` `*` for any, once or
  TIMES times or with `x*` always, so checkmuxer's retries can be watched; `429`
  comes with `Retry-After` and `403` as a spent rate limit. When the command
  ends, or `serve` is interrupted, they write a report of the check runs and
  code scanning uploads, as GitHub would show them, to a new temporary file
  whose path is the last line on stderr, to `--report FILE`, or with
  `--no-report` to none. The temporary file is named
  `checkmuxer-fake-report-*.md`, or `.json` for JSON, and `--report`
  creates FILE's directory. The report is Markdown or with
  `--report-format json` JSON, and leaves out what changes from run to run,
  such as IDs, times, durations and the directory's absolute path, so it
  can be committed and compared. `run` gives the command
  `GITHUB_REPOSITORY` from `--repository`, `CHECKMUXER_HEAD_SHA` from
  `--head-sha`, and `GITHUB_REF=refs/heads/main`, without which
  `run --code-scanning` uploads nothing. A malformed `--repository`,
  `--head-sha` or `--fail` is a usage error.

[`usage.md`](usage.md) shows how it's wired into a workflow and into
go-task, make, mise tasks, npm scripts, shell scripts, Python, and Maven and
Gradle builds. When it reports to GitHub, and the environment it reads, is in
[`reporting.md`](reporting.md).
