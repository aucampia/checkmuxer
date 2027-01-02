# Integration

How a tool's steps reach checkmuxer, and what that gives for the
goals in [`SPEC.md`](../SPEC.md#goals): each step passing or failing as its
own check, and each check showing its failure's details and its own output.
[`tools/README.md`](tools/README.md) lists a page per tool, with each method
as that tool uses it. The command line is in [`cli.md`](cli.md).

checkmuxer supports three methods today. Each works with anything that runs
commands, and needs nothing of checkmuxer's in the tool itself, but each step
that should be a check has to be a command, or commands, the tool runs.
[Shells](installing.md#shells) says which shells the scripts here need:

- **[Wrapping a command](#wrapping-a-command)**: `checkmuxer run -- COMMAND`
  makes one command a check.
- **[Bracketing commands](#bracketing-commands)**: `checkmuxer begin` and
  `checkmuxer end` around several commands make them one check, with their
  output piped into `checkmuxer tee` or redirected into FIFOs. In a shell,
  start with `eval "$(checkmuxer begin --eval NAME)"`.
- **[Redirecting a script](#redirecting-a-script)**: one line at the top of a
  script, `eval "$(checkmuxer begin --fifo --eval NAME)"`, makes the rest of
  the script one check.

For the last two, `--eval` is recommended: it sets up the `end` for you and
[keeps the script's own traps](#traps-and-eval). Writing the traps by hand is
for a shell or a case it doesn't suit.

All three give the same for both goals:

- **Each step passes or fails as its own check**: exactly, from the exit code
  of the command, or of the commands, that make the check.
- **Each check's details and output**: their own output, with the caveats
  under each method, and findings from SARIF or GitLab Code Quality as
  annotations.

## Methods

### Wrapping a command

`checkmuxer run --name NAME -- COMMAND...` runs the command as a check of its
own. Under GitHub Actions it reports the check when the command starts and
when it ends, with its exit code and the tail of its output; elsewhere it
becomes the command, so the prefix can stay in place for local runs, as
long as checkmuxer is installed there too. Where it isn't, the prefix can be
made conditional on `GITHUB_ACTIONS`, as checkmuxer's own Taskfile does.
`run` passes its stdin to the command, and keeps the command's stdout and
stderr apart.

Without `--name`, `run` takes the check's name from `CHECKMUXER_NAME`,
else from the command's base name. A tool that says which of its tasks is
running can pass that on, so each task needn't spell its name out; the
[tool pages](tools/README.md) show how.

A prefix wraps one command, so it can't cover a pipeline or a script. Those
go to a shell as one command, `bash -c '...'` or `bash` with the script on
stdin, under one `run`:

```sh
checkmuxer run --name shellcheck -- bash -Eeuo pipefail -c 'git ls-files "*.sh" | xargs shellcheck --severity=error'
```

**Findings**: a tool that writes SARIF to stdout, as zizmor does, is run with
`--findings-format sarif`. Its findings become annotations on the lines they
name and are listed in the check run, and a finding fails the check even when
the tool exits 0. `--findings-format gitlab` does the same for GitLab Code
Quality JSON, which ty writes. A tool that writes its report to a file rather
than to stdout, as Checkstyle and PMD do, names it with `--findings-file`,
and its stdout goes to the job log as usual:

```sh
checkmuxer run --name checkstyle --findings-format sarif --code-scanning \
  --findings-file target/checkstyle-result.sarif -- mvn checkstyle:check
```

A report left from an earlier run doesn't count: the file has to be written
while the command runs, or the check fails. `--code-scanning` also uploads the
SARIF to code scanning, which needs `security-events: write`, and on a private
repository GitHub Code Security; without it, the annotations still show in the
pull request.

**Nesting**: `run` inside another `run`, such as a `validate` task wrapped in a
check that calls wrapped subtasks, reports both: the outer check covers the
whole run, and each inner one its own step. Only the leaves are usually wanted,
so only the leaves should be wrapped.

- **Benefits**: the simplest method, one prefix per command, which can be
  made conditional on `GITHUB_ACTIONS`; and the check's name can come from
  the tool.
- **Drawbacks**: one command per check, so a pipeline or a script needs a
  shell of its own, and several commands as one check need one of the other
  methods; a wrapped command that calls wrapped commands reports both.

### Bracketing commands

`checkmuxer begin NAME` and `checkmuxer end NAME EXIT_CODE` bracket any
number of commands as one check. The `end` has to run after a failing command
too. In a shell, `eval "$(checkmuxer begin --eval NAME)"` starts the check and
sets that up: it prints [traps](#traps-and-eval), redirects nothing, and the
commands pipe their output into `checkmuxer tee NAME`, which puts it in the
check run. One pipe keeps stdout and stderr in the order they were written,
and `set -o pipefail` keeps the command's own exit code. Here and below, each
check is a function of a bash script in strict mode, run in a subshell of its
own so that its traps and redirects end with it, as [Bash](tools/bash.md) runs
them:

<!-- snippet: tools/bash/code/checks.sh#bracket-eval -->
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

A tool that writes SARIF or GitLab Code Quality to stdout is piped into
[`checkmuxer findings`](cli.md#findings), from a pipe or with `--file`, and
the check takes as many documents as it is given, of either format. `--eval`
unsets `CHECKMUXER_NAME`, so give `tee` and `findings` the name:

<!-- snippet: tools/bash/code/checks.sh#bracket-findings -->
```bash
workflows() {
    eval "$(checkmuxer begin --eval workflows)"
    uv sync --group lint 2>&1 | checkmuxer tee workflows
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows
}
```
<!-- endSnippet -->

`findings` exits 1 on a finding, so the script stops there with `set -e`, and
with `pipefail` a tool that fails in the pipe fails the check too. The findings
go into the check run, not the job log. A script that goes on past them, as
with `|| status=1`, still gets a failed check.

**By hand**: the `end` runs from the tool's own way of running something at the
end, such as go-task's `defer:`, Python's `finally:` or a shell's `EXIT` trap,
with the exit code of the command that failed. A script stops at its first
failure, with `set -e`, so that failure's exit code is what the trap passes on.
[Cancelled runs](#cancelled-runs) says what each trap is for:

<!-- snippet: tools/bash/code/checks.sh#bracket-tee -->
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

**Redirected into FIFOs**: `begin --fifo NAME` instead opens a FIFO for
stdout and one for stderr, which `checkmuxer fifo NAME stdout|stderr` names,
and a collector reads them in the background. Each command redirects into
them, which keeps stdout and stderr apart and needs no pipe, so no
`pipefail`. Their order relative to each other is only kept as checkmuxer
reads them. The redirects append, with `>>`: outside GitHub Actions there is
no collector, `checkmuxer fifo` names `/dev/stdout` and `/dev/stderr`, and
`>` onto those would truncate a file the output goes to:

```sh
uv sync --group docs >>"$(checkmuxer fifo docs stdout)" 2>>"$(checkmuxer fifo docs stderr)"
```

The collector echoes the output to the job log as it reads it, through the
output `begin` was given. A tool that waits for a command's output to close
before going on waits on the collector too, so there `--job-log at-end`, or
`CHECKMUXER_JOB_LOG`, has the collector hold no pipe and `end` print the
output instead.

- **Benefits**: several commands as one check, each still a command of its
  own; works where each command runs in a shell of its own, as go-task's do,
  and from runners in other languages, such as Python. `tee` keeps stdout
  and stderr in the order they were written; the FIFOs keep them apart.
- **Drawbacks**: without `--eval`, the `end` has to run after a failure, from a
  `defer:`, a trap or a `finally:`; each command carries its pipe into `tee` or
  its redirects; `tee` needs `pipefail`, and a brace group piped into it runs in
  a subshell, so variables it sets are lost; through the FIFOs, stdout and
  stderr keep their order only as checkmuxer reads them.

### Redirecting a script

A script that is one check can point its own stdout and stderr at the FIFOs
once, for the rest of the script, rather than on each command. There is no
pipe and no subshell, so variables survive and no `pipefail` is needed.
`eval "$(checkmuxer begin --fifo --eval NAME)"` does that in one line. It sets
no shell options, so `set -e` stops the script at its first failure, whose
exit code the `end` gets:

<!-- snippet: tools/bash/code/checks.sh#redirect-eval -->
```bash
docs_eval() {
    eval "$(checkmuxer begin --fifo --eval docs-eval)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
}
```
<!-- endSnippet -->

Findings are piped into `checkmuxer findings`, as when
[bracketing](#bracketing-commands):

<!-- snippet: tools/bash/code/checks.sh#redirect-findings -->
```bash
workflows_eval() {
    eval "$(checkmuxer begin --fifo --eval workflows-eval)"
    uv sync --group lint
    zizmor --format sarif .github/workflows | checkmuxer findings --format sarif workflows-eval
}
```
<!-- endSnippet -->

In a job that reports, it prints, with paths of its own:

<!-- output: begin-fifo-eval -->

```sh
exec 3>&1 4>&2 >'/path/to/stdout' 2>'/path/to/stderr'
[ "${BASH_SUBSHELL:-0}" = 0 ] || { _checkmuxer_urg=$(trap -p URG); trap - URG; eval "$_checkmuxer_urg"; }
trap >|'/path/to/traps'
eval "$(checkmuxer eval-traps -- '/path/to/traps' docs-eval restore || echo false)"
```

`begin` can't see the shell's traps, so the shell lists them into a file, for
which a bash subshell first resets and sets again its `URG` trap, and
`eval-traps` prints the traps: with none of the script's own, those of the form
by hand, with `end` given the state directory and namespace that `begin` had,
and reporting on, whatever the script sets since. What `begin` is given as
options, such as `--namespace`, it also exports for the script's other calls.
Since `$(...)` captures `begin`'s stdout, the collector writes both streams to
the job log through `begin`'s stderr, or `$(...)` would wait for it to exit.

**By hand**: after `begin --fifo`, the script saves its streams on fds 3 and 4,
redirects them with `exec`, and puts them back in the `EXIT` trap before `end`,
with the traps that [Cancelled runs](#cancelled-runs) explains:

<!-- snippet: tools/bash/code/checks.sh#redirect-exec -->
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

- **Benefits**: the commands are written as they are, after one line of
  setup; there is no pipe and no subshell, so variables survive and no
  `pipefail` is needed; stdout and stderr stay apart.
- **Drawbacks**: it needs a real shell with fds above 2, so the tool has to
  hand the whole check to a shell, as a mise task with a multi-line `run`, a
  make recipe under `.ONESHELL:` or a shell function do; and stdout and stderr
  keep their order only as checkmuxer reads them.

## What to expect

What each command does outside GitHub Actions and in a job that reports, and
with signals where that matters. With `--no-report`, a job is as outside. In a
job that can't report, the commands keep no state and
[say why](output.md#why-a-check-isnt-reported): they do what they do outside,
but that `run` stays around its command and prints a result line, `findings`
says when there are none, and `tee` warns of a closed stdout. Everywhere,
checkmuxer's own messages go to stderr.

- **`run`**:
  - Outside: becomes the command, which has its own stdin, terminal, output,
    exit code and signals, with [few exceptions](cli.md#run).
  - In a job: the command's output goes to the job log and its tail to the check
    run, through pipes rather than to a terminal, and a
    [result line](output.md#the-result-line) follows. Signals are
    [passed on](cli.md#signals), and `run` ends as the command did.
- **`run --findings-format`**:
  - Both: not transparent, on purpose. The command's stdout is read as a
    document, whose findings take its place, and a finding makes it exit 1.
    With `--findings-file`, stdout is left alone. Signals are as for `run` in a
    job.
  - Outside: the findings go to stderr.
  - In a job: they go to the check run.
- **`begin` and `end`**:
  - Outside: do nothing and exit 0. The commands between them aren't touched.
  - In a job: open and complete the check run. The commands between them aren't
    touched, and `end` exits 0 whatever exit code it is given. `end` ignores
    `SIGTERM`.
- **`tee`**:
  - Both: copies its input, and ignores `SIGINT`, `SIGTERM`, `SIGHUP` and
    `SIGQUIT` until it ends. As with any pipe, the command piped into it has no
    terminal, and its exit code is lost without `pipefail`.
  - In a job: also keeps the output for the check run, and carries on reading
    when its stdout is closed.
- **`begin --fifo` with `fifo`**:
  - Outside: `fifo` prints `/dev/stdout` or `/dev/stderr`, so output goes where
    it did, but redirect with `>>`. Neither can be opened when it is a socket,
    as under Node.js.
  - In a job: a collector in the background, which ignores `SIGINT` and
    `SIGHUP`, reads the FIFOs and passes the output on, which can put stdout and
    stderr out of order.
- **`begin --eval`**:
  - Outside: prints nothing but what passes its options on, and `unset`s the
    [variables of one check](cli.md#variables-of-one-check), so the script's
    output, traps and signals are its own.
  - In a job: prints the [traps](#traps-and-eval) that end the check. With
    `--fifo`, all the script's output also goes to its stderr.
- **`findings`**:
  - Both: exits 1 on a finding or a document it can't read.
  - Outside: lists the findings on stderr.
  - In a job: adds them to the open check, or makes a check run of its own.
- **`finalize`**:
  - Outside: does nothing and exits 0.
  - In a job: cancels the check runs left open, writes the step summary and
    exits 0.

## Traps and `eval`

The code that `begin --eval` prints, with `--fifo` and without, keeps the traps
the script already has, in bash, busybox `sh` and dash. Outside GitHub Actions
it prints no traps.

- **`EXIT`**: the script's trap runs after `end`, with the `$?` it would have
  had, and may exit, or stop and wait for background jobs. What it prints is in
  the job log, not the check, and its failing doesn't fail the check.
- **`HUP`, `INT` and `TERM`**: the script's trap runs as it is, and the check is
  `cancelled` whatever the script then does. An ignored signal stays ignored.
- **Ending by the signal**: an `EXIT` trap that calls `exit` decides how the
  script ends. bash still dies of a signal the script doesn't trap, as without
  checkmuxer; plain `sh` exits with the trap's code. A signal that arrives while
  `end` runs reaches the script only after its `EXIT` trap, so a trap that
  exits leaves out the script's trap for it, and one with a bare `exit` can
  end the script with 0.
- **`--fifo`'s descriptors**: it takes fds 3 and 4 for itself, and closes them
  before the script's `EXIT` trap runs, so neither the script nor its traps can
  use them. A background job that the trap stops needs its output redirected
  elsewhere, or it can die of `SIGPIPE` while it cleans up.
- **A trap set after the `eval`** replaces the printed one, so the script then
  has to call `end` itself. So does a `trap - EXIT`, such as in the script's
  own `INT` trap: the check then stays open until `finalize` cancels it. Leave
  `EXIT` out of it, as in `trap - INT TERM`, and `end` runs.
- **Dying of the signal in plain `sh`**: busybox `sh` and dash run no `EXIT`
  trap when a trap resets itself and kills its own shell, as
  `trap - INT; kill -INT $$` does. The check then stays open until
  [`finalize`](cli.md#finalize) cancels it. End such a trap with `exit 130`
  instead, which runs `end`, though a script that called this one then carries
  on after a Ctrl-C.

## A report as a check of its own

A report that already exists can be a check on its own, with no `begin` or
`end`: without an open check of the name, [`findings` makes
one](cli.md#outside-a-check) and completes it at once:

<!-- snippet: tools/bash/code/checks.sh#report -->
```bash
workflows_report() {
    zizmor --format sarif .github/workflows >report.sarif
    checkmuxer findings --format sarif --file report.sarif workflows-report
}
```
<!-- endSnippet -->

## Cancelled runs

A check ended from an `EXIT` trap written by hand also traps `HUP`, `INT` and
`TERM`, with `exit 129`, `exit 130` and `exit 143`, so a cancelled run reports
as `cancelled`: without them, bash runs the `EXIT` trap with `$?` 0 when a
signal stops the script, which `end` would report as `success`, and dash and
busybox `sh` don't run it at all. mise sends `SIGTERM` to a task's process group
when another task fails, so this matters there too. A Python runner passes 130
to `end` on `KeyboardInterrupt`, and 129 and 143 on `SIGHUP` and `SIGTERM`, for
the same reason.

While `end` runs, the `EXIT` trap only notes those signals, so that a second
Ctrl-C, or the `SIGTERM` that mise sends again, doesn't exit the trap part way,
and `|| [ "$rc" -ge 129 ]` keeps `set -e` from doing so when the signal kills
`end`, while an `end` that fails after commands that passed still fails the
script.

After `end`, the `EXIT` trap resets those traps and has the shell die of the
signal, so that a script which called it stops too: bash carries on after a
Ctrl-C when what it called exits 130 rather than dies of `SIGINT`. The shell is
`$$` in a script of its own, and `$BASHPID` in a bash subshell, where `$$` is
the script around it. Plain `sh` has no `BASHPID`, so in a subshell there
`$(exec sh -c 'echo $PPID')` gives it, as the code that `begin --eval` prints
does. An exit code of 129, 130 or 143 that no signal caused, as from a command
that was itself stopped by one, ends the script by that signal too.

The code `begin --eval` prints does the same, except for a signal the script
[traps itself](#traps-and-eval).
