# Python

## Summary

A Python script can run a project's checks itself, with `subprocess`, and
report each as a check: all three [methods](../integration.md) work from
Python, the last in process. Bracketing and redirecting are decorators, which
make a function of commands and logging a check. The code needs Python 3.12
or newer, and the example runs on 3.14.

## Integration methods

### Wrapping a command

`run` [takes findings](../integration.md#wrapping-a-command) with
`--findings-format`.

Each command that should be a check runs under `checkmuxer run`. Collecting
the exit codes rather than stopping at the first failure lets every check
report:

<!-- snippet: python/code/checks.py#wrap -->
```python
import subprocess
import sys

type Command = list[str]

CHECKS: dict[str, Command] = {
    "lint": ["ruff", "check", "."],
    "typecheck": ["mypy", "src"],
    "test": ["pytest", "tests"],
}


def run_check(name: str, command: Command) -> int:
    return subprocess.run(["checkmuxer", "run", "--name", name, "--", *command], check=False).returncode


def run_checks() -> bool:
    failed = False
    for name, command in CHECKS.items():
        if run_check(name, command) != 0:
            print(f"{name} failed", file=sys.stderr)
            failed = True
    return failed
```
<!-- endSnippet -->

A pipeline goes to bash as one command, as in
`["bash", "-Eeuo", "pipefail", "-c", "git ls-files '*.sh' | xargs shellcheck"]`.

### Bracketing commands

A decorator makes a function a check: it runs `checkmuxer begin` before the
function and `checkmuxer end` after it, with the exit code the function ended
with. The function is then plain Python: it runs its commands with
`subprocess.run(..., check=True)`, whose `CalledProcessError` ends the check
with the command's exit code, and logs with `logging`, which lands in the
check's output along with the commands'. A Ctrl-C ends it with 130, and
`SIGHUP` and `SIGTERM` with 129 and 143, so the check reports as `cancelled`
rather than `success`, and the script then dies of the signal, as
[Cancelled runs](../integration.md#cancelled-runs) says. Any other exception is
logged and ends it with 1.

The decorators share a few helpers. `redirected_fds` points file descriptors 1
and 2 at other ones for the length of a function, which is what carries the
output of the function and of the commands it runs into the check:

<!-- snippet: python/code/checks.py#bracket-helpers -->
```python
import atexit
import contextlib
import functools
import logging
import os
import signal
import subprocess
import sys
from collections.abc import Callable, Iterator
from contextlib import AbstractContextManager
from types import FrameType

type Check[**P] = Callable[[Callable[P, None]], Callable[P, int]]


@contextlib.contextmanager
def redirected_fds(stdout: int, stderr: int) -> Iterator[None]:
    """Point file descriptors 1 and 2 at the given ones, so the output of the
    function and of the commands it runs goes there, logging included."""
    sys.stdout.flush()
    sys.stderr.flush()
    saved = os.dup(1), os.dup(2)
    os.dup2(stdout, 1)
    os.dup2(stderr, 2)
    try:
        yield
    finally:
        sys.stdout.flush()
        sys.stderr.flush()
        os.dup2(saved[0], 1)
        os.dup2(saved[1], 2)
        for fd in saved:
            os.close(fd)


def caught(*numbers: signal.Signals) -> list[signal.Signals]:
    """The signals of `numbers` that aren't ignored, as SIGHUP is under `nohup`
    and SIGINT in a script's background job. One with a handler is back to its
    default in the commands run, which would undo that."""
    return [number for number in numbers if signal.getsignal(number) != signal.SIG_IGN]


@contextlib.contextmanager
def holding_signals() -> Iterator[None]:
    """Hold SIGHUP, SIGINT and SIGTERM back until the block has ended, then
    raise the first again, so that one can't have `subprocess.run` kill the
    `end` it waits for."""
    held: list[int] = []

    def handler(signum: int, frame: FrameType | None) -> None:
        held.append(signum)

    previous = {number: signal.signal(number, handler) for number in caught(signal.SIGHUP, signal.SIGINT, signal.SIGTERM)}
    try:
        yield
    finally:
        for number, original in previous.items():
            signal.signal(number, original)
        if held:
            signal.raise_signal(held[0])


received: list[int] = []


@atexit.register
def die_of_signal() -> None:
    """End the script by the signal a check was stopped by. At exit, so that
    the cleanup of whatever called the check runs first."""
    if received:
        sys.stdout.flush()
        sys.stderr.flush()
        logging.shutdown()
        signal.raise_signal(received[0])


@contextlib.contextmanager
def exiting_on_signals() -> Iterator[None]:
    """Raise SystemExit(128 + signal) on SIGHUP and SIGTERM, and note the
    signal for `die_of_signal`, as the bash examples' traps do, so a cancelled
    run ends the check and a script that called this one stops."""

    def handler(signum: int, frame: FrameType | None) -> None:
        received.append(signum)
        raise SystemExit(128 + signum)

    previous = {number: signal.signal(number, handler) for number in caught(signal.SIGHUP, signal.SIGTERM)}
    try:
        yield
    finally:
        for number, original in previous.items():
            signal.signal(number, original)


def checked[**P](name: str, begin: list[str], streams: Callable[[str], AbstractContextManager[None]]) -> Check[P]:
    """Run the function as a check: `begin` it, run it with its output in
    `streams`, and `end` it with the exit code the function ended with."""

    def decorator(func: Callable[P, None]) -> Callable[P, int]:
        @functools.wraps(func)
        def wrapper(*args: P.args, **kwargs: P.kwargs) -> int:
            subprocess.run(["checkmuxer", *begin, name], check=True)
            exit_code = 1
            with exiting_on_signals():
                try:
                    with streams(name):
                        try:
                            func(*args, **kwargs)
                            exit_code = 0
                        except subprocess.CalledProcessError as error:
                            exit_code = error.returncode if error.returncode > 0 else 128 - error.returncode
                        except Exception:
                            logging.exception("%s failed", name)
                except KeyboardInterrupt:
                    exit_code = 130
                    raise
                except SystemExit as error:
                    exit_code = 0 if error.code is None else error.code % 256 if isinstance(error.code, int) else 1
                    raise
                finally:
                    with holding_signals():
                        subprocess.run(["checkmuxer", "end", name, str(exit_code)], check=True)
            return exit_code

        return wrapper

    return decorator
```
<!-- endSnippet -->

`bracketed` sends both streams through one pipe to `checkmuxer tee`, with
stderr merged into stdout:

<!-- snippet: python/code/checks.py#bracket-tee -->
```python
@contextlib.contextmanager
def tee_streams(name: str) -> Iterator[None]:
    with subprocess.Popen(["checkmuxer", "tee", name], stdin=subprocess.PIPE) as tee:
        if tee.stdin is None:
            raise RuntimeError("checkmuxer tee has no stdin")
        with tee.stdin, redirected_fds(tee.stdin.fileno(), tee.stdin.fileno()):
            yield


def bracketed[**P](name: str) -> Check[P]:
    return checked(name, ["begin"], tee_streams)


@bracketed("docs-tee")
def docs_tee() -> None:
    logging.info("building the docs")
    subprocess.run(["uv", "sync", "--group", "docs"], check=True)
    subprocess.run(["sphinx-build", "-W", "-b", "html", "docs", "build/html"], check=True)
```
<!-- endSnippet -->

A tool that writes SARIF or GitLab Code Quality to stdout has its stdout
as the stdin of [`checkmuxer findings`](../cli.md#findings), which adds its
findings to the open check. It exits 1 on a finding, so `check=True` fails the
function there:

<!-- snippet: python/code/checks.py#findings -->
```python
def audit_workflows(name: str) -> None:
    subprocess.run(["uv", "sync", "--group", "lint"], check=True)
    audit = ["zizmor", "--format", "sarif", ".github/workflows"]
    with subprocess.Popen(audit, stdout=subprocess.PIPE) as zizmor:
        subprocess.run(["checkmuxer", "findings", "--format", "sarif", name], stdin=zizmor.stdout, check=True)
    if zizmor.returncode:
        raise subprocess.CalledProcessError(zizmor.returncode, audit)


@bracketed("workflows")
def workflows() -> None:
    audit_workflows("workflows")
```
<!-- endSnippet -->

### Redirecting a script

`begin --fifo --eval` prints shell code, which Python has no use for, so
`redirected` does what it does in process: with `begin --fifo`, the function's
output, and its commands', goes to the files `checkmuxer fifo` names, which
keeps stdout and stderr apart. The files are opened to append, since outside
GitHub Actions they are `/dev/stdout` and `/dev/stderr`:

<!-- snippet: python/code/checks.py#redirect -->
```python
from pathlib import Path


def fifo_path(name: str, stream: str) -> Path:
    result = subprocess.run(["checkmuxer", "fifo", name, stream], check=True, capture_output=True, text=True)
    return Path(result.stdout.strip())


@contextlib.contextmanager
def fifo_streams(name: str) -> Iterator[None]:
    with fifo_path(name, "stdout").open("a") as stdout, fifo_path(name, "stderr").open("a") as stderr:
        with redirected_fds(stdout.fileno(), stderr.fileno()):
            yield


def redirected[**P](name: str) -> Check[P]:
    return checked(name, ["begin", "--fifo"], fifo_streams)


@redirected("docs-fifo")
def docs_fifo() -> None:
    logging.info("building the docs")
    subprocess.run(["uv", "sync", "--group", "docs"], check=True)
    subprocess.run(["sphinx-build", "-W", "-b", "html", "docs", "build/html"], check=True)
```
<!-- endSnippet -->

Findings work as when bracketing:

<!-- snippet: python/code/checks.py#findings-redirect -->
```python
@redirected("workflows-fifo")
def workflows_fifo() -> None:
    audit_workflows("workflows-fifo")
```
<!-- endSnippet -->

## Example

[`examples/python/`](../../examples/python/) has a `checks.py` that uses each
of these, and runs against a fake GitHub API with:

```sh
task example:python:gha:exec -- ./checks.py
```

The code above is copied from
[`python/code/checks.py`](python/code/checks.py), which runs the same way, with
`task doc-example:python:gha:exec`, and with `task doc-examples` along with the
other pages' code.
