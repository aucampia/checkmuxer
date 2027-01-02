#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.14"
# dependencies = []
# ///
"""Every way of using checkmuxer from a Python runner. See ../README.md."""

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
from pathlib import Path
from types import FrameType

type Command = list[str]
type Check[**P] = Callable[[Callable[P, None]], Callable[P, int]]


def checked(name: str, command: Command) -> Command:
    return ["checkmuxer", "run", "--name", name, "--", *command]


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


def check[**P](name: str, begin: list[str], streams: Callable[[str], AbstractContextManager[None]]) -> Check[P]:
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


@contextlib.contextmanager
def tee_streams(name: str) -> Iterator[None]:
    with subprocess.Popen(["checkmuxer", "tee", name], stdin=subprocess.PIPE) as tee:
        if tee.stdin is None:
            raise RuntimeError("checkmuxer tee has no stdin")
        with tee.stdin, redirected_fds(tee.stdin.fileno(), tee.stdin.fileno()):
            yield


def fifo_path(name: str, stream: str) -> Path:
    result = subprocess.run(["checkmuxer", "fifo", name, stream], check=True, capture_output=True, text=True)
    return Path(result.stdout.strip())


@contextlib.contextmanager
def fifo_streams(name: str) -> Iterator[None]:
    with fifo_path(name, "stdout").open("a") as stdout, fifo_path(name, "stderr").open("a") as stderr:
        with redirected_fds(stdout.fileno(), stderr.fileno()):
            yield


def bracketed[**P](name: str) -> Check[P]:
    return check(name, ["begin"], tee_streams)


def redirected[**P](name: str) -> Check[P]:
    return check(name, ["begin", "--fifo"], fifo_streams)


def build_docs() -> None:
    logging.info("building the docs")
    subprocess.run(["uv", "sync", "--group", "docs"], check=True)
    subprocess.run(["sphinx-build", "-W", "-b", "html", "docs", "build/html"], check=True)
    subprocess.run(["sphinx-build", "-b", "doctest", "docs", "build/doctest"], check=True)


@bracketed("docs")
def docs_check() -> None:
    build_docs()


@redirected("docs-fifo")
def docs_check_fifo() -> None:
    build_docs()


def audit_workflows(name: str) -> None:
    subprocess.run(["uv", "sync", "--group", "lint"], check=True)
    audit = ["zizmor", "--format", "sarif", ".github/workflows"]
    with subprocess.Popen(audit, stdout=subprocess.PIPE) as zizmor:
        subprocess.run(["checkmuxer", "findings", "--format", "sarif", name], stdin=zizmor.stdout, check=True)
    if zizmor.returncode:
        raise subprocess.CalledProcessError(zizmor.returncode, audit)


@bracketed("workflows")
def workflows_check() -> None:
    audit_workflows("workflows")


@redirected("workflows-fifo")
def workflows_check_fifo() -> None:
    audit_workflows("workflows-fifo")


def main() -> int:
    logging.basicConfig(level=logging.INFO, stream=sys.stderr)
    checks: list[tuple[str, Command]] = [
        ("lint", ["ruff", "check", "."]),
        ("typecheck", ["mypy", "src"]),
        ("test-unit", ["pytest", "tests/unit"]),
        ("test-integration", ["pytest", "tests/integration"]),
        ("shellcheck", ["bash", "-Eeuo", "pipefail", "-c", "git ls-files '*.sh' | xargs shellcheck --severity=error"]),
    ]
    failed = False
    for name, command in checks:
        if subprocess.run(checked(name, command), check=False).returncode != 0:
            print(f"{name} failed", file=sys.stderr)
            failed = True
    for name, run_check in [
        ("docs", docs_check),
        ("docs-fifo", docs_check_fifo),
        ("workflows", workflows_check),
        ("workflows-fifo", workflows_check_fifo),
    ]:
        if run_check() != 0:
            print(f"{name} failed", file=sys.stderr)
            failed = True
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
