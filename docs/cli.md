# Command line

```console
checkmuxer [--color auto|always|never] [--version] COMMAND ...
```

`checkmuxer`, `checkmuxer github`, `checkmuxer github app`,
`checkmuxer github app key` and `checkmuxer github fake` alone show their help
and subcommands, and exit 0. Every command takes `-h` or `--help`, `--version`
and `--color`:

- **`--color auto|always|never`**: whether to colour the output, decided for
  stdout and stderr apart. With `auto`, the default, a stream gets colour when
  `NO_COLOR` is unset or empty and either `FORCE_COLOR` is neither empty nor
  `0`, `GITHUB_ACTIONS` is `true`, or the stream is a terminal. `always` and
  `never` win over the environment. [`output.md`](output.md) says what is
  coloured. Without it, `CHECKMUXER_COLOR` takes the same values.

- **`--version`**: print the version of checkmuxer, alone on a line, and exit
  0, without running the command. It is the version Go records in the binary:
  the tag, such as `v1.2.3`, for a release, `go install` of one, or a build of
  a checkout of it, and a longer form naming the commit for any other commit.
  Either ends in `+dirty` for a checkout with uncommitted changes. It is
  `(devel)` when Go recorded none.

[`integration.md`](integration.md) has how a tool's steps reach
checkmuxer, and [`tools/`](tools/README.md) how to use it with each tool.
When it reports to GitHub, the environment it reads, and how it is wired into
a workflow, is in [`reporting.md`](reporting.md).

## Variables

An option can fall back to a `CHECKMUXER_*` variable, which `--help` names:

- **Order**: the option, then the variable, then other tools' or XDG's
  variables, then the default. An option wins even when it sets the default.
- **Empty**: a variable that is empty or blank counts as unset. Space around
  its value is dropped, except for `CHECKMUXER_NAMESPACE_SEPARATOR`, which
  keeps it, as ` / ` needs.
- **Bad values**: a bad value is named with its variable, and is a usage
  error, exit 2. A bad `CHECKMUXER_COLOR` or `CHECKMUXER_JOB_LOG` is warned
  of and left out, so it never fails a job, as are `CHECKMUXER_VERBOSE` and
  `CHECKMUXER_REPORT`.
- **Conflicts**: of options that can't be given together, such as `--repo`
  and `--org`, an option silences the variables of the others. Two such
  variables without any of the options are a usage error. A false boolean
  counts as not given.

A relative path in `XDG_DATA_HOME` or `XDG_DOWNLOAD_DIR` is ignored, as the
[XDG Base Directory Specification](https://specifications.freedesktop.org/basedir-spec/latest/)
says, since it would mean another directory in each working directory, and could
put a key file in a checkout. A relative path in an option or a `CHECKMUXER_*`
variable is taken from the working directory.

## Values

A value of the wrong form is a usage error, exit 2, before anything is done:

- **boolean**: true is `1`, `true`, `yes`, `on` or `t`, and false `0`,
  `false`, `no`, `off` or `f`, in any case. As an option, the value comes after
  `=`, as in `--no-browser=off`, and the option alone means true.
- **path**: a file or directory, a relative one taken from the working
  directory. A leading `~/` isn't expanded, which is the shell's job, so
  `--report=~/x`, which bash passes as it is, needs `--report ~/x`.
- **repository**: `OWNER/NAME`, each of letters, digits, `_`, `.` and `-`.
- **host**: a server's name, with a port if it has one, as in `github.com`. No
  `https://` and no path.
- **address**: `HOST:PORT`, as in `127.0.0.1:0` or `[::1]:8080`. The port is a
  number from 0 to 65535, with 0 for a free one, and an empty host listens on
  every interface.
- **sha1**: a SHA-1 hash, 40 lower case hex digits, as a commit's full name is.
  A short commit isn't one.
- **sha256**: a SHA-256 hash as `SHA256:` and its base64, with its padding, the
  way GitHub shows a key's fingerprint.
- **namespace**, **separator**: any text without a newline or other control
  character.
- **positive int64**: a whole number from 1 to 9223372036854775807, in decimal
  digits.

## Options without a variable

Every option has a variable, which its section and `--help` name, except these,
each for its reason. So do `-h`, `--help` and the positional arguments other
than [NAME](#variables-of-one-check).

- `--version`: it asks a question of one call, rather than setting how
  checkmuxer behaves.
- `begin --fifo`, `begin --eval`: they change what `begin` prints, which the
  script around it must expect.
- `--apply`, `--force`, `--forget-key`, `--remove-credentials`, `--installed`:
  consent to a change, or a claim about GitHub, given each time.
- `--current-repo`, `--current-org`: they say to look at the working directory.
- `--fingerprint`: the key of one run. `key rotate` takes the stored key, or
  the organization's for key store `org`, and `key forget` requires it.
- `--import-key-file`: a file that is deleted once used.
- `create --key-file`, `setup --key-file`: a path for one new app, by default
  `keys/HOST/OWNER.private-key.pem` in the data directory.
- `finalize --all-namespaces`: it is what one `finalize` does, where
  [the namespace](#the-namespace) is the whole job's.
- `--fail`, `-e`, `--env`, `-C`, `--dir`, `--report-dir-name`,
  `serve --env-file`: they describe one run of the fake.

## Reporting options

checkmuxer reports only in a GitHub Actions job that has what it needs, as
[`reporting.md`](reporting.md) says. `run`, `begin`, `tee`, `fifo`, `end`,
`findings` and `finalize` take:

- **`-v`, `--verbose`, `--no-verbose`**: also say on stderr what isn't reported,
  and why, where that is expected, as outside GitHub Actions: then `run` prints
  [the result line](output.md#the-result-line), and `findings` that there are no
  findings. Without either, `CHECKMUXER_VERBOSE`, a [boolean](#values), false by
  default.
- **`--report`, `--no-report`**: with `--no-report`, don't report, and behave in
  a job as outside GitHub Actions. Without either, `CHECKMUXER_REPORT`, a
  boolean, true by default. `--report` only wins over that variable: it doesn't
  make a command report where it can't.

The last given of an option and its `--no-` form wins. To undo one, give the
other, rather than a value as in `--no-report=off`.

A bad value of either variable is warned of and left out. Given as options, both
are passed on to what `run` and `begin --eval` start, as the variables. After
`begin --eval --no-report`, the rest of the script reports nothing, its calls
for a check already open included, but for the `end` such a check runs on exit.
End a check with reporting as it was begun: an `end` that doesn't report neither
stops the collector of `begin --fifo`, which holds the job log open, nor prints
the output that `--job-log at-end` kept. After `begin --no-report` without
`--eval`, each later call for the check needs the option too: a `findings`
without it makes a check run of its own.

[What checkmuxer says when it doesn't report](output.md#why-a-check-isnt-reported)
is in `output.md`.

## The state directory

`run`, `begin`, `tee`, `fifo`, `end`, `findings` and `finalize` take
`--state-dir DIR`, a
[path](#values): the directory that keeps the job's state, described in
[`state.md`](state.md#where-state-lives). An empty one is
refused. Without it, it is
`CHECKMUXER_STATE_DIR`, then `$RUNNER_TEMP/checkmuxer` under GitHub Actions,
then `.cache/checkmuxer`.

Given as the option, it is passed on as an absolute path: `run` sets the
variable for its command, and `begin --eval` exports it in the shell
code, so checkmuxer calls there use the same directory. Beside that and
[the namespace](#the-namespace), `--eval` only exports the
[reporting options](#reporting-options) it is given and unsets
[the variables of one check](#variables-of-one-check). Any other
call, such as `end` or `finalize`, needs the option given too, and one without
it reads another journal, so check runs are silently left open, which blocks
merging where they are required.

## The namespace

A namespace keeps the checks of one matrix leg or job apart from those of
others that have the same names. `run`, `begin`, `tee`, `fifo`, `end`,
`findings` and `finalize` take:

- **`--namespace NS`**: without it, `CHECKMUXER_NAMESPACE`, and without that
  none. An empty one, `--namespace=`, wins over the variable, so there is no
  namespace. `NS` may hold the separator, for nesting, as in `linux/py3.12`.
  Spaces and `/` at its ends are dropped, whatever the separator. A bad one is a
  usage error, while a bad `CHECKMUXER_NAMESPACE` is warned of and left out, so
  it never fails a job.
- **`--namespace-separator SEP`**: without it,
  `CHECKMUXER_NAMESPACE_SEPARATOR`, and `/` when that is unset or blank. A
  blank option means `/` too. A bad
  one is a usage error, while a bad variable is warned of and `/` used.

With a namespace, every check is named in full, `NS`, the separator and NAME,
as in `linux/lint`: its check run and title, the
[result line](output.md#the-result-line), messages, the step summary and the
[code-scanning category](#run). `--name`, NAME and `CHECKMUXER_NAME` give
the part after the separator, never the namespace.

`begin`, `tee`, `fifo`, `end` and `findings` find an open check only within
their namespace, so each needs the same one; the separator doesn't matter to
this. An `end` that finds no open check of NAME while another namespace has one
says so and names `CHECKMUXER_NAMESPACE`. `finalize` handles only the check
runs of its namespace, and without one only those without, unless it has
`--all-namespaces`.

Given as options, the two are passed on as
[the state directory](#the-state-directory) is: `run` sets the variables for
its command, so a `run` nested in it joins the namespace, and
`begin --eval` exports them in its shell code, for the `end` on exit and
the script's own calls.

## Variables of one check

`CHECKMUXER_NAME`, `CHECKMUXER_FINDINGS_FORMAT`, `CHECKMUXER_FINDINGS_FILE` and
`CHECKMUXER_CODE_SCANNING` set up one check, so a task runner can say what each
task's check is called and how its findings are read without another command
line. `begin`, `tee`, `fifo` and `end` read the name too: with `CHECKMUXER_NAME`
set, their NAME may be left out, as in `checkmuxer begin --fifo` and
`checkmuxer end "$?"`, and without either it is a usage error. A NAME given
empty is one too, rather than left to the variable, so a script whose own
variable is unset doesn't act on another check. One argument to `end` is the
exit code, and one to `fifo` the stream. A single argument to `end` that isn't a
number is a usage error, so a NAME whose exit code was forgotten fails no check.
Set them per task: for a whole job, the name would give every check one name,
and the format would fail every check whose output isn't a document.

[`findings`](#findings) reads all four too: the format for its `--format`, the
file for its `--file` and code scanning for its `--code-scanning`, and the name
for its NAME.

So that a nested `run` doesn't take them for its own, `run` removes all four
from its command's environment, reporting or not, and
[`begin --eval`](#begin) prints an `unset` of those that are set.
Without `--eval`, commands between `begin` and `end` inherit them. After
`--eval`, the script has to give NAME to `tee`, `fifo` and `findings`, and
`findings` its options, or set the variables
again; the trap that `--eval` prints names the check itself.

Unlike the other variables of reporting, a bad
`CHECKMUXER_FINDINGS_FORMAT` or `CHECKMUXER_CODE_SCANNING` is a usage
error, as leaving a mistyped format out would let a check with findings pass.
An empty option, `--findings-format=`, turns a set format off. A variable that
doesn't apply to the format, a findings file without one or code scanning
without `sarif`, is ignored, while its option stays a usage error.

## run

```console
checkmuxer run [--state-dir DIR] [--namespace NS] [--namespace-separator SEP] [-v|--verbose|--no-verbose] [--report|--no-report] [--name NAME] [--findings-format sarif|gitlab [--findings-file PATH]] [--code-scanning] -- COMMAND [ARG...]
```

Runs the command as the check run NAME, and exits with the command's exit code,
and when a signal kills it, dies of the same one. The command's output goes to
the job log as it comes, and its tail, the last 200 lines and at most 60,000
bytes, or 30,000 with `--findings-format`, goes into the check run.

Where checkmuxer isn't expected to report, outside GitHub Actions or with
`--no-report`, `run` replaces itself with the command (`exec`), so signals, the
terminal, file descriptors and the exit status are the command's own, but for
what Go changes as checkmuxer starts: an ignored signal other than `SIGINT` and
`SIGHUP` is back to its default, a blocked one such as `SIGTERM` is no longer
blocked, and a closed stdin, stdout or stderr is `/dev/null`. It stays around
the command with `--verbose` or `--findings-format`, and in a job that hasn't
turned reporting off, where it has something left to do. Either way, a command
that can't be started gives exit code 126 or 127.

A command without a `#!` line is run by `/bin/sh`, as a shell runs it.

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
  workspace, gets no annotation and shows only in the check run's text.
- **Blank messages**: a finding with no message text, or only blanks, is
  annotated with "No message text.", since GitHub drops a blank annotation.
- **The list**: the check run's text lists the first 50 findings, or as many of
  them as fit in 30,000 bytes, and says how many it leaves out, so that it stays
  within GitHub's limit on the text.
- **Outside Actions**: the findings go to stderr. That there are none, it says
  only with `--verbose`.
- **A check run that can't show them**: the findings go to stderr when the
  check run can't be created or completed, or a request adding its annotations
  fails. If it can't be created or completed, a document on stdout that can't be
  read is printed to stdout as it is.

Its flags come before `--`, and a flag `run` doesn't know is a usage error:

- **`--state-dir DIR`**: [the state directory](#the-state-directory).
- **`--namespace NS`**, **`--namespace-separator SEP`**: [the
  namespace](#the-namespace).
- **`-v`, `--verbose`, `--no-verbose`**, **`--report`, `--no-report`**:
  [reporting options](#reporting-options).
- **`-n`, `--name NAME`**: the check run's name. Without it,
  `CHECKMUXER_NAME`, then the command's base name. An empty one,
  `--name=`, wins over the variable too, so it names the check after the
  command.
- **`--findings-format sarif|gitlab`**: read stdout as a SARIF or GitLab Code
  Quality document, as described above. Without it,
  `CHECKMUXER_FINDINGS_FORMAT`, and by default no findings are read.
- **`--findings-file PATH`**: with `--findings-format`, the document is the
  file PATH the command writes, relative to the directory `run` runs in, read
  once the command exits. The command's stdout then goes to the job log as
  without `--findings-format`. A file that is missing, or older than the
  command, as one left from an earlier run is, counts as no document, and is
  left in place. Without it, `CHECKMUXER_FINDINGS_FILE`, and by default the
  document is stdout.
- **`--code-scanning`**: needs `--findings-format sarif`, and also uploads the
  SARIF to code scanning, with NAME and `/` as the category of each run that has
  none. In a [namespace](#the-namespace), that is the full name, and a run's own
  category gets the namespace and `/` in front of it, whatever the separator,
  since GitHub takes the category to end at the last `/`. Without it,
  `CHECKMUXER_CODE_SCANNING`, a [boolean](#values), false by default.

### Signals

Where `run` [becomes its command](#run), signals are the command's own. The rest
of this section is on a `run` that stays.

The command gets each signal meant for it, and `run` doesn't end before it
does. `run` passes on `SIGHUP`, `SIGINT`, `SIGQUIT`, `SIGTERM`, `SIGUSR1`,
`SIGUSR2`, `SIGALRM` and `SIGWINCH`, and no others.

- **Ctrl-C**: a terminal sends it to its whole foreground process group, so the
  command has it already. When `run` is in the foreground of its controlling
  terminal, and the command in its process group, it keeps the first `SIGINT`,
  and the first `SIGQUIT`, and passes on those sent again, so one sent to
  `run` alone gets through only the second time, and a Ctrl-C pressed again
  arrives twice. It doesn't pass `SIGWINCH` on there.
- **Sent to the whole process group**, a signal arrives twice, once from `run`,
  which can't tell it from one sent to it alone, unless `run` takes it to be the
  terminal's, as above.
- **`SIGKILL`** can't be passed on: the command carries on without `run`.
- **Ignored**: a `SIGINT` or `SIGHUP` that is ignored when `run` starts, as
  under `nohup` or in a script's background job, stays ignored, by `run` and by
  the command. Any other ignored signal is back to its default in the command.

When a signal kills the command, `run` finishes reporting and then dies of the
same signal, so a shell sees 128+N and a script stops at a Ctrl-C. For
`SIGQUIT` it exits 128+N instead where `/bin/sh` is bash, which ignores it, and
for other signals where there is no `/bin/sh`. A check run interrupted by
`SIGHUP`, `SIGINT` or `SIGTERM`, or whose command one of them kills, completes
as `cancelled`. In a job, or with `--verbose`, `run` then prints
[the result line](output.md#the-result-line).

A `SIGHUP`, `SIGINT` or `SIGTERM` that arrives after the command has ended,
while `run` reports it, leaves the check's conclusion to the command, and ends
`run` once it has reported, so a script around `run` stops. A `SIGINT` after
that one ends `run` at once. A `SIGTERM` or `SIGHUP` that is sent again doesn't,
as mise sends `SIGTERM` again each time another task fails.

One that arrives as the command ends counts as sent while it ran: the check
completes as cancelled, and `run` exits as the command did, with 0 where it
exited 0.

**On macOS**, a signal sent to a process group reaches its processes one after
another, so `run` waits 50 ms after the command ends for one still on its way,
and counts it as sent while the command ran. One that takes longer, as on a
loaded Mac, counts as arriving after the command has ended. It then ends `run`
once it has reported, even where the command handled it and exited 0, so the
caller sees a failure although the check is a success.

## begin

```console
checkmuxer begin [--state-dir DIR] [--namespace NS] [--namespace-separator SEP] [-v|--verbose|--no-verbose] [--report|--no-report] [--fifo [--job-log live|at-end]] [--eval] [NAME]
```

Opens the check run NAME, which [`end`](#end) completes, so one check covers
every command run between them. Their output reaches the check run through
[`tee`](#tee), or through the FIFOs that `--fifo` opens.

- **`--state-dir DIR`**: [the state directory](#the-state-directory).

- **`--namespace NS`**, **`--namespace-separator SEP`**: [the
  namespace](#the-namespace).

- **`-v`, `--verbose`, `--no-verbose`**, **`--report`, `--no-report`**:
  [reporting options](#reporting-options).

- **`--fifo`**: opens a FIFO each for stdout and stderr, read by a collector
  in the background. [`fifo`](#fifo) prints their paths, for commands to
  redirect into.

- **`--eval`**: prints shell code, for a script to `eval`, that runs `end` on
  exit, and with `--fifo` first redirects the rest of the script into the FIFOs.
  Without `--fifo` it redirects nothing, and the commands pipe their output into
  [`tee`](#tee). Outside GitHub Actions it prints no traps. The script's own
  traps are kept, in bash, busybox `sh` and dash, as
  [Traps and `eval`](integration.md#traps-and-eval) says: its `EXIT` trap runs
  after `end`, with the `$?` it would have had, and its `HUP`, `INT` and `TERM`
  traps run as they are, with the check `cancelled`. It also unsets the
  [variables of one check](#variables-of-one-check) that are set, also without
  reporting. A `begin --eval` that is refused, such as one without a NAME from
  either place, prints `false`, so a `set -e` script stops rather than going on
  with no check.

  A second `begin --eval`, with `--fifo` or without, in a shell whose first
  check is still open is refused, whatever its name: the two would share the
  shell's one `EXIT` trap, and their redirects would nest. It prints `false`,
  annotates the job with an error that says how to end the open check, and exits
  1, so without `set -e` the script carries on in the first check. A subshell, a
  child script and another terminal are shells of their own, and may begin a
  check, as may the same shell once its check has ended. In a check that other
  shells share, the shell has to run that `end` itself rather than through a
  wrapper such as `timeout`, a subshell or a pipeline, and while a `begin`
  without `--eval` has no `end` yet, an `end` pairs with that one first, so the
  error gives no command then. The refusal leaves the
  [variables of one check](#variables-of-one-check) set, for the check that
  carries on. A script that the shell `exec`s keeps its process, so it is
  refused too, although the open check's trap went with the old script. A
  `begin` with another `--state-dir` than the open check's doesn't see it, and
  isn't refused. Nor is one in a `$(...)` with a pipeline.

- **`--job-log live|at-end`**: with `--fifo`, when the output reaches the job
  log. With `live`, the default, the collector echoes it to the job log as it
  reads, and with `at-end` `end` prints it instead, for a tool that waits for a
  command's output to close, as [mise](tools/mise.md) does between the entries
  of a `run` list, and for a check that parallel tasks share.

## end

```console
checkmuxer end [--state-dir DIR] [--namespace NS] [--namespace-separator SEP] [-v|--verbose|--no-verbose] [--report|--no-report] [NAME] EXIT_CODE
```

Completes the check run NAME, which [`begin`](#begin) opened, with the
conclusion that EXIT_CODE, the exit code of the commands since `begin`, gives,
and [`findings`](#in-an-open-check) added to it can fail it.
The check run completes once every `begin NAME` has its `end`. `end` prints
[the result line](output.md#the-result-line) when it completes the check run.
It ignores `SIGTERM`, which a runner can send again while a script's `EXIT` trap
runs `end`, as mise does each time another task fails. `SIGINT`, `SIGHUP` and
`SIGKILL` still stop it.

- **`--state-dir DIR`**: [the state directory](#the-state-directory).
- **`--namespace NS`**, **`--namespace-separator SEP`**: [the
  namespace](#the-namespace).
- **`-v`, `--verbose`, `--no-verbose`**, **`--report`, `--no-report`**:
  [reporting options](#reporting-options).

## tee

```console
checkmuxer tee [--state-dir DIR] [--namespace NS] [--namespace-separator SEP] [-v|--verbose|--no-verbose] [--report|--no-report] [NAME]
```

Copies its stdin to the job log and to the log of the open check run NAME,
whose tail [`end`](#end) sends. Commands pipe into it with `2>&1 |`, which
keeps the exact order of their output. Without a NAME from either place it
still copies piped input to stdout before the usage error, so none is lost,
and reads nothing from a terminal.

`tee` ignores `SIGINT`, `SIGTERM`, `SIGHUP` and `SIGQUIT`, and ends when its
input does, so what the command piped into it prints while it stops is kept.
Where checkmuxer isn't expected to report, it says nothing about a stdout that
is closed early, as `tee` doesn't. At
a terminal with nothing piped in, end it with Ctrl-D.

- **`--state-dir DIR`**: [the state directory](#the-state-directory).
- **`--namespace NS`**, **`--namespace-separator SEP`**: [the
  namespace](#the-namespace).
- **`-v`, `--verbose`, `--no-verbose`**, **`--report`, `--no-report`**:
  [reporting options](#reporting-options).

## fifo

```console
checkmuxer fifo [--state-dir DIR] [--namespace NS] [--namespace-separator SEP] [-v|--verbose|--no-verbose] [--report|--no-report] [NAME] stdout|stderr
```

Prints the path of the FIFO for stdout or stderr of the check run NAME, which
[`begin --fifo`](#begin) opened, for commands to redirect into.

- **`--state-dir DIR`**: [the state directory](#the-state-directory).
- **`--namespace NS`**, **`--namespace-separator SEP`**: [the
  namespace](#the-namespace).
- **`-v`, `--verbose`, `--no-verbose`**, **`--report`, `--no-report`**:
  [reporting options](#reporting-options).

## findings

```console
checkmuxer findings [--state-dir DIR] [--namespace NS] [--namespace-separator SEP] [-v|--verbose|--no-verbose] [--report|--no-report] --format sarif|gitlab [--file PATH] [--code-scanning] [NAME]
```

Reads one SARIF or GitLab Code Quality document, from stdin or a file, and
reports its findings. They are read as [`run --findings-format`](#run) reads
them: the same levels and severities, the same files, and a document over 64 MiB
counts as not one.

- **`--state-dir DIR`**: [the state directory](#the-state-directory).
- **`--namespace NS`**, **`--namespace-separator SEP`**: [the
  namespace](#the-namespace).
- **`-v`, `--verbose`, `--no-verbose`**, **`--report`, `--no-report`**:
  [reporting options](#reporting-options).
- **`--format sarif|gitlab`**: what the document is. Without it,
  `CHECKMUXER_FINDINGS_FORMAT`, and it has no default, so without either it
  is a usage error.
- **`--file PATH`**: the document is in the file PATH, relative to the working
  directory. Without it, `CHECKMUXER_FINDINGS_FILE`, and by default stdin,
  which an empty `--file=` also gives. A file the variable names wins over a
  document piped in. Without a file, a stdin that is a terminal is a usage
  error.
- **`--code-scanning`**: needs `--format sarif`, and also uploads the SARIF to
  code scanning. Without it, `CHECKMUXER_CODE_SCANNING`, a
  [boolean](#values), false by default.

NAME is that of [`tee`](#tee), or `CHECKMUXER_NAME`, and a usage error
without either.

`findings` exits 1 with any finding, or when the document is empty, missing,
over 64 MiB or not of the format, and 0 with none. It exits 2 for a usage error,
before anything is read. So a script with `set -e`, a go-task task or a make
recipe fails at that command, and [`end`](#end) gets its exit code. In a pipe
without `pipefail`, its exit code is the pipe's; a tool that fails before it
writes its document still fails the check, as the document is empty.

### In an open check

When NAME is open, from a [`begin`](#begin) in the same scope, `findings` adds
the document to that check, which the last [`end`](#end) sends. It is the same
after `begin`, `begin --fifo` and `begin --fifo --eval`, as the document comes
from `findings`' own stdin or file, never through the check's FIFOs. So a
document goes neither to the job log nor into the check's output, while what
`findings` prints goes where the script's stderr goes, which with
`--fifo --eval` is part of the check's output. It prints a line with its count
of findings, or why the document can't be read.

A check can be given several documents, of either format, one with each
`findings`, also at the same time. A document's relative paths are taken from
the directory `findings` ran in, and a `--file` older than the check's opening
`begin` counts as not written. `findings` neither opens nor ends the check, so
it needs no `end` of its own, and one that a signal stops adds nothing: its
exit code fails or cancels the check as any command's does. While a `begin` in
parallel is still creating the check run, `findings` waits a few seconds for
it. `--code-scanning` uploads the document at once, under the check's name as
its category unless it has one; GitHub keeps one upload for a tool and
category, so two documents from one tool in one check need categories of their
own.

The check run then holds:

- **Conclusion**: from the exit codes first: `failure` when one is neither 0
  nor a signal's, else `cancelled` when one is a signal's. With all of them 0,
  as when a script goes on past `findings`' exit code, `failure` when a
  document has a finding or can't be read, else `success`. The
  [result line](output.md#the-result-line) then gives the number of findings in
  place of the exit code, or `unreadable findings` when there are none to count.
  Output alone never fails a check.
- **Summary**: the exit code and time, the count of findings over all
  documents, and each document that couldn't be read, with why, the first 20
  by name and the rest counted. With no findings and such a document, there is
  no count.
- **Text**: the first 50 findings, the tail of the first document that couldn't
  be read, and the tail of the output, at most 30,000 bytes of it. The list and
  that document share another 30,000 bytes, the document getting at least half
  when both need more, and the list says how many findings it leaves out.
- **Annotations**: from every document that could be read, at most 1,000 in
  all.

A check that [`finalize`](#finalize) cancels shows its output alone.

### Outside a check

When NAME isn't open, `findings` makes a check run of its own, NAME, and
completes it at once: `failure` with any finding or a document that can't be
read, else `success`. Its summary, text, annotations and upload are those of
`run`, without an exit code or output. It prints
[the result line](output.md#the-result-line), and
[`finalize`](#finalize)'s step summary lists it. Two such calls with one name
make two check runs, as two `run`s do, and GitHub goes by the latest; several
documents as one check need [`begin`](#begin) and `end` around them. After
`end`, NAME is no longer open. There is no `begin` to compare a `--file` with,
so a report left from an earlier run is taken as it is. In a command that `run`
wraps, `run`'s check isn't one that is open, so `findings` makes another there;
`run --findings-format` is how to give that check its findings.

So a `findings` without its `begin`, or with NAME misspelt, makes a check run of
its own. Where NAME is a required check, a `begin` that was left out so lets it
pass on the findings alone, and a `findings` after `end` replaces that check's
result.

It makes no check run, warning and listing the findings on stderr instead, when
one of its own could pass under the name of a check that hasn't:

- A check of NAME ended while `findings` read its document, or its `end`
  couldn't complete it, as when GitHub refused the update or it couldn't get a
  token: that one holds for the rest of the job, until a `begin` joins a check
  still open. An `end` without reporting records nothing.
- NAME is open in another scope, as when a tool puts the commands in sessions of
  their own; the warning names `CHECKMUXER_SCOPE`, as [`end`](#end)'s does.
- A `begin` of NAME in this job couldn't report, as when the app's token
  couldn't be had, or was [refused](#begin) while a check of another name was
  open in the shell. This holds for NAME in every scope for the rest of the
  job, even after a later `begin` and `end` of it that worked.

With no check run made, `--code-scanning` uploads nothing, unless the upload
was already done when the check ended.

Where the findings can't reach the check run, as when it couldn't be created, it
says so, lists them on stderr, and exits by them all the same.

Without reporting, as outside Actions, it keeps no state and reports nothing: it
lists the findings on stderr, and prints a document that can't be read to stdout
when it came from stdin. That there are no findings, it says only in a job that
hasn't turned reporting off, or with `--verbose`.

## finalize

```console
checkmuxer finalize [--state-dir DIR] [--namespace NS] [--namespace-separator SEP] [-v|--verbose|--no-verbose] [--report|--no-report] [--all-namespaces]
```

Runs at the end of the job, under `if: always()`. Marks each check run this job
started and didn't complete as `cancelled`, printing
[the result line](output.md#the-result-line) for each, and writes a summary of
all of them to `GITHUB_STEP_SUMMARY`. A later `finalize` summarises only the
checks started since, so matrix legs that share
[a state directory](state.md#where-state-lives) one after another each get
their own.

It does this for one [namespace](#the-namespace), or for the checks without
one. Without a namespace, it warns of each namespace that has a check run open
which no `finalize` of that namespace has run since, and leaves it as it is.

- **`--state-dir DIR`**: [the state directory](#the-state-directory).
- **`--namespace NS`**, **`--namespace-separator SEP`**: [the
  namespace](#the-namespace).
- **`-v`, `--verbose`, `--no-verbose`**, **`--report`, `--no-report`**:
  [reporting options](#reporting-options).
- **`--all-namespaces`**: finalizes the checks without a namespace, then those
  of each namespace of the job. It is a usage error with `--namespace`, and
  silences `CHECKMUXER_NAMESPACE`.

## github app

The `github app` commands register a GitHub App for checkmuxer, install it on
repositories, and look after its keys, as
[`github-app.md`](github-app.md) explains. They run outside CI, call GitHub
with `gh`'s login, and share these rules:

- They change nothing unless given `--apply`: without it they say what they
  would do, and with it they echo each change to GitHub as it is made,
  prefixed `$`, as the `gh api` command that makes it. A key goes to GitHub
  encrypted with the holder's public key, shown as
  `encrypted_value=<private key SHA256:..., encrypted>`, never by value or
  path. A value not
  known until the real run, such as the app's id, its name's random suffix or
  a new key's fingerprint, shows as a placeholder, as in `<app-id>`,
  `checkmuxer-<random>` and `<new-key-fingerprint>`.
- Keys are named by their `SHA256:` fingerprint, as the app's settings page
  shows it.
- A step that GitHub has no API for opens the browser on the page that does
  it, or prints the URL with `--no-browser`, and says what to do there on a
  line that starts `Required user action:`. A change on this computer is
  echoed as it is made, as in `deleting the key file ...`.
- A command it suggests acts on the same host and App record as the command that
  printed it, from whichever directory it runs. It starts the way checkmuxer was
  run: `checkmuxer` from `PATH`, or a path such as `./checkmuxer` as an absolute
  path. For a binary that `go run` built from a downloaded or vendored module,
  as `go run github.com/aucampia/checkmuxer@v1.2.3` does, it starts `go run`
  with that package and the version that ran, also where a query such as
  `@latest` or `@main` picked it. Built from a checkout, or from a module that a
  `go.mod` replaces, it starts `go run .`, which still runs only from the
  checkout, since `go -C` would run checkmuxer in another working directory than
  the caller's. It ends with `--hostname HOST`, wherever the host came from, and
  with `--data-dir DIR`, the data directory as an absolute path, unless that is
  the default, `~/.local/share/checkmuxer` under an absolute `HOME` that isn't,
  nor goes through, a symlink, and has no `..`, and neither
  `CHECKMUXER_DATA_DIR` nor an absolute `XDG_DATA_HOME` is set. A `gh` command
  it suggests names the host with `--hostname HOST` too. It also carries, as
  options, the target, owner, app, key store and key source it relies on,
  whenever their variables are set, so it does the same whatever they say: a
  personal app's owner is then `--owner` with your own login.
- When a command stops part way, it lists what it did and what it didn't. It
  stops before changing anything when it isn't sure it can finish. It says
  "Stopped before changing anything" only when no change went through.
- `install`, `uninstall` and `key rotate` read and check what they decide
  from before their first change, and then change things in one order: a
  holder gets a key before anything loses one, a secret before its
  fingerprint, and the organization's credentials before a repository's own
  are deleted. The App record is saved before a key file it took the key from
  is deleted. One that finds nothing to change ends as one that changed
  everything does: it saves the record, with the holders, and gives the same
  warnings.
- After any failure, each holder's `CHECKMUXER_APP_KEY_FINGERPRINT` names the
  key in its `CHECKMUXER_APP_PRIVATE_KEY`, or the output names the holder and
  the fingerprint to set; each key that a holder or the key store had still
  has one, or is in a file the output names; and running the command the
  output says to run, or the same command, without the failure, exits 0 and
  leaves the same state as a run that never failed.
- It exits 0 when done, 1 when it refuses or fails, and 2 for wrong flags.
- After a command exits 0, each repository it gave the app sees all four of
  `CHECKMUXER_APP_ID`, `CHECKMUXER_APP_CLIENT_ID`, `CHECKMUXER_APP_SLUG` and
  `CHECKMUXER_APP_KEY_FINGERPRINT`, and `CHECKMUXER_APP_PRIVATE_KEY`, each its
  own when it has one and otherwise the organization's, all naming the app,
  with the fingerprint naming the key in the secret it sees. With `--apply`,
  the [App record](#the-app-record) then holds the app it acted on, wherever
  it found it, but after `delete`.
- A holder whose id or client id variable names another app is never counted
  as a holder, listed, recorded or changed.
- Whichever way it gets a key or an app's identity, from a flag, a file, a
  download, a variable or the App record, it refuses one that belongs to
  another app or another owner. A stored key it can't check, or that fails the
  check, is left unused where it would only save browser steps, with a
  warning.
- "Couldn't tell" is never "no": a holder or key it can't read, or that GitHub
  refuses, counts as present. It is never called orphaned or deleted on that
  account, and the output names it and why it couldn't be read. GitHub answers
  404 both for a repository that is gone and for a private one the token can't
  see, so a holder the App record names that the owner's listing leaves out and
  that answers 404 counts as gone only when `gh`'s token sees every repository
  of the owner: a classic token with the `repo` scope, of the user who owns
  them or of an owner of the organization. So to have a deleted one dropped,
  run the command again with such a token.
- It adds a repository to, or removes one from, the repositories an
  organization's secret or variable is selected for one at a time, so one a
  listing leaves out stays selected. It sets the whole list only with a
  secret's value or visibility: `install --org`, making the secret visible to
  every repository, adds them to those selected, and `key rotate` sends back
  those selected, since GitHub would otherwise empty the selection.
- It never writes a key, secret, variable or file over one there already
  that the [App record](#the-app-record) doesn't say is the app's: it
  refuses, naming what it found and how to take it over or remove it, such
  as `--force` where a command takes one. Replacing the stored key
  names the fingerprint it replaces. A downloaded key always ends up in the
  keys directory, mode `0600`, under a name no other file there has.
- A rate limit stops it at once, without retrying. The call that hits one,
  with `gh`'s token or signed as the app, is the last made to GitHub, and no
  change goes through after it, on GitHub or on this computer, but for writing
  a key that would otherwise be lost to a file, which it names, and saving the
  [App record](#the-app-record) with what the changes that went through made
  it hold, such as an app GitHub registered and its key, never with anything a
  read decided. So `create` and `setup` record an app they registered, and
  running them again doesn't register a second. It exits 1 with the rate
  limit's message, which names the call that hit it and, when GitHub says,
  when it resets, and lists what was done and what wasn't, whatever the step
  that hit it would have made of the error. The one call that waits out a rate
  limit of up to a minute is the one that gets a newly registered app's id and
  key, since its code works only once; on a longer one, the command says
  GitHub may have registered the app, and where to delete it.
- Ctrl-C, `SIGTERM` and closing the terminal, which sends `SIGHUP`, interrupt
  it rather than kill it, so it can still keep a new app's key. A `SIGINT` or
  `SIGHUP` that is ignored, as under `nohup` or in a script's background job,
  stays ignored. An interrupt during the call that gets a newly registered
  app's id and key doesn't stop that call: the command says it is waiting for
  the key, and goes on to keep it as after any interrupt that comes once the
  app is registered. A second interrupt, half a second or more after the first,
  aborts the call, and the command says the same as on a longer rate limit.
  Closing the terminal never aborts it, however often `SIGHUP` comes, nor
  counts as the first interrupt of two.
- An interrupt can't stop a wait for the system keyring, such as on its unlock
  prompt, or for `gh auth token`. The command says it is still waiting, and a
  second interrupt, counted the same way, stops the wait: the command then goes
  on as when the step fails, so a new key that isn't in the keyring yet is
  written to a file, and it exits 1, listing what was done and what wasn't.
  `gh` is left running, and the keyring may still do what was asked of it. A
  second interrupt that comes before such a step counts too: the step isn't
  started.

Every `github app` command takes these, beside `--color`:

- **`--hostname HOST`**: the GitHub server, a [host](#values), for every call to
  GitHub and for `gh`. Without it, the host is `CHECKMUXER_APP_HOSTNAME`, then
  `GH_HOST`, then the host of the
  working directory's repository with `--current-repo` or `--current-org`, then
  `gh`'s host: `github.com`, unless gh is logged in to one other host alone.
  When `GITHUB_SERVER_URL` names another host, it stops, naming both, and when
  gh isn't logged in to the host, it stops, printing
  `gh auth login --hostname HOST`. The API is at `GITHUB_API_URL` when set,
  `https://api.github.com` for `github.com`, `https://api.HOST` for `*.ghe.com`,
  and `https://HOST/api/v3` otherwise. Calls that aren't signed as the app are
  made with `gh`'s token for the host, as `gh auth token --hostname HOST` gives
  it, `GH_TOKEN` and `GH_ENTERPRISE_TOKEN` included. `gh` runs with `GH_HOST`
  set to it, and the changes are echoed as `GH_HOST=HOST gh api ...` when it
  isn't `github.com`.
- **`--data-dir DIR`**: the data directory, which holds the
  [App record](#the-app-record) and the key files. Without it, it is
  `CHECKMUXER_DATA_DIR`, then `$XDG_DATA_HOME/checkmuxer`, then
  `~/.local/share/checkmuxer`. A relative path is taken from the working
  directory, and shown as an absolute one. An empty one is refused, and so
  is one through a link of `/proc` that names a process's own directory,
  such as `/proc/self/cwd`.
- **`-v`, `--verbose`**: also shows, on stderr, the `gh` commands and calls
  that only read, with their output, a call as `GET /PATH: STATUS`; never a
  token, so a call signed as the app, or as an installation, is shown
  without its answer.

Commands that change something also take:

- **`--apply`**: does it, rather than only saying what it would do.
- **`--no-browser`**: prints the URLs to open, without opening a browser.
  Otherwise the browser is `BROWSER`, split into words as a shell does with
  the URL added last, as gh does, or the system's. When it can't be opened,
  the command warns and goes on with the URL printed.

Commands that take a repository take one of:

- **`--repo OWNER/NAME`**: the repository.
- **`--current-repo`**: the working directory's repository, as
  `gh repo view` finds it, so `GH_REPO` and `gh repo set-default` apply, and
  printed. With several remotes on the host and neither of those, it stops,
  naming the remotes, rather than take the one gh would pick.
- **`--org ORG`**, **`--current-org`**: the organization, or the owner of the
  working directory's repository, as a whole, for `install` and `uninstall`.
  Refused for a personal account, which has no account-wide secrets.

A repository it can't set up stops it before anything changes: one that
doesn't exist or gh's user can't see, an archived one, or one gh's user isn't
an admin of. Calls to an organization's secrets and variables need
`admin:org` on gh's token; without it, a command stops, printing
`gh auth refresh --hostname HOST -s admin:org`.

### Key stores

Where an app's key is kept, picked with `--key-store` and recorded in the
[App record](#the-app-record) as `key_store`:

- **`none`**: no key is kept. Each repository gets a key of its own,
  generated in the browser for its install. `setup` only.
- **`org`**: the organization's Actions secret `CHECKMUXER_APP_PRIVATE_KEY`,
  with the app's variables beside it, set by `create` visible to no
  repository yet. An install only makes them visible to the repository, so
  the key never touches the disk. Organizations only.
- **`file`**: a file, mode `0600`, by default
  `keys/HOST/OWNER.private-key.pem` in the data directory, or at
  `--key-file`.
- **`keyring`**: the system keyring, as service `checkmuxer` and account
  `HOST/OWNER`: the Secret Service on Linux, the macOS Keychain, or the
  Windows Credential Manager.

With `file` or `keyring` the key is at hand to sign calls as the app, so
`install` can poll for the installation and `uninstall` can uninstall by API;
with `none` or `org`, those are browser steps, and `install` waits for Enter.

On an organization on GitHub Free, organization secrets and variables reach
public repositories only, so `create` and `setup` default to `keyring` there
and warn when given `org`, and `install --key-source org` refuses a private
repository there.

### The app's variables and secret

A repository, or an organization, given the app's credentials holds:

- **`CHECKMUXER_APP_ID`**, **`CHECKMUXER_APP_CLIENT_ID`**,
  **`CHECKMUXER_APP_SLUG`**: the app's numeric id, client id and slug, so the
  app can be found without an App record, and other tools can take the id.
- **`CHECKMUXER_APP_KEY_FINGERPRINT`**: the fingerprint of the key in the
  secret, so what holds a key can be read from GitHub without the key.
- **`CHECKMUXER_APP_PRIVATE_KEY`**, a secret: the key.

A repository's own secret and variables win over the organization's.

### The App record

`apps.yaml` in the data directory, mode `0600`, written through a
temporary file and under a lock, `apps.yaml.lock`, so two commands don't
write it at once; the second says it is waiting, and Ctrl-C stops the wait.
With `--apply`, `create` and `setup` take the lock before checking that no app
is recorded and hold it through the browser flow, so another command that
writes the record waits until they are done. It lists the apps, one per
owner and server, each with `server_url`, `owner`, `owner_type`, `id`, `slug`,
`client_id`, `key_store`, `key_file` for store `file`, `unfinished`, the store
`create` was putting the key in when it stopped, and `keys`: each key's
`fingerprint`, `stored` when it is the one in the key store, `orphaned` when
nothing holds it and it isn't known to be deleted on GitHub, and `holders`,
the repositories or organization given it. The holders are a cache: the
commands read the fingerprint variables on GitHub, which win. A command that a
rate limit stops records nothing it read, so the record can be out of date
until the next command that reads the holders puts it right.

An app found on GitHub that isn't in the record is added to it, with store
`org` when the organization has the app's secret and `none` otherwise, and the
command says so.

## github app create

```console
checkmuxer github app create [--owner ORG] [--name NAME]
  [--key-store org|file|keyring | --key-file PATH] [--no-browser] [--apply]
  [--hostname HOST] [--data-dir DIR] [-v]
```

Registers a GitHub App through GitHub's manifest flow, for the user or for
`--owner`, where your own login means the user. It listens on a free port of
`127.0.0.1` and opens the browser on a local page that posts the manifest to
GitHub: a private app with no webhook and with `checks: write`,
`security_events: write` and `metadata: read`. When GitHub sends the browser
back with a code and the `state` it was given, it swaps the code for the app's
credentials, puts the key in its [store](#key-stores), records the app in the
[App record](#the-app-record), and prints the `install` commands to run next,
one a line: with `--repo=` and `--current-repo`, and for an organization's app
`--org=` and `--current-org`. Without `--apply` it prints the manifest, the
owner, the store, and what it would set there.

It stops before registering anything when the owner has an app in the record
already, naming the `delete` command, when the App record can't be written, when
`--owner` is a personal account, when the store can't take the key (`org` for a
personal account, without `admin:org`, or when the organization holds an app's
secret or variables already, naming `install --org`, `keyring` without a working
keyring or with a key for the owner there already, or a `--key-file` that is
there already, since a key file is never written over), and it ignores a return
from GitHub with another `state`. It checks the store again as it puts the key
there, since the browser flow gives something else time to fill it. When storing
the key fails, or the command is interrupted, after the app is registered, it
writes the key to the default `file` path, or that path with `.1` and on added
when it is taken, records the app with store `file` and as `unfinished`, names
the `create` command that finishes the job, or `setup`'s, and exits 1, so the
key is never lost. With store `file` or `keyring`, an interrupt isn't a failure:
the key is written there as usual, the app is recorded as finished, and `setup`
stops before installing it. A second interrupt that stops a wait for the keyring
is a failure to store the key. Run again for an owner whose app is `unfinished`,
`create` registers nothing: it puts the key from that file in the store, which
defaults to the one it was going to, as it would a new app's key, writing over
the variables that name the app, and the organization's secret when the record
names the organization as holding the app's key, or takes the key file there,
when only its owner can read it, or the keyring entry, already when it holds the
app's key, or the organization's secret and variables, as visible as they are,
when it holds them all, whichever store the app was unfinished in, records the
app with the store, and deletes the file.

- **`--owner ORG`**: registers the app for the organization ORG rather than
  for the user. Your own login means a personal app, so one value works for
  every command.
- **`--name NAME`**: the app's name, unique on GitHub. Defaults to
  `checkmuxer-ORG`, or to `checkmuxer-` and a random suffix.
- **`--key-store org|file|keyring`**: where the key goes. Defaults to `org`
  for an organization on a paid plan, and `keyring` otherwise.
- **`--key-file PATH`**: store `file`, at PATH.

## github app install

```console
checkmuxer github app install (--repo OWNER/NAME | --current-repo | --org ORG | --current-org)
  [--key-source auto|repo|org|record|new | --import-key-file PATH] [--force]
  [--client-id ID | --id ID] [--installed] [--no-browser] [--apply]
  [--download-dir DIR] [--hostname HOST] [--data-dir DIR] [-v]
```

Installs the owner's app on a repository and gives the repository its
credentials:

1. Finds the app of the repository's owner: from `--client-id` or
   `--id`, checked by signing `GET /app` with the key; the App record;
   the organization's or repository's variables; or the one `checkmuxer*` app
   among the organization's installations. When these disagree, it stops,
   listing each with where it came from. With none, it stops, printing the
   `create` command.
2. Picks the key, as `--key-source` says. A key from `--import-key-file` or
   `new` is checked by signing `GET /app` with it, and refused when it isn't the
   app's. It stops when the repository holds a secret of its own that this would
   write over or shadow, naming its fingerprint, unless given `--force`.
3. Opens the app's install page, with the owner, "Only select repositories" and
   the repository picked, unless the app is installed on the repository already,
   and waits: by polling as the app, every 5 seconds, when the key is at hand,
   otherwise for Enter. Without a key and without a terminal, it stops, printing
   the install URL and naming `--installed`. It warns when the app was installed
   on all the owner's repositories. With `--installed` and no key at hand, it
   takes the app to be installed, and neither opens the page nor waits,
   unless the organization's installations don't have the app.
4. Sets the repository's [variables and secret](#the-apps-variables-and-secret),
   or, with the organization's secret, makes the organization's visible to the
   repository. A fingerprint variable that names another key than the one
   going in is deleted before the secret is set.
5. Records the repository as a holder of the key, then deletes a key from
   `--import-key-file` or `new` from disk, since only the secret is to hold it,
   unless it is the store's own file.

A repository that holds the app's credentials already, with the app installed,
is set up already: it says so, changes nothing on GitHub, and records the
repository as a holder.

When setting the fingerprint variable, or one of an organization's variables,
fails after the secret was set, the App record keeps that the repository, or
organization, holds the key. A run again takes a secret with no fingerprint
beside it, which the record says holds that key, as its own: it writes over
it without `--force`, and with `auto` it takes the key from the record when
that is the stored one. A repository also needs the variables naming the app
for this. For an organization's secret that the record says holds another
key, `auto` stops and asks for `--import-key-file`.

With `--key-source new`, a failure after the key is downloaded prints the
command that finishes with it, with `--import-key-file`, since running the same
command again would ask for another key; a key that GitHub refuses, or that
isn't the app's, gets none.

`--force` isn't needed for a key the repository holds already, by
fingerprint. With the organization's secret, a secret or variable visible to
all repositories, or to private ones for a private repository, is left as it
is; one visible to private repositories only stops it for a public
repository, since it can't be widened for one repository.

With `--org` or `--current-org` it installs the app on all the organization's
repositories, and makes the organization's variables visible to all of them.
The organization's secret is set from the key at hand, visible to all of them,
or, when it is there already and its value isn't at hand, made visible to each
repository there is now, with a warning that ones made later don't get it. It
records the organization as a holder of the key its secret holds. It
stops when the organization's secret holds another key, unless given
`--force`. On GitHub Free it names the private repositories that won't get
the credentials.

- **`--key-source auto|repo|org|record|new`**: where the key comes from:
  - **`auto`**: the default, the first of `repo`, `org` and `record` that has
    one; `org` then `record` for a whole organization.
  - **`repo`**: the repository's own secret, kept. Not with `--org`.
  - **`org`**: the organization's secret. Organizations only.
  - **`record`**: as the App record's `key_store` says.
  - **`new`**: a key generated for this repository alone. It opens the app's
    private keys page, waits for the download, `SLUG.DATE.private-key.pem`
    in the download directory, `--download-dir`, and moves it at once to
    `keys/HOST/` in the data directory, mode `0600`, since the browser
    saves it readable by all. A path typed on the terminal is taken instead.
- **`--import-key-file PATH`**: a key to put in the repository's secret, such as
  one just generated.
- **`--force`**: writes over the repository's own secret, or the
  organization's with `--org`.
- **`--download-dir DIR`**: where `--key-source new` waits for the key the
  browser saves, as [`key rotate`](#github-app-key-rotate) takes it.
- **`--installed`**: the app is installed on the repository already, for when
  there is no key to check it with. A key at hand is still checked with. Not
  with `--org` or `--current-org`.
- **`--client-id ID`**, **`--id ID`**: the app, for one this computer
  has no record of. `--id` is a [positive int64](#values).

## github app uninstall

```console
checkmuxer github app uninstall (--repo OWNER/NAME | --current-repo | --org ORG | --current-org)
  [--forget-key] [--no-browser] [--apply] [--hostname HOST] [--data-dir DIR] [-v]
```

Takes the app away from a repository:

1. Deletes the repository's own secret and variables, and takes it off the
   organization's.
2. Uninstalls the app from it: by API, signed as the app, when the key is at
   hand and the repository is the installation's only one; otherwise it opens
   the installation's settings page to remove it there.
3. When nothing else holds a key the repository held, as the fingerprint
   variables on GitHub show, warns that it is orphaned, opens the app's private
   keys page to delete it, marks it `orphaned` in the record, and prints the
   `key forget` command. The keys it held are the one its fingerprint variable
   names and those the record says it holds, so a run after one that stopped
   once the secret was gone still checks them. The key in the store, and the
   organization's, are never orphaned this way. When a repository that may hold
   it can't be read, the key isn't called orphaned.
4. Records that the repository holds no key.

When GitHub no longer knows the app, as signing with the stored key shows, it
says the app is gone instead of uninstalling it, and a key step 3 would call
orphaned is dropped from the record, since it went with the app.

A repository with no credentials, or an app not installed there, skips that
step and says so. With `--org` or `--current-org` it deletes the
organization's secret and variables, uninstalls the app from the
organization, and lists repositories that hold credentials of their own, with
the `uninstall --repo` command for each. Repositories whose variables can't be
tied to the app, or to another, are listed apart, to check first.

- **`--forget-key`**: drops an orphaned key from the record at once, rather
  than tracking it. Its page is still opened.

## github app delete

```console
checkmuxer github app delete [--owner OWNER] [--remove-credentials] [--no-browser] [--apply] [--hostname HOST] [--data-dir DIR] [-v]
```

Deletes the app: GitHub has no API for it, so it opens the app's Advanced
settings page, and with the key at hand waits until `GET /app` gives 404 before
deleting the stored key. It first lists, with a warning, the repositories and
organization that still hold the app's credentials; with `--remove-credentials`
it takes them away first. It then drops orphaned keys, deletes the stored key,
and removes the app from the record. An app already gone on GitHub skips the
browser. When the stored key is there but can't be read, or GitHub refuses it,
it can't tell when the app is gone, so after opening the page it stops with exit
1, keeping the stored key and the app's record: once the app is deleted, delete
the stored key and run `delete` again.

- **`--owner OWNER`**: the app's owner, needed when the record has more than
  one app.
- **`--remove-credentials`**: takes the credentials away from every holder
  first.

## github app key list

```console
checkmuxer github app key list [--owner OWNER] [--hostname HOST] [--data-dir DIR] [-v]
```

Lists the app's keys by fingerprint, with where each is stored and what holds
it, as the fingerprint variables of the organization and of each of the
owner's repositories show, along with each repository the record names as a
holder that the listing of the owner's repositories leaves out, unless it
answers 404 and is [gone](#github-app). It warns where GitHub and the record
disagree and updates the record to match, marks keys held by nothing as
orphaned, with the `key forget` command, and links the app's private keys
page, where GitHub lists the keys by the same fingerprint. It changes nothing
on GitHub.

- **`--owner OWNER`**: the app's owner, needed when the record has more than
  one app.

## github app key rotate

```console
checkmuxer github app key rotate [--owner OWNER] [--fingerprint FINGERPRINT] [--import-key-file PATH]
  [--forget-key] [--no-browser] [--apply] [--download-dir DIR] [--hostname HOST] [--data-dir DIR] [-v]
```

Replaces a key wherever it is held. It takes the new key from
`--import-key-file`, or opens the app's private keys page to generate one and
waits for the download, as `install --key-source new` does, and refuses it when
it is the old key or isn't the app's. It puts it in the secret, and the
fingerprint variable, of every holder, keeping an organization secret's
visibility, and adds any variable naming the app that a holder lacks. It then
puts it in the key store, records it, and deletes the new key's file. A holder
that can't be read keeps the old key, with a warning, and the old key then isn't
orphaned; otherwise the old key is orphaned, as `uninstall` does, since it works
until it is deleted on GitHub.

A holder it can't write, or whose fingerprint variable can't be set, which
leaves it naming the old key, is warned of, and the others are still tried.
It then exits 1, leaving the key store and the new key's file as they are. A
holder whose secret can't be written at all is left out of the rotation by
deleting its `CHECKMUXER_APP_KEY_FINGERPRINT` variable and running it again.
A holder that the App record lists for a key, and that has the secret but no
fingerprint variable, may still hold it: it is warned of, and `uninstall`,
`key list`, `key rotate` and `key forget` don't call that key orphaned. A
selected variable naming an organization's app is selected for every
repository that its secret is.

After any failure that follows a change, it prints the command that finishes the
rotation, with `--fingerprint` and `--import-key-file`. That command gives the
new key to those still holding the old one, and goes on to the end when every
holder has the new one already. After downloading the new key, it prints that
command for a failure even with nothing changed, when the key is the app's or
GitHub didn't get to check it, since running the same command again would ask
for another key.

It refuses an orphaned key, a key nothing holds, and, with store `none`, to
guess the key without `--fingerprint`. Before changing anything, it refuses a
key store that holds anything but the key it replaces, or the new key, such as
another key or what isn't a key, naming what it found.

- **`--owner OWNER`**: the app's owner, needed when the record has more than
  one app.
- **`--fingerprint FINGERPRINT`**: the key to replace, a [sha256](#values).
  Defaults to the stored
  key, or the organization's with store `org`.
- **`--import-key-file PATH`**: the new key.
- **`--download-dir DIR`**: where the browser saves a new key, for the command
  to wait for it, a [path](#values), refused when empty. Without it,
  `CHECKMUXER_DOWNLOAD_DIR`, then `XDG_DOWNLOAD_DIR`, then `~/Downloads`. With
  `HOME` unset too, the command stops and says to give `--download-dir`.
- **`--forget-key`**: drops the old key from the record at once.

## github app key forget

```console
checkmuxer github app key forget [--owner OWNER] --fingerprint FINGERPRINT [--apply] [--hostname HOST] [--data-dir DIR] [-v]
```

Drops an orphaned key from the record, once it is deleted on the app's
private keys page; no API can check that it is. It refuses a key the record
doesn't have, the stored key, a key still held, and a key a repository that
can't be read may hold.

- **`--owner OWNER`**: the app's owner, needed when the record has more than
  one app.
- **`--fingerprint FINGERPRINT`**: the orphaned key to forget, a
  [sha256](#values).

## github app setup

```console
checkmuxer github app setup [--owner ORG] [--name NAME]
  [--key-store none|org|file|keyring | --key-file PATH]
  [--repo OWNER/NAME | --current-repo] [--no-browser] [--apply] [--hostname HOST] [--data-dir DIR] [-v]
```

`create`, then, with a repository, `install`, in one process, holding the key
GitHub makes in memory. With store `none`, the default for a personal account's
repository, the key goes only into the repository's secret and never touches the
disk. With any store, the key in memory signs the poll for the installation, so
the install goes on by itself. Before registering, it checks what `install`
would stop on, such as a repository secret of its own, so no app is made that
can't be installed. When the install fails or is interrupted after the app is
registered, a key of store `none` is written to the default `file` path, and it
prints the `install` command that finishes the job, which names the app with
`--client-id` when the App record couldn't be saved. With store `org`,
where that command has no key to check the installation with, it adds
`--installed` once it has found the app installed. It stops before
registering when the App record can't be written, as `create` does. When storing
the key fails after the app is registered, it leaves the app `unfinished` as
`create` does, but names the `setup` command that finishes the job. Run again
for an owner whose app is `unfinished`, `setup` registers nothing: it finishes
putting the key in the store as `create` does, then installs the app on the
repository, even when deleting the key file failed, after which it exits 1,
naming the file to delete. For an `unfinished` app the store defaults to the one
it was going to, and `none` is refused, since finishing deletes the key file.
Without a repository it only creates the app, and `none` is refused.

- **`--owner ORG`**, **`--name NAME`**, **`--key-file PATH`**: as for
  `create`.
- **`--key-store none|org|file|keyring`**: as for `create`, plus `none`.

## github fake run

```console
checkmuxer github fake run [FAKE FLAG...] [--no-finalize] [-C DIR] [--report-dir-name NAME]
  [-e VAR=VAL]... [--] COMMAND [ARG...]
```

Runs the command against a fake GitHub API, which it serves as the
[fake flags](#fake-flags) say, so checkmuxer can be tried without GitHub. The
command runs in the environment that points checkmuxer at the fake, without the
`GITHUB_*` and `RUNNER_*` variables of a GitHub Actions job it runs in, and
without `CHECKMUXER_TOKEN`, `CHECKMUXER_APP_CLIENT_ID`,
`CHECKMUXER_APP_PRIVATE_KEY`, `CHECKMUXER_HEAD_SHA`, `CHECKMUXER_STATE_DIR`,
`CHECKMUXER_SCOPE`, `CHECKMUXER_DRY_RUN`, `CHECKMUXER_NAMESPACE`,
`CHECKMUXER_NAMESPACE_SEPARATOR`, `CHECKMUXER_REPORT`,
[the variables of one check](#variables-of-one-check) and `CHECKMUXER_FAKE_*`.
The other `CHECKMUXER_*` variables, such as `CHECKMUXER_COLOR`, reach it.
`github fake run` exits with the command's exit code. A `SIGINT` or `SIGHUP`
that is ignored when it starts stays ignored, as for [`run`](#run). A signal
that arrives before the command starts is passed on to it. After that, `SIGTERM`
is passed on to the command, or to `checkmuxer finalize` once the command has
ended, while Ctrl-C and a hangup reach them from the terminal. A `SIGTERM`
within a moment of the command's end counts as the command's, so that one sent
to the whole process group doesn't stop `finalize`.

As a workflow that builds checkmuxer does, it runs the command as a job of its
own:

- checkmuxer itself is first on the command's `PATH`.
- the command gets a `RUNNER_TEMP` and a `GITHUB_STEP_SUMMARY` of its own.
- the command gets `GITHUB_REPOSITORY` from `--repo`,
  `CHECKMUXER_HEAD_SHA` from `--head-sha`, and `GITHUB_REF=refs/heads/main`,
  without which `run --code-scanning` uploads nothing.
- `checkmuxer finalize --all-namespaces` runs after the command, the fake job
  being one whole job, so check runs it left open in any namespace are
  cancelled and the report holds the step summaries too.

Under Actions, the command's output is wrapped in `::stop-commands::`, so the
job doesn't act on workflow commands meant for the fake job.

Its flags come before the command, or before `--`, so the command's own flags
reach it. Besides the [fake flags](#fake-flags):

- **`--no-finalize`**: doesn't run `checkmuxer finalize --all-namespaces` after
  the command.
- **`-C`, `--dir DIR`**: runs the command in DIR.
- **`--report-dir-name NAME`**: the report's header, or its `dir` in JSON,
  names NAME in place of the directory the command ran in, such as the one a
  temporary copy was made from.
- **`-e`, `--env VAR=VAL`**: sets VAR for the command, expanding `$VAR` in its
  value. Repeatable.

## github fake serve

```console
checkmuxer github fake serve [FAKE FLAG...] [--env-file FILE]
```

Serves a fake GitHub API, as the [fake flags](#fake-flags) say, until
interrupted, printing the environment that points checkmuxer at it as shell
exports. Ctrl-C, `SIGTERM` and `SIGHUP` interrupt it, except that a `SIGINT` or
`SIGHUP` that is ignored when it starts stays ignored.

- **`--env-file FILE`**: also writes that environment to FILE.

The exports leave `CHECKMUXER_REPORT` as it is, so a shell that has it false
has to unset it.

## Fake flags

```console
[--addr ADDR] [--repo OWNER/NAME] [--head-sha SHA] [--fail SPEC]...
[--report FILE | --no-report] [--report-format markdown|json] [--quiet]
```

[`github fake run`](#github-fake-run) and
[`github fake serve`](#github-fake-serve) both take these. Both log each
request the fake gets to stderr, with its method, path, status and what it did
or why it was refused. When the command ends, or `serve` is interrupted, they
write a report of the check runs and code scanning uploads, as GitHub would
show them. The report leaves out what changes from run to run, such as IDs,
times, durations and the directory's absolute path, so it can be committed and
compared.

- **`--addr ADDR`**: the address the fake listens on, a free port of
  `127.0.0.1` by default.
- **`--repo OWNER/NAME`**: the repository the fake poses as,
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

`--addr` takes an [address](#values), `--repo` a repository and `--head-sha` a
sha1. A malformed one, or a malformed `--fail`, is a usage error, as is a `-e`
without `=`.

## Environment

The environment the commands read, beside what reporting reads, which
[`reporting.md`](reporting.md#environment) lists. Each `CHECKMUXER_*` variable
here stands for the option named, in the [order](#variables) that section
gives, and takes its [values](#values). The `CHECKMUXER_APP_*` ones are for
the `github app` commands:

- **`CHECKMUXER_APP_HOSTNAME`**: `--hostname`, a host.
- **`CHECKMUXER_APP_VERBOSE`**: `-v`, a boolean, false by default. True also
  shows the commands and calls that only read.
- **`CHECKMUXER_APP_NO_BROWSER`**: `--no-browser`, a boolean, false by
  default. True prints the URLs to open.
- **`CHECKMUXER_APP_REPO`**: `--repo` of `install`, `uninstall` and `setup`, a
  repository. No default: `install` and `uninstall` need a target, and `setup`
  without one only creates the app. With it set, `setup` installs as well as
  creates.
- **`CHECKMUXER_APP_ORG`**: `--org` of `install` and `uninstall`, an
  organization's login. It supplies a whole organization to `uninstall`.
- **`CHECKMUXER_APP_OWNER`**: `--owner`, a user's or organization's login.
  It picks the app `delete` removes where it would have refused to guess among
  several, and stops `setup --repo` for a repository of another owner, though
  the option was given, since the two aren't one group.
- **`CHECKMUXER_APP_NAME`**: `--name` of `create` and `setup`. By default
  `checkmuxer-ORG`, or `checkmuxer-` and a random suffix.
- **`CHECKMUXER_APP_ID`**, **`CHECKMUXER_APP_CLIENT_ID`**: `--id`, a positive
  int64, and `--client-id` of `install`. No default: `install` then finds the
  app. `CHECKMUXER_APP_CLIENT_ID` is also the app reporting uses, so one
  exported for reporting tells `install` which app to use: for an owner with
  another app it stops, or asks for a key, naming the variable. With both
  variables set and neither option, `install` finds the app by the client id,
  and stops before changing anything, naming both, when that app's id isn't
  `CHECKMUXER_APP_ID`, which is only compared and never fills anything in. With
  `--key-source new`, an app whose id only a key can tell has had one
  generated by then, which the error says to delete.
- **`CHECKMUXER_APP_KEY_STORE`**: `--key-store` of `create` and `setup`, where
  the key is kept, one of `org`, `file`, `keyring` and, for `setup` alone,
  `none`, as the [key stores](#key-stores) say; `--key-file` wins over it.
  Unset, it is `org` for an organization on a paid plan, `none` for `setup` on
  a personal account's repository, the store it was going to for an unfinished
  app, and `keyring` otherwise. `file` puts the key on disk, which the dry run
  says, and `none` is refused by `create`, and by `setup` without a repository
  or for an unfinished app.
- **`CHECKMUXER_APP_KEY_SOURCE`**: `--key-source` of `install`, `auto` by
  default, with `repo`, `org`, `record` and `new` as
  [`install`](#github-app-install) says; `--import-key-file` wins over it.
  `new` makes a key on every install, each a browser step, and `repo` is
  refused with `--org`.
- **`CHECKMUXER_JOB_LOG`**: `--job-log` of `begin --fifo`, `live` or `at-end`,
  `live` by default. A bad value is warned of and left out.
- **`CHECKMUXER_NAME`**: `run`'s `--name`, and the NAME of `begin`, `tee`,
  `fifo`, `end` and `findings`, as
  [the variables of one check](#variables-of-one-check) say.
- **`CHECKMUXER_FINDINGS_FORMAT`**: `run`'s `--findings-format` and
  `findings`' `--format`, `sarif` or `gitlab`.
- **`CHECKMUXER_FINDINGS_FILE`**: `run`'s `--findings-file` and `findings`'
  `--file`, a path.
- **`CHECKMUXER_CODE_SCANNING`**: `--code-scanning` of `run` and `findings`,
  a boolean.
- **`CHECKMUXER_FAKE_ADDR`**: `github fake`'s `--addr`, an address,
  `127.0.0.1:0` by default.
- **`CHECKMUXER_FAKE_REPO`**: `--repo`, a repository, `octo/example` by
  default.
- **`CHECKMUXER_FAKE_HEAD_SHA`**: `--head-sha`, a sha1, forty zeros by
  default.
- **`CHECKMUXER_FAKE_REPORT`**: `--report`, a path, a new temporary file by
  default. `--no-report` wins over it.
- **`CHECKMUXER_FAKE_NO_REPORT`**: `--no-report`, a boolean, false by default,
  so `1` writes no report and `0` writes one. `--report` wins over it.
- **`CHECKMUXER_FAKE_REPORT_FORMAT`**: `--report-format`: `markdown`, the
  default, a report to read, as GitHub would show the checks, or `json`, the
  same for programs, with a temporary report ending in `.json`.
- **`CHECKMUXER_FAKE_QUIET`**: `-q`, a boolean, false by default. True logs no
  requests.
- **`CHECKMUXER_FAKE_NO_FINALIZE`**: `github fake run`'s `--no-finalize`, a
  boolean, false by default.
- **`CHECKMUXER_COLOR`**: as [`--color`](#command-line).
- **`NO_COLOR`**, **`FORCE_COLOR`**, **`GITHUB_ACTIONS`**: whether to colour
  the output, as [`--color`](#command-line) says. Under GitHub Actions,
  `github fake run` also wraps the command's output in `::stop-commands::`.
- **`PATH`**: `github fake run` puts checkmuxer first on the command's.
- **`GOCACHE`**: Go's build cache, so a binary `go run` built there is known
  as one, and a command a `github app` command suggests starts with
  `go run`.
- **`GH_HOST`**, **`GITHUB_SERVER_URL`**, **`GITHUB_API_URL`**: the
  `github app` commands' server and API, as `--hostname` says.
- **`GH_REPO`**: the repository `--current-repo` takes, as gh does.
- **`BROWSER`**: the browser the `github app` commands open, as
  `--no-browser` says.
- **`CHECKMUXER_DATA_DIR`**, **`XDG_DATA_HOME`**, **`HOME`**: the
  `github app` commands' data directory, as `--data-dir` says.
- **`CHECKMUXER_DOWNLOAD_DIR`**: `--download-dir` of `install` and
  `key rotate`, a path.
- **`XDG_DOWNLOAD_DIR`**: where `--key-source new` and `key rotate` wait for
  the key the browser downloads, or `~/Downloads` when it is unset.
