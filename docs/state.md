# State

What checkmuxer keeps between its own processes, case by case, and how it
stays correct when the same tasks run more than once at the same time, such
as in two terminals, or as two parallel runs of one task within a job.

Every checkmuxer command is a short-lived process, except the FIFO
collector. Whatever one command has to tell a later one goes through the
state directory. The design rests on four rules:

- **No reporting, no state**: when reporting is off, as it is locally, nothing
  is read or written. `run` runs the command, `begin` and `end` do nothing,
  `tee` copies stdin to stdout, `fifo` prints `/dev/stdout` or `/dev/stderr`,
  and `begin --eval` prints no more than an `unset` of
  [the variables of one check](cli.md#variables-of-one-check) that are set and
  the `export`s of what was [given as options](cli.md#the-namespace), and
  `findings` lists the findings and exits by them. Two terminals running the
  same tasks then share nothing, so they can't get in each other's way.
- **One journal, appended to**: everything that happens is a record in
  `journal.jsonl`, one for each [namespace](cli.md#the-namespace), written with
  one `write()` on a file opened with `O_APPEND`, so parallel writers never
  interleave. State is what replaying the journal gives. Records are never
  changed or removed.
- **A lock for read-then-write**: where a command decides from the journal
  and then appends, such as joining a session,
  it holds an exclusive `flock` on the `lock` file. API calls are never made
  while holding it.
- **Never fail the job**: a state or API problem is logged in the job log,
  and the command carries on unreported. The exit code is the wrapped
  command's, or 0 for `begin`, `tee` and `end`, except that a refused
  `begin --eval` exits 1. `findings` exits by the findings it read, also when
  it can't report them.

## Where state lives

The state directory is [`--state-dir`](cli.md#the-state-directory), or else
`CHECKMUXER_STATE_DIR`. Under GitHub Actions it defaults
to `${RUNNER_TEMP}/checkmuxer`, which the runner empties at the start and end of
each job
([variables](https://docs.github.com/en/actions/reference/workflows-and-actions/variables)),
so a self-hosted runner's reused workspace can't carry state from an earlier
job. Outside Actions it defaults to `.cache/checkmuxer`. Within it, each job
gets its own directory, `RUN_ID-RUN_ATTEMPT-JOB` from `GITHUB_RUN_ID`,
`GITHUB_RUN_ATTEMPT` and `GITHUB_JOB`, or `local` outside Actions. All paths
below are in that directory, or, in a namespace, in
`ns/ESCAPED_NS/` within it. ESCAPED_NS is the namespace with `/`, every byte
outside `[A-Za-z0-9._-]` and a leading `.` percent-encoded, so
`linux/py3.12` is `linux%2Fpy3.12`. `ns/` is the job's list of its
namespaces.

When the runner runs inside a container, as signalsmith's
`docker compose run devtools` does, `RUNNER_TEMP` isn't inside the container.
`CHECKMUXER_STATE_DIR` is then set to a path both sides mount, such as one
under the workspace, so `finalize` outside the container reads what `run`
inside it wrote.

The legs of a matrix have the same `GITHUB_JOB`, and no default variable tells
apart those that run one after another on a runner, so such a directory, when
it outlasts a job, is shared by the legs that set no
[namespace](cli.md#the-namespace). Legs one after another then share a journal,
and each `finalize` summarises only the check runs started since the one
before, so one belongs at the end of every leg. Legs at the same time, as on
two runners that share a file system, need a namespace or a state directory
each: the `finalize` of one would cancel the other's open check runs.

- `journal.jsonl`: the records.
- `lock`: the file `flock` is taken on.
- `sessions/KEY/`: one directory per `begin` session, named by the
  session's random key, never by the check name, so names need no escaping.
  It holds `log`, the output `tee` and the collector append, the documents
  `findings` adds, and with
  `--fifo` the `stdout` and `stderr` FIFOs.
- `traps-RANDOM`: what the shell that evals `begin --eval`'s code lists its
  traps into, removed once read.
- `traps-RANDOM.settings`: the state directory and namespace that this `begin`
  had, for the `end` in those traps. It is removed along with the other.

`start` and `opened` hold the check's `name`, without the namespace, which
sessions are found by, and in a namespace `check_name`, the full name sent to
GitHub.

Every record carries `key`, a random id for the check run it's about, and
`at`, a timestamp. Check run ids come from the API in a record of their own
after the call, since the call happens outside the lock.

## Cases

**`run`**: appends `start` (`key`, `name`), creates the check run and
appends `created` (`key`, `check_run_id`), runs the command, completes the
check run and appends `completed` (`key`, `conclusion`, `exit_code`). All of
this is keyed by its own random key and needs no lock. Two runs with the
same name at once get a check run each.

**`findings NAME`**, in an open session for NAME: it reads the document, waits
a few seconds for `created` or `create_failed`, and, under the lock and while
the session is still open, writes its copy of the document to
`sessions/KEY/document-RANDOM` and appends `document` (`key`, `format`,
`source`, `dir`, `file`, and `error` when the document can't be read). The lock
means the last `end`, which appends `closing` under it, can't miss one. The
last `end` reads the copies back; `finalize` doesn't.

**`findings NAME`**, with no open session for NAME: under the lock, it looks for
one in another scope, and for a begin of NAME that couldn't report or was
refused: an `unreported` record, or a session with `create_failed`; and for a
session of NAME that ended since `findings` started, that `end` hasn't
completed, or with `end_unreported`. With any of these it makes no check run.
Else it appends the records of a check run of its own, which are `run`'s:
`start`, `created` and `completed`, without `exit_code`.

An `end` that can't get a token appends `end_unreported` (`key`), after which
`findings` adds nothing to that session and makes no check run of its own,
unless a `begin` joins it again.

A `begin` that can't report, as when it can't get a token or take the lock,
or that is refused while a check of another name is open in its shell,
appends `unreported` (`key`, `name`, `scope`), which only `findings` reads.

**`begin NAME`**: sessions are found by name and scope (see below). Under the
lock, `begin` looks for an open session with the same name and scope. If
there is one and it isn't stale, it appends `joined` (`key`, `member`), so
the session now has one more member. Otherwise it appends `opened` (`key`,
`name`, `scope`, `member`), and
after the lock creates the check run, sets it to `in_progress` and appends
`created`, or `create_failed` (`key`, `error`) when it can't create it.
`member` is a random id for this `begin`. `begin` exits 0 either way, except
for a `begin --eval` refused as below.

**`begin --eval`**: `opened` and `joined` also record `shell`, the shell that
evals the code, as `PID:START@HOST`: the parent of `begin`, or its first
ancestor whose stdout isn't the pipe `begin` writes to, which skips the forks a
shell makes for `$(...)`. With `--fifo` too, a `joined` also records `fifo`, as
that shell's output is redirected. `left` records the parent of `end`: its
stdout is the script's, which the shell may share with whatever started it. A
`left` pairs with a `joined` or `opened` without `shell` while one is unpaired,
since a shell may run the last command of a subshell in its place, and then with
the one with its `shell`. A shell with an unpaired one, in an open session, is
refused another, as [`cli.md`](cli.md#begin) says.

**`tee NAME`**: finds the open session for its name and scope without the
lock, appends what it reads to the session's `log`, a whole line per
`write()` so tees in parallel don't split each other's lines, and copies it
to stdout. With no open session it only copies, and says so once in the job
log when reporting is on.

**`end NAME EXIT_CODE`**: under the lock, finds the open session for its name
and scope, and appends `left` (`key`, `member`, `exit_code`), where `member` is
a random id for this `end`. When that leaves no members, it also appends
`closing`, so no later `begin` joins. After the lock, the last `end` stops the
collector if there is one, reads the tail of `log`, completes the check run, and
appends `completed`. The conclusion covers every member: `failure` if any exit
code is non-zero other than a signal, else `cancelled` if any is 129, 130 or
143, from SIGHUP, SIGINT or SIGTERM, else `success`. An `EXIT_CODE` given after
NAME that isn't a number counts as a failure, and says so. When the opening
`begin` hasn't appended `created` yet, because it runs in parallel and is still
creating the check run, the last `end` waits a few seconds for it, then reports
nothing. After `create_failed` there is nothing to wait for, so it says at once
that the check run was never created. With no open session it does nothing and
says so.

When the lock can't be taken, as on a filesystem without `flock`, `begin`
and `end` say so in the job log and report nothing, like any other state
problem. `finalize` says so and carries on without it, since the job has
ended. An `end` that can't record leaving, when the journal, read without
the lock if need be, has it as the session's last member, still stops the
collector and, with `at-end`, prints `log`, so the output isn't lost.

**`begin --fifo`**: the member that opens the session records `fifo` and
`job_log` (`live` or `at-end`) in `opened`, makes the `stdout` and `stderr`
FIFOs, starts the collector in a session of its own, so a terminal's Ctrl-C
doesn't stop it, and waits a few seconds for it to have opened `log` and
both FIFOs, so a writer never opens a FIFO before its reader is there. Once
it has, `begin` appends `collector` (`key`, `pid`, `host`). When the FIFOs
can't be made, or the collector can't be started or doesn't get that far,
`begin` says why in the job log, stops any it started, and appends
`collector_stopped` with that `error` rather than `collector`, so `fifo` names
`/dev/stdout` and `/dev/stderr` and no one waits for it. Members
that join reuse them, waiting a few seconds for `collector` when the
opening `begin` runs in parallel. The collector opens both FIFOs for
reading and writing, so it never sees end of file between writers, and
appends what it reads to `log`, a whole line per `write()` for each
stream. With `live` it also echoes each stream to the job log through the
stdout and stderr `begin` was given, or both through stderr with `--eval`,
whose stdout `$(...)` captures. With `at-end` it holds no pipe. When the
last `end` signals it, it reads until the FIFOs are empty, which is
everything, since each writer has closed its end by then, appends
`collector_stopped` (`key`, and `error` when it couldn't write all of it to
`log` or echo it), and exits. The last `end` waits a few seconds for
`collector_stopped`, or for the collector to exit without it, as when it
couldn't write to the journal, logs its `error` in the job log, and with
`at-end` then prints `log` to its stdout. It also exits when its scope is
gone (see below), so a job killed before `end` doesn't leave it running.
The runner also kills leftover processes, but only at the end of the job,
in its "Cleaning up orphan processes" step
([`JobExtension.cs`](https://github.com/actions/runner/blob/main/src/Runner.Worker/JobExtension.cs)),
and not inside a container.

**`fifo NAME stdout|stderr`**: finds the open session for its name and
scope and prints the FIFO's path. With none, or when its collector isn't
running, it prints `/dev/stdout` or `/dev/stderr`, so the redirect still
works and the output goes to the job log, rather than to a FIFO no one
reads, where the writer would block. A signal that kills it before it
prints a path leaves the redirect failing with exit code 1, which `end`
reports as `failure`: a gap go-task's shell shows, as
[`tools/go-task.md`](tools/go-task.md) says.

**`finalize`**: under the lock, stops any collector still running on this
host and waits for its `collector_stopped`, so a session left open keeps the
output written before the job ended, and logs the `error` of a session left
open. It then replays the journal. Every
check run with `created` and no `completed`, from `run` or a
session, is set to `cancelled`, with a session's output, and gets a
`completed` record. For the check runs started since the last `finalized`, or
all of them without one, it appends to `GITHUB_STEP_SUMMARY` a `## Checks`
heading and one line per check run in the order they started, as in
`- ✅ [lint](URL): success in 1.2s`, then appends `finalized`. With none it
does neither, so running `finalize` twice writes no second summary, though it
tries again to cancel a check run the first couldn't.
A check run it couldn't cancel shows as ⏳, and one never created as ➖. It
logs every failure and exits 0, so it never changes the job's outcome.

All of this is one namespace's, with the heading `## Checks: NS`, and check
runs named by their `check_name`. With `--all-namespaces` it does it for the
directory without a namespace, then for each in `ns/`. Without that or a
namespace, it warns of each in `ns/` that has a check run open with no
`finalized` after its start, reading their journals without their locks.

## Scope

`run` needs no scope: it is one process from start to end. `begin`, `tee`,
`fifo` and `end` are separate processes that find each other by the check
name. A name alone would let two terminals running the same task end each
other's checks, so a session is found by its name and its scope.

The scope is the process's session id, from `getsid(0)`, together with the
session leader's start time and the host name. In each runner tried,
`begin`, the commands between, and `end` share one session id. The process
group and the parent process don't hold still:

- **go-task 3.54.0**: parent, process group and session all stay the same
  across a task's `cmds:`.
- **mise 2026.12.3**: a `run` list puts each command in its own process
  group, and a multi-line `run` string runs its last command in place of the
  shell, changing the parent. The session stays the same.
- **GNU make 4.4.1** and **npm 12.2.3**: the parent changes between lines or
  commands. The process group and session stay the same.

Each terminal's shell leads a session of its own, so two terminals have
different scopes. The leader's start time keeps a reused pid from matching,
and the host name keeps two containers apart, whose session ids are often
both small numbers from a pid namespace of their own.

A session is stale when its scope's leader, on this host, no longer runs
with that start time. A host name that can't be read is never this host, so
two computers without one don't take each other's sessions or collectors for
their own. Such a session can't be ended, so `begin` doesn't
join it, and `finalize` cancels its check run.

Two runs of the same check within one scope, such as a task run twice in
parallel by one go-task, or `task x & task x` in one terminal, share a
session rather than breaking: each `begin` joins, the check covers both, and
fails if either fails. Giving each a distinct name, such as one that takes
in the task's vars, keeps them apart.

A tool that puts commands in a new session, with `setsid`, would split
`begin` from `end`. `CHECKMUXER_SCOPE`, when set, replaces the session id
for such a case. `end` without a session in its scope, when one with the
same name is open in another scope, says so and names `CHECKMUXER_SCOPE`.
`getsid` and start times need Linux or macOS, which are the platforms
checkmuxer is built for.
