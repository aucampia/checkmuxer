#!/usr/bin/env -S uv run --script

# dev-instructions:begin
# Place tests inside this file.
# List the available dev tasks:
#   ./run-tests.py --devmode --help
# Format the code and fix auto-fixable linting issues:
#   ./run-tests.py --devmode fix
# Run the checks, then the tests:
#   ./run-tests.py --devmode validate
# dev-instructions:end

# /// script
# requires-python = ">=3.15"
# dependencies = [
#   "typer",
#   "pytest",
#   "mypy",
#   "ruff",
# ]
# ///

# pyright: reportUnknownMemberType=false, reportUnknownVariableType=false, reportUnknownArgumentType=false

"""Run chosen tests with go test, as task test runs them but without coverage.

It fails unless a test that matches --run passes, which go test doesn't: it
succeeds when nothing matches, and when only a subtest pattern's parent does.
"""

import pathlib
import re
lazy import logging
lazy import os
lazy import shlex
lazy import subprocess
lazy import sys
lazy from collections.abc import Callable, Iterable, Sequence
lazy from typing import Annotated

import pytest
import typer
import typer.testing

SCRIPT_PATH = pathlib.Path(__file__).resolve()

DEV_EPILOG = "Dev tasks: run with --devmode --help as the first argument."

cli = typer.Typer(
    pretty_exceptions_enable=False,
    context_settings={"help_option_names": ["--help", "-h"]},
    epilog=DEV_EPILOG,
)


PASSED = re.compile(r"^ *--- PASS: (\S+)")

# Per package, all repeats together. It ends a hang with its stacks.
GO_TIMEOUT = "20m"

type Pattern = list[list[re.Pattern[str]]]


def parse_pattern(run: str) -> Pattern:
    """Split go test's -run into alternatives of one regexp for each level.

    As testing's splitRegexp does: on | and /, outside brackets and
    parentheses, with whitespace read as _, as in test names. Python reads the
    regexps, and refuses some of the syntax only Go has, such as (?U).
    """
    alternatives: list[list[str]] = [[]]
    brackets = parentheses = 0
    element = ""
    for char in re.findall(r"\\.|.", run, flags=re.DOTALL):
        match char:
            case "[":
                brackets += 1
            case "]":
                brackets = max(0, brackets - 1)
            case "(" if not brackets:
                parentheses += 1
            case ")" if not brackets:
                parentheses -= 1
            case "/" | "|" if not brackets and not parentheses:
                alternatives[-1].append(element)
                element = ""
                if char == "|":
                    alternatives.append([])
                continue
        element += "_" if char.isspace() else char
    alternatives[-1].append(element)
    return [[re.compile(element) for element in levels] for levels in alternatives]


def matches(pattern: Pattern, name: str) -> bool:
    """Whether a test's name matches every level of one of the alternatives."""
    names = name.split("/")
    return any(
        len(names) >= len(levels)
        and all(level.search(part) for level, part in zip(levels, names, strict=False))
        for levels in pattern
    )


def any_passed(pattern: Pattern, output: Iterable[str]) -> bool:
    """Read all of go test -v's output, and say whether a matching test passed."""
    passed = False
    for line in output:
        if (found := PASSED.match(line)) and matches(pattern, found[1]):
            passed = True
    return passed


def go_test_command(
    packages: str, run: str, count: int, failfast: bool, parallel: int
) -> list[str]:
    return [
        "go",
        "test",
        "-v",
        "-race",
        "-shuffle=on",
        f"-timeout={GO_TIMEOUT}",
        f"-parallel={parallel}",
        f"-count={count}",
        f"-failfast={str(failfast).lower()}",
        f"-run={run}",
        *(packages.split() or ["./..."]),
    ]


def default_parallel() -> int:
    """As TEST_PARALLEL in Taskfile.yml."""
    cpus = os.cpu_count() or 1
    return cpus * 4 if os.environ.get("GITHUB_ACTIONS") == "true" else max(1, cpus // 2)


def run_tests(command: Sequence[str], pattern: Pattern) -> int:
    """Run a go test command, passing its output on, and give the exit status."""
    env = dict(os.environ)
    # Task sets it, and the tests must not take it for that of the commands
    # they run.
    env.pop("CHECKMUXER_NAME", None)
    logging.info("running %s", shlex.join(command))

    def echoed(lines: Iterable[str]) -> Iterable[str]:
        for line in lines:
            sys.stdout.write(line)
            sys.stdout.flush()
            yield line

    with subprocess.Popen(
        command,
        env=env,
        stdout=subprocess.PIPE,
        encoding="utf-8",
        errors="replace",
    ) as process:
        assert process.stdout is not None
        passed = any_passed(pattern, echoed(process.stdout))

    if process.returncode:
        return process.returncode
    if passed:
        return 0
    message = (
        "No test passed: there was none to run, --run matched none, or all were skipped"
    )
    if os.environ.get("GITHUB_ACTIONS") == "true":
        print(f"::error::{message}", flush=True)
    else:
        logging.error(message)
    return 1


# Typer drops the app's epilog when there is only one command.
@cli.command(epilog=DEV_EPILOG)
def cli_run(
    packages: Annotated[
        str,
        typer.Option(
            envvar="TEST_PACKAGES", help="Packages, separated by spaces or newlines."
        ),
    ] = "./...",
    run: Annotated[
        str,
        typer.Option(
            envvar="TEST_RUN",
            help="go test's -run: the tests and subtests to run, all when empty.",
        ),
    ] = "",
    count: Annotated[
        int,
        typer.Option(
            envvar="TEST_COUNT",
            min=1,
            help="go test's -count: how many times to run each test.",
        ),
    ] = 1,
    failfast: Annotated[
        bool,
        typer.Option(
            envvar="TEST_FAILFAST",
            help="Stop a package's tests at its first failure.",
        ),
    ] = False,
) -> None:
    """Run chosen tests with go test, failing unless a matching one passes."""
    try:
        pattern = parse_pattern(run)
    except re.error as error:
        raise typer.BadParameter(f"--run {run!r}: {error}") from error
    parallel = default_parallel()
    command = go_test_command(packages, run, count, failfast, parallel)
    raise typer.Exit(run_tests(command, pattern))


def main() -> None:
    setup_logging()
    if sys.argv[1:2] == [DEV_MODE_FLAG]:
        del sys.argv[1]
        try:
            # The flag is stripped above, so tell Click to keep advertising it in
            # usage and error messages instead of a command that cannot be run.
            dev_cli(prog_name=f"{pathlib.Path(sys.argv[0]).name} {DEV_MODE_FLAG}")
        except subprocess.CalledProcessError as error:
            logging.error("dev task failed with return code %d", error.returncode)
            sys.exit(error.returncode)
        return
    cli()


def setup_logging() -> None:
    logging.basicConfig(
        level=(os.environ.get("PYTHON_LOGGING_LEVEL") or "INFO").upper(),
        stream=sys.stderr,
        datefmt="%Y-%m-%dT%H:%M:%S",
        format=(
            "%(asctime)s.%(msecs)03d %(process)d %(thread)d %(levelno)03d:%(levelname)-8s "
            "%(name)-12s %(module)s:%(lineno)s:%(funcName)s %(message)s"
        ),
    )


########################################################################
# embedded tests
########################################################################


@pytest.mark.parametrize(
    ("run", "name", "matched"),
    [
        ("", "TestA", True),
        ("A", "TestA", True),
        ("TestB", "TestA", False),
        ("TestA/sub", "TestA/sub", True),
        ("TestA/nosuch", "TestA", False),
        ("TestA/nosuch|TestNoSuch", "TestA", False),
        ("TestA/nosuch|TestB", "TestB", True),
        ("Test(A|B)", "TestB", True),
        ("TestA[^(]*/nosuch", "TestA", False),
        ("TestA/[)]|sub", "TestA", False),
        ("TestA/two words", "TestA/two_words", True),
        ("TestA//", "TestA/b", False),
        ("TestA/n.$", "TestA/né", True),
    ],
)
def test_matches(run: str, name: str, matched: bool) -> None:
    assert matches(parse_pattern(run), name) is matched


@pytest.mark.parametrize(
    ("packages", "expected"),
    [
        ("./...", ["./..."]),
        (" \n ", ["./..."]),
        ("./a\n./b ./c", ["./a", "./b", "./c"]),
    ],
)
def test_packages(packages: str, expected: list[str]) -> None:
    command = go_test_command(packages, "A|B $x", count=2, failfast=True, parallel=8)
    assert command[-len(expected) - 1 :] == ["-run=A|B $x", *expected]


@pytest.mark.parametrize(
    ("script", "status"),
    [
        ("print('--- PASS: TestA (0s)')", 0),
        ("print('    --- PASS: TestA/sub (0s)')", 0),
        ("print('--- SKIP: TestA (0s)')", 1),
        ("print('ok  pkg [no tests to run]')", 1),
        ("print('--- PASS: TestA (0s)'); raise SystemExit(3)", 3),
    ],
)
def test_exit_status(
    script: str, status: int, capsys: pytest.CaptureFixture[str]
) -> None:
    command = [sys.executable, "-c", script]
    assert run_tests(command, parse_pattern("TestA")) == status
    assert capsys.readouterr().out


def test_go_only_syntax_is_refused() -> None:
    result = typer.testing.CliRunner().invoke(cli, ["--run", "(?U)TestA"])
    assert result.exit_code == 2


########################################################################
# devmode handling
########################################################################

DEV_MODE_FLAG = "--devmode"

# Functions named with this prefix are discovered as dev tasks. Helpers must not
# use it, or they show up as tasks in --help.
DEV_TASK_PREFIX = "dev_task_"

RUFF_TARGET = "--target-version=py315"
RUFF_CHECK_ARGS = [
    "--isolated",
    "--no-cache",
    RUFF_TARGET,
    # Stops directories under the working directory counting as first party.
    "--config=src=[]",
    "--select=E,W,F,I,N,RUF,UP,FA,ANN,PLE,ASYNC,B,S,C4,PT,SLF,FLY,RSE,Q,ISC,PGH,G,DTZ,PLW,BLE,RET,SIM,PIE,PERF,FURB,PTH,ARG,TRY002,TRY201,TRY203,TRY401,COM818,FBT003,TID255",
    "--ignore=E501,E203,E231,E251,UP007,UP045,ANN401,S101,S404,S607,S403,RUF067,S603",
    # Removing an unused import would drop one made for its side effects.
    "--unfixable=F401",
]
RUFF_FORMAT_ARGS = ["--isolated", "--no-cache", RUFF_TARGET]
MYPY_ARGS = [
    # An empty --config-file keeps the settings of a project the script sits
    # in out of the type check, as --isolated does for ruff.
    "--config-file=",
    "--strict",
    "--warn-unreachable",
    "--enable-error-code=deprecated",
    "--enable-error-code=exhaustive-match",
    "--enable-error-code=explicit-override",
    "--enable-error-code=ignore-without-code",
    "--enable-error-code=possibly-undefined",
    "--enable-error-code=redundant-expr",
    "--enable-error-code=truthy-bool",
    "--enable-error-code=unused-awaitable",
]

PYTEST_LOG_FORMAT = r"%(asctime)s %(process)d %(thread)d %(levelno)03d:%(levelname)-8s %(name)-12s %(module)s:%(lineno)s:%(funcName)s %(message)s"
PYTEST_LOG_DATE_FORMAT = r"%Y-%m-%dT%H:%M:%S"


def _devtask_run(args: list[str], cwd: pathlib.Path | None = None) -> None:
    sys.stderr.write(f"+ {shlex.join(args)}\n")
    subprocess.run(args, cwd=cwd, check=True)


def dev_task_check() -> None:
    """Check formatting and linting, then type check with mypy --strict."""
    ruff = [sys.executable, "-P", "-m", "ruff"]
    _devtask_run([*ruff, "format", *RUFF_FORMAT_ARGS, "--check", str(SCRIPT_PATH)])
    _devtask_run([*ruff, "check", *RUFF_CHECK_ARGS, str(SCRIPT_PATH)])
    # mypy searches its working directory for imports.
    _devtask_run(
        [sys.executable, "-P", "-m", "mypy", *MYPY_ARGS, str(SCRIPT_PATH)],
        cwd=SCRIPT_PATH.parent,
    )


def dev_task_fix() -> None:
    """Format the code and fix auto-fixable linting issues."""
    ruff = [sys.executable, "-P", "-m", "ruff"]
    _devtask_run([*ruff, "check", "--fix-only", *RUFF_CHECK_ARGS, str(SCRIPT_PATH)])
    _devtask_run([*ruff, "format", *RUFF_FORMAT_ARGS, str(SCRIPT_PATH)])


def dev_task_test() -> None:
    """Run the tests defined in this file with pytest."""
    _devtask_run(
        [
            sys.executable,
            "-P",
            "-m",
            "pytest",
            # An enclosing project's conftest.py stays out too.
            "--noconftest",
            # An empty config file keeps the settings of a project the script
            # sits in, such as --cov options in its addopts, out of its tests.
            "-c",
            os.devnull,
            f"--rootdir={SCRIPT_PATH.parent}",
            f"--log-format={PYTEST_LOG_FORMAT}",
            f"--log-date-format={PYTEST_LOG_DATE_FORMAT}",
            "--log-level=DEBUG",
            f"--log-cli-format={PYTEST_LOG_FORMAT}",
            f"--log-cli-date-format={PYTEST_LOG_DATE_FORMAT}",
            "--log-cli-level=DEBUG",
            "-vv",
            str(SCRIPT_PATH),
        ]
    )


def dev_task_validate() -> None:
    """Run check, then test."""
    dev_task_check()
    dev_task_test()


def _devtasks() -> dict[str, Callable[[], None]]:
    return {
        name.removeprefix(DEV_TASK_PREFIX): obj
        for name, obj in globals().items()
        if name.startswith(DEV_TASK_PREFIX) and callable(obj)
    }


def _devtask_resolve(name: str) -> Callable[[], None]:
    tasks = _devtasks()
    if (task := tasks.get(name)) is None:
        raise typer.BadParameter(
            f"{name!r} is not a dev task. Valid tasks: {', '.join(tasks)}"
        )
    return task


dev_cli = typer.Typer(
    add_completion=False,
    pretty_exceptions_enable=False,
    context_settings={"help_option_names": ["--help", "-h"]},
    no_args_is_help=True,
)


@dev_cli.command()
def dev_run(
    tasks: Annotated[
        list[str],
        typer.Argument(
            metavar="[" + "|".join(_devtasks()) + "]...",
            help="Dev tasks to run, in order: " + ", ".join(_devtasks()) + ".",
        ),
    ],
) -> None:
    """Run this script's dev tasks, in the order given."""
    # Resolve every name before running anything, so a typo in a later task does
    # not leave earlier ones half-applied.
    resolved = [(name, _devtask_resolve(name)) for name in tasks]
    for name, task in resolved:
        logging.info("running dev task %s", name)
        task()
        logging.info("dev task %s completed successfully", name)


########################################################################
# main entry point
########################################################################

if __name__ == "__main__":
    main()
