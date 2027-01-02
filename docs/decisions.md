# Decisions

Settled design decisions, each with its reason and the options set aside.

**Goals in order**: checkmuxer's goals, in `SPEC.md`, come in order. Each step
passing or failing as its own check comes first, as making checks is why
checkmuxer is there; being as transparent as possible second, which limits all
that follows; one prefix for most commands third; each check's details and
output fourth, so a way of integrating a tool that gets each check's status
right but its output only roughly is still worth having; the build staying
standard, with checkmuxer made to stay in place and still possible to make
optional, fifth; and generic methods, each for any tool that produces its kind
of input, without a config file, with a page in [`tools/`](tools/README.md)
saying which options and patterns a tool takes, sixth.

**Design principles in `SPEC.md`**: they are a section of it rather than a page
of their own, as a few short points don't need one more file, and a section can
be linked to as well.

**No config file**: checks are defined only by wrapping commands with `run`
or `begin`, so the runner's own file stays the one place
steps are defined. A checkmuxer config file listing checks was set aside
until a need for it shows up.

**Check runs only**: `run` reports through the Checks API alone. Reporting
through the commit status API, for tokens that can write statuses but not
checks, such as a personal access token outside Actions, was set aside for
now and is to be explored later. Statuses carry only a state, a short
description and a link, with no output or annotations.

**No `declare`**: a `declare NAME...` command, showing every check as
queued from the start of the job for `run` and `begin` to claim by name, was
dropped. It isn't worth its cost: checks a job declares but never runs stay
queued unless `finalize` runs, which it can't when the runner dies, and
queued checks block merging when they are required. Each check appears when
it starts instead.

**No annotations from plain tool output**: problem-matcher-like patterns
turning lines such as `file:line:col: message` into annotations were
dropped. Annotations come from `--findings-format sarif` and `gitlab`, from
tools that write those.

**No `::group::` wrapping, for now**: checkmuxer doesn't wrap the output it
echoes to the job log in `::group::` lines. The runner can, as
`task --output group` does, and Actions doesn't nest groups, so checkmuxer's
would clash with the runner's. Keeping parallel checks' groups apart would
also mean buffering each check's output until it ends. Each check's output
is in its own check run as well.

**A GitHub App, not a personal access token**: `GITHUB_TOKEN` can report,
but its check runs land in whichever `github-actions` suite comes first on
the sha, which can be another workflow's. No personal access token can create
check runs. So checkmuxer supports a GitHub App of its own, set up with
`github app setup`, and makes no personal access tokens.

**`GITHUB_TOKEN` on `main`**: this repository's workflow uses the app except on
`main`, where it reports with `GITHUB_TOKEN`. An Actions run's sidebar lists
the check runs made with `GITHUB_TOKEN`, but not an app's, which don't belong
to the run. The accepted risk is what the app is for: these check runs can land
in another `github-actions` suite on the same sha, such as that of the
Dependency Graph update run on `main`. `workflow_dispatch` runs on other
branches keep using the app, so that their check runs replace those of a pull
request's run on the same sha rather than showing beside them.

**`begin` and `end`**: one check can cover several commands, a pipeline or a
script, which a command prefix can't. A private port left four tasks
unreported for want of it.

**Output between `begin` and `end` through `tee` first**: commands pipe their
output, with `2>&1 |`, into `checkmuxer tee NAME`, which echoes it to the job
log and keeps it for `end`. One pipe keeps the exact order of stdout and stderr,
though it merges them, and needs no background process. It needs
`set -o pipefail` to keep the command's exit code. A pair of FIFOs fed to a
background collector, which keeps the streams apart at the cost of exact order,
followed as an option, `begin --fifo`. An fd pair the shell redirects into for a
whole stretch was set aside: go-task's shell rejects fds above 2, each `cmds:`
entry is a fresh shell, and a child process can't redirect its parent's fds
anyway.

**`--format sarif|gitlab` and `--code-scanning`**, `--format` now
`--findings-format`: findings come as SARIF or
as GitLab Code Quality JSON, which ty emits, and become annotations either
way. Uploading SARIF to code scanning is a separate flag, since private
repositories need GitHub Code Security for it. This replaces `--sarif`, as
a private port of the script found it needed.

**Findings fail the exit code too**: with `--findings-format`, a command that
exits 0 with findings, or with output that isn't the format, makes `run` exit 1,
in and outside Actions, as `gha-check-run.py` does. Tools such as zizmor exit 0
with findings, and keeping their 0 would pass the job while its check failed.
Annotations stop at 1,000, 20 requests, so a tool with thousands of findings
doesn't use up the rate limit; the summary says so. Each SARIF run uploaded
without an `automationDetails.id` gets the check's name as one, so two checks
running one tool don't replace each other's alerts.

**A `findings` command for checks of `begin` and `end`**: one command takes a
document from stdin or a file, works the same after each kind of `begin`, and
works without one. Set aside: reading the stdout FIFO, where one stray line
would fail the check and `tee` couldn't be used; a FIFO of its own, where the
documents of several commands would run together, and two SARIF documents in a
row aren't one; and `tee --findings-format`, which does less, as `tee` would
copy or keep its stdin by an option and couldn't read a file.

**Findings settings go with the document**: `--format`, `--file` and
`--code-scanning` are `findings`' own, so they are said where the document is,
and one check can mix formats, as ruff's SARIF and ty's GitLab JSON do. Set
aside: giving them to `begin`, which would give every document of a check one
format and let a second `begin` disagree, and giving them to `end`, which is
too late for a stream and would have to be carried by the `--eval` trap.

**`findings` fails the script, not `end`**: it exits 1 on findings, as a linter
does, and `end` still exits 0, so no trap changes. `end` exiting 1 was set
aside: the trap would need `|| exit 1`, and go-task ignores the exit code of a
`defer:`, so the check would fail and the job pass.

**`findings` outside a check makes its own**: a report from anywhere becomes a
check with one command. The cost is that a forgotten `begin` or a misspelt name
makes a check run rather than an error. Requiring an option such as `--new` was
set aside, as the one case where such a check run would mislead, a check open
in another scope or a `begin` that couldn't report, can be told apart. Warning
and reporting nothing, as `tee` does, was set aside, as reporting a document
alone is worth having.

**Sessions scoped by session id**: `begin`, `tee`, `fifo` and `end` find each
other by check name and scope, which is the session id with its leader's
start time and the host name. The process group was set aside because mise
gives each command of a `run` list its own, and the parent process because
mise and npm change it between commands. Two runs of one check in one scope
share a session, which fails if either fails, rather than guessing which
`end` belongs to which `begin`. Without reporting nothing is tracked at all,
so local runs in several terminals can't collide. See
[`state.md`](state.md).

**No tool icons**: per-tool icons in a PR's checks list were wanted, but the
Checks API has no icon field on a check run, and the list shows the GitHub
App's own avatar
([check runs](https://docs.github.com/en/rest/checks/runs)). Icons only on
the check run's page or in the step summary, an emoji in the check name, and
a database of tools and their icons were set aside.

**Libraries**: chosen on 2026-12-11 with the oss-health scores, out of 100,
then.

- **GitHub client**: `google/go-github` (87). It has typed clients for check
  runs, SARIF uploads and GitHub Apps, and is busy, with a new major version
  about monthly. Plain `net/http` was set aside, since it would mean writing
  those types by hand.
- **Command line**: `alecthomas/kong` (81), which parses into structs. Set
  aside: `urfave/cli` (91), which takes more code for the same commands, and
  `spf13/cobra` (49), with few commits and hundreds of open pull requests.
- **GitHub App tokens**: `golang-jwt/jwt` (74) signs the JWT, and go-github
  swaps it for an installation token. `bradleyfalzon/ghinstallation` (67,
  three committers) was set aside, since it saves only that much code.
- **Retries**: `cenkalti/backoff` v7 (68, scored on the v5 module path, when
  v6.0.1, of 2026-06-16, was the latest), under a transport of checkmuxer's own
  that reads GitHub's `Retry-After` and `X-RateLimit-*` headers. Set aside:
  `hashicorp/go-retryablehttp` (42) and `gofri/go-github-ratelimit` (8, no
  commits in a year).
- **No library**: the environment is read by a plain function, and SARIF and
  GitLab Code Quality by small structs of checkmuxer's own, since only a few
  of their fields are read. `caarlos0/env` (74) and `owenrumney/go-sarif`
  (60, two committers) were set aside.

**Retrying requests that aren't idempotent**: a request that failed in
transit, or got a 5xx, is retried even when it creates something, such as a
check run. GitHub may have made the check run before the failure, so a retry
can leave a duplicate `in_progress` one, which `finalize` doesn't know of.
That is rarer and less harmful than losing the check run, which not retrying
would do.

**stdout and stderr kept apart**: `run` gives the command a pipe for stdout
and one for stderr, copied to checkmuxer's own stdout and stderr, and both
into the tail the check run gets, each a line at a time. `gha-check-run.py`
merged stderr into stdout, which kept their order exactly but sent stderr
wherever stdout was redirected, so `checkmuxer run -- tool > out.json` would
have put the tool's warnings in the JSON. Without reporting, the command
gets checkmuxer's stdout and stderr as they are, so a terminal stays a
terminal.

**One `begin --eval` check per shell**: a shell has one `EXIT` trap, which a
second check would take over, leaving the first to be cancelled. Chaining the
traps was rejected, as the two checks' redirects would nest and the first would
collect the second's output. The shell is found by process, not by a variable,
which subshells and child scripts would inherit.

**`--eval` runs the script's `EXIT` trap after `end`**: a script may have
traps of its own when it reaches the `eval`, which the printed ones keep. Its
`EXIT` trap runs once the check is completed, as it would without checkmuxer,
so the check always ends, and the trap may `exit`, or stop and wait for
background jobs. What it prints is in the job log but not the check, its failing
doesn't fail the check, and the cleanup waits for `end`, for up to 2 minutes
when GitHub doesn't answer. Running it before `end` was rejected: a trap that
exits, as `trap 'rc=$?; rm -rf "$tmp"; exit $rc' EXIT` does, ends the shell
before `end`. So was running it before `end` in a subshell: it can't see or
wait for the script's background jobs, so a `kill $(jobs -p); wait` stops
nothing.

**A trapped signal cancels the check under `--eval`**: the script's `HUP`, `INT`
or `TERM` trap runs, and decides whether the script ends or carries on, and the
check is `cancelled` either way, as a cancelled job shows with `run`. A script
that handles the signal, carries on and succeeds gets a cancelled check too.
Going by the exit code, leaving the trap as it is, was rejected: with `exit 1`
in the trap a cancelled job shows as a failed check, and with `exit 0` as a
successful one. A signal the script ignores stays ignored.

**The shell lists its traps into a file for checkmuxer to read**: dash's
`$(trap)` lists only ignored signals, and a trap's body can span lines and hold
quotes. The shell writes the list, and `eval-traps` prints code that evaluates
each body as the shell quoted it. Splitting the list in shell code was set
aside, as a `trap` function can't be defined in every shell.

**FIFO output live by default**: the `begin --fifo` collector echoes what it
reads to the job log live, through the stdout and stderr `begin` was given, for
every tool. Tried with go-task 3.54.0 (also with `output: prefixed` and
`group`), GNU make 4.4.1, npm 12.2.3 and `sh`, a background process holding that
output doesn't hold up the tool, which hands its commands its own pipe. mise
running tasks in parallel reads each command's output itself and waits for it to
close before the next `run` entry. Tried with mise 2026.12.3 and 2026.12.20,
that doesn't hang: mise waits 10 seconds and goes on, and what the collector
echoes after that is missing from the job log, though not from the check run. It
happens when `begin` and `end` are separate `run` entries, and when tasks
running in parallel share one check, where `CHECKMUXER_JOB_LOG = "at-end"` under
`[env]` avoids it; a task that is one script with a check of its own has no
delay and loses nothing. `at-end` by default was set aside, as nothing would
show while a long check runs, and every tool would pay for one tool's case; an
`auto` that looks for mise was set aside as it names a tool. The Actions runner
waits up to 5 seconds for a step's pipes after its shell exits
([`ProcessInvoker.cs`](https://github.com/actions/runner/blob/main/src/Runner.Sdk/ProcessInvoker.cs)),
which only costs time when `end` never ran.

**A script with traps dies of the signal it got**: the examples that end a check
from an `EXIT` trap also trap `HUP`, `INT` and `TERM` with `exit 129`,
`exit 130` and `exit 143`, and the `EXIT` trap, after `end`, resets them and
sends the shell the same signal. `begin --eval` prints those traps too, for each
signal the script doesn't trap itself. Tried with bash 5.3.9 (also `--posix`)
and busybox 1.38.0: when a signal stops the script, bash runs the `EXIT` trap
with `$?` 0, so `end` reported a cancelled run as `success`, and busybox doesn't
run it at all. With the signal traps, both run it with the signal's code, and
`end` reports `cancelled`, which it also does for 129. mise 2026.12.3 sends
`SIGTERM` to a task's process group when another task fails, which is how this
came to light. Exiting with that code, a line less, was set aside: an exit code
can't stand in for a signal, as
["Proper handling of SIGINT/SIGQUIT"](https://www.cons.org/cracauer/sigint.html)
sets out, and a bash script that called such a script carried on after a Ctrl-C.

**Under an `EXIT` trap of its own, bash kills itself for the signal**: a
script's `EXIT` trap may `exit`, which would end a script that only exited with
130 by that code, and a script that called it would carry on. A bash that is
dying of a signal runs the `EXIT` trap and dies of it whatever the trap does, so
the printed signal trap resets itself and sends the signal there. Plain `sh`
runs no `EXIT` trap then, so it keeps `exit 130`.

**`run` tells a Ctrl-C from a `SIGINT` of its own by the terminal**: a
terminal's Ctrl-C reaches `run` and its command alike, and passing it on would
make two, which some tools take as a wish to skip their cleanup. So `run` keeps
the first `SIGINT`, and the first `SIGQUIT`, when it is in the foreground
process group of its controlling terminal and the command is in its group, as
[uv](https://docs.rs/crate/uv/0.11.8/source/src/child.rs) does, and passes on
every other. It asks the terminal rather than whether stdin is one, so it is
right with stdin redirected. A single `SIGINT` sent to `run` alone in the
foreground is lost, and one sent to a whole group without a terminal arrives
twice. Set aside:

- **By the sender**, as
  [sudo](https://www.sudo.ws/docs/man/sudo.man/#Signal_handling) does: Go
  doesn't tell a program who sent a signal.
- **Never passing it on**, as
  [`system()`](https://pubs.opengroup.org/onlinepubs/9799919799/functions/system.html)
  does: it loses those sent to `run` alone, which is how the Actions runner
  [cancels a step](https://github.com/actions/runner/blob/main/src/Runner.Sdk/ProcessInvoker.cs).
- **Always passing it on**: a Ctrl-C arrives twice.
- **A process group of the command's own**, as GNU `timeout` takes: the command
  can't read from the terminal, and if `run` hands the terminal over, a bash
  script around it carries on after a Ctrl-C.
- **A witness process** in `run`'s group, to show whether the group got the
  signal: one more process for each `run` and a wait at each signal, for a case
  that takes a `kill -INT` of a `run` in a terminal's foreground.

**Runnable examples**: each supported tool has an example under `examples/`,
with fake tools and the fake GitHub API of `github fake`, which its page in
`docs/tools/` links. Each page stands on its own, with code of its own that
the example reflects but doesn't have to match, as **Doc snippets** says, so
no spec test keeps the two in step.

**Doc snippets**: the code blocks of the pages in `docs/tools/`, and the bash
ones in `docs/integration.md`, are copied from regions of a doc example per
page, in `docs/tools/TOOL/code/`, between `<!-- snippet: PATH#NAME -->` and
`<!-- endSnippet -->`, with PATH relative to the page. `task doc-examples`
runs the doc examples as `task examples` runs `examples/`, so every block a
page shows has run, while the pages stay apart from `examples/`, which show
everything at once. `tools/snippets`, our own small Go command, fills the
blocks in `task fix` and the prek hook, and `task check` fails on a block
that doesn't match its region. cog needs a Python generator per block,
MarkdownSnippets brings .NET, and embedmd has had no release since 2018.

**Spec tests test methods, examples run locally**: the spec tests test each
way of using checkmuxer, `run`, `begin`, `tee` and `end`, FIFOs and `eval`,
with small fixtures of their own in `tests/spec/testdata/`, in each shell
and under each tool, run when it is installed, rather than by running the
examples. `task examples` runs the examples and fails if a report changed;
`task validate`, and so CI, runs none, so it needs no example's tools;
`task doc-examples` is the same for the doc examples.
Running it is left to people and agents, before a PR that changes how
checks are reported, run or named, and after any large change. A scheduled
or manual workflow running it is the way back if examples break unnoticed.

**The fake GitHub API ships as `github fake`**: the fake that the examples
and spec tests run against is part of checkmuxer, as `github fake run` and
`github fake serve`, so anyone with the binary can try checkmuxer, its
examples and their own tasks without GitHub. It replaced `cmd/githubfake`
without an alias, as that was never released. The report goes to a new
temporary file by default, so a run always leaves one to look at and two
runs never share one, and `--no-report` turns it off. The fake logs each
request it gets, can fail requests on demand to show checkmuxer's retries,
poses as any repository and commit, and reports code scanning uploads and
JSON as well.

**Colour, and a line on each check's result**: checkmuxer colours what it prints
for people, on a terminal and under GitHub Actions too, whose job log renders
colour, with `NO_COLOR`, `FORCE_COLOR` and `--color` to choose, spelt as other
tools spell them. It prints a line on each check's result whether colour is on
or not. Help stays plain: kong has no colour, and working
around that wasn't wanted.

**Silent where no report is expected**: outside GitHub Actions, or with
reporting turned off, checkmuxer says nothing of its own accord, not even the
line on a check's result, and `--verbose` brings both back. Printing the line
there always, for a local overview of results, was rejected, as checkmuxer is
to stay in front of commands without changing what they print. So was a reason
whenever `begin --eval` is run by hand on a terminal, as a special case for a
silence the README announces. In a job that can't report, the reason names each
missing setting rather than listing all that reporting needs, which would leave
the reader to find what is missing.

**`run` becomes the command**: where nothing is left for `run` to do once the
command has ended, it replaces itself with it, so there is no signal, terminal
or exit status to pass on, and so nothing to get wrong. Staying as its parent
and forwarding better was rejected, as it only comes close to the bare command.

**`--findings-format` and `--findings-file`**: `run --format` is renamed
`--findings-format`, as `--format` didn't say what it is the format of, and
`--findings-file` reads the document from a file the command writes, for
tools that only write their report to a file, such as Checkstyle and PMD
under Maven and Gradle. "Findings" is checkmuxer's word for what it reads
from the document; "results", SARIF's word, would clash with the result
line, and "report" is `github fake`'s. `--format` goes without an alias,
as it was never released. A file older than the command counts as
not written, so a stale report never decides a check.

**Variables through a resolver of checkmuxer's own**: each option that can has
a `CHECKMUXER_*` variable, read by a kong resolver from a tag of checkmuxer's
own, so the option wins, a set but empty variable counts as unset, and a bad
value is named by its variable. Exclusive groups are checkmuxer's own too.
Kong's `env:` tag and its `xor` groups count a variable as given, so it would
conflict with an option rather than give way to it, and `env:` reads the
process's environment directly. A pass after parsing would go around kong's
checks. `urfave/cli` and `go-arg` don't give that order either.

**Fake flags have variables of their own**: `CHECKMUXER_FAKE_*`, so a job's
real `CHECKMUXER_HEAD_SHA` or `CHECKMUXER_APP_REPO` never changes what the fake
poses as, and committed reports stay the same. An option has no variable only
where one would be wrong, such as consent to a change or what describes one
run, and [`cli.md`](cli.md#options-without-a-variable) lists each with its
reason.

**XDG paths by checkmuxer's own code**: one small function takes an XDG
variable when it is an absolute path and the default under `HOME` otherwise.
`adrg/xdg` has no place for the option and `CHECKMUXER_*` variable, which come
first, and for the XDG step alone needs a wrapper larger than the rule it
brings; the other libraries looked at use a relative path as it is or read the
process's environment.

**A variable is named after its option**, as `CHECKMUXER_NAMESPACE` is after
`--namespace`, so it can be guessed from the option, and the docs say which are
for one check: the name, findings format, findings file and code scanning, which
a task runner can then set per task. More goes in the name where the option's
alone isn't clear:

- **A group of commands has its own prefix**: `CHECKMUXER_APP_*` for
  `github app` and `CHECKMUXER_FAKE_*` for `github fake`. Their options aren't
  a job's, although reporting reads the app's credentials,
  `CHECKMUXER_APP_CLIENT_ID` and `CHECKMUXER_APP_PRIVATE_KEY`, and they share
  names such as `--name` with options that are.
  `CHECKMUXER_DATA_DIR` and `CHECKMUXER_DOWNLOAD_DIR`, which only `github app`
  reads, go without one.
- **The command's name comes in where an option's name says too little by
  itself, or means something else in another command**: `findings --format` and
  `--file` are `CHECKMUXER_FINDINGS_FORMAT` and `CHECKMUXER_FINDINGS_FILE`,
  which `run --findings-format` and `--findings-file` share. `RUN_` goes in a
  name only by this rule, for an option of `run` alone whose name needs it,
  never to mark a variable as being for one check.
- **Being for one command isn't enough by itself**, as with
  `CHECKMUXER_JOB_LOG` for `begin`: the variable stays named after the option,
  whichever commands take it.

A `RUN_` prefix for the variables of one check, "run" being short for check run,
was set aside: only someone who knows the rule sees it, and it looks like the
`run` command, although `begin` and `findings` read them too. A `CHECK_` prefix,
as in `CHECKMUXER_CHECK_NAME`, was set aside as it doesn't match `--name`.

The variables of one check are removed from what `run` starts and unset by
`begin --eval`, so nothing nested takes another check's name or format. A
bad findings format or code scanning value is a usage error rather than the
warning other reporting variables give, since leaving a mistyped format out
would let a check with findings pass.

**No tool known by name**: checkmuxer reads no variable of a task runner's, and
no option, value or default is named after a tool or chosen for one. What a
tool needs, its page in [`tools/`](tools/README.md) says, and where a tool
would work better with behaviour checkmuxer lacks, that becomes a value named
for what it does, as `at-end` is. So a `run` without `--name` or
`CHECKMUXER_NAME` takes the command's base name: a tool that names its
tasks in a variable can pass it on, as in `--name "$MISE_TASK_NAME"`. A
variable listing which variables to try, such as
`CHECKMUXER_NAME_FROM=MISE_TASK_NAME`, was set aside, as `--name` says the
same without a new setting, and keeping the mise and npm variables as defaults
was set aside since each new tool would need a code change.

**release-please**: it keeps a release PR open with the version and notes taken
from the squash commits' subjects, and merging it releases; GoReleaser builds
the assets. semantic-release was set aside, as it releases on every `fix` or
`feat` as it lands, rather than weekly and with a PR that can hold a release
back, and can't start at `0.x`, and tagging by hand, as the maintainer would
pick and type each version. The notes are only in GitHub releases, with no
`CHANGELOG.md`. `docs` and `refactor` changes make releases too, along with
release-please's default types, so documentation and restructuring reach users
without waiting for a `feat` or `fix`.

**Weekly releases**: a scheduled workflow merges the release PR on Mondays, so
releases don't wait for the maintainer, who holds one back by making the PR a
draft; a weekly release goes out without anyone looking at it first. It waits
for the `Release` workflow and `validate` on `main`'s newest commit, since a PR
merged after the release PR's last update would ship without being in the notes.
It doesn't share the `Release` workflow's concurrency group, as GitHub keeps
only one waiting run per group, so it could replace the run that was to update
the release PR. It reads results as workflow runs, with `GITHUB_TOKEN`'s
`actions: read`, so the release App needs no more access. The logic is in
[`scripts/merge-release-pr.py`](../scripts/merge-release-pr.py), which the
workflow and `task release:merge` run. It is one file with its packages, lint
rules and tests, run with uv, so that other repositories can take it as it is,
which a Go tool in this module couldn't be; a shell script would have needed a
test framework of its own. Its packages are installed before the App's token is
made, with no lock file: the file bounds the packages the script runs on, but
not `pytest`, which it also imports, the other dev tools or any of their
dependencies, so a bad new release of one would run with the token, which under
`task release:merge` is the maintainer's own. That risk is accepted for now.
GitHub's auto-merge was set aside, as it waits only for the PR's own checks.

**Publish last**: a release is a draft until its assets are uploaded and
attested, since a published one can't be changed. A failed build leaves the
draft for a re-run of `publish` to complete. `publish` runs also when
`release-please` failed after making the release, which a re-run of it wouldn't
make again.

**A GitHub App for releases**: an App used only for releases opens the release
PR, merges it each week and tags, with its key in the `release` environment,
which only `main` can use. CI doesn't run on a PR opened with `GITHUB_TOKEN`
without approval, and a ruleset can't let only one workflow's `GITHUB_TOKEN`
create release tags. `publish`, which runs the repository's build, gets only
`GITHUB_TOKEN`, which can upload to the draft and publish it but not create a
release tag.

**PR titles checked by a workflow of its own**: it runs again when a title is
edited, without rerunning `validate`, and is one bash pattern, so it needs no
action or tool.

**Provenance can name another commit**: `publish` builds the release tag, while
an attestation records the commit of the run that made it. They differ only when
a later push's run makes the release, as when the release PR's run failed before
making it. `gh attestation verify --repo` still passes; one given the tag's
commit as `--source-digest` fails. Failing `publish` on a mismatch was set
aside, as the draft would then need a new version, and building from a run
started at the tag, as more than so rare a case is worth.

**Bash 4.4 or newer**: bash scripts that use `begin --eval`, the FIFOs or
traps, as in [`tools/`](tools/README.md), need it; current Linux distributions
have it or a later one. Supporting the bash 3.2 that comes with macOS was set
aside, as anyone there can install a newer one. The GitHub Action's
`scripts/setup-action.sh` is the exception, and runs with 3.2, as that is what
macOS runners give it. `checkmuxer run` works whatever shell calls it. See
[Shells](installing.md#shells).

## Namespaces

GitHub lists, rolls up and protects only the check run created last with a name
in a suite, so matrix legs running the same checks replaced each other's. A
step gets no environment variable with its matrix values or the job's display
name, and legs differ only in `RUNNER_NAME` and `RUNNER_TRACKING_ID`, so
there is **no default**: the job sets the namespace. A namespace is given as an
option or a variable on each reporting command, rather than as a flag before the
command, which the `github app` commands would show too.

**`finalize` summarises what started since the last one**, so that legs
without a namespace which run one after another in one state directory each
get their summary. No default variable tells them apart, and
`job.check_run_id` and `strategy.job-index` are contexts a workflow would have
to pass in, on both sides of a container, where setting a namespace is as much
work. `RUNNER_NAME` in the directory's name was set aside: it is the same for
legs one after another, and isn't passed into a container. `RUNNER_TRACKING_ID`
was set aside as undocumented, and it isn't passed into a container either.

**`/` by default, settable**: GitHub shows a name as given and sorts an App's
check runs by it, so a prefix groups them. `/` is short, as in
`codecov/patch`, and nests. ` / ` reads as a workflow and job, and is awkward
in shells and branch protection; `:` reads as a message.

**A journal per namespace**: the namespace is part of the job's state
directory, so no `finalize` or `end` can touch another's checks, and sessions
are found as before. A `namespace` field in one journal was set aside, as one
lock would serve all, and a `finalize` could still see every namespace.
