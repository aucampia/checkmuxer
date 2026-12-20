#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.14"
# dependencies = []
# ///
"""Every way of using checkmuxer from a Python runner. See ../README.md."""

import subprocess
import sys
import textwrap
from pathlib import Path

type Command = list[str]

DOCS: list[Command] = [
    ["uv", "sync", "--group", "docs"],
    ["sphinx-build", "-W", "-b", "html", "docs", "build/html"],
    ["sphinx-build", "-b", "doctest", "docs", "build/doctest"],
]


def checked(name: str, command: Command) -> Command:
    return ["checkmuxer", "run", "--name", name, "--", *command]


def docs_check() -> int:
    name = "docs"
    subprocess.run(["checkmuxer", "begin", name], check=True)
    with subprocess.Popen(["checkmuxer", "tee", name], stdin=subprocess.PIPE) as tee:
        if tee.stdin is None:
            raise RuntimeError("checkmuxer tee has no stdin")
        exit_code = 0
        try:
            with tee.stdin:
                for command in DOCS:
                    exit_code = subprocess.run(command, stdout=tee.stdin, stderr=subprocess.STDOUT, check=False).returncode
                    if exit_code != 0:
                        break
        except KeyboardInterrupt:
            exit_code = 130
            raise
        except Exception:
            exit_code = 1
            raise
        finally:
            tee.wait()
            subprocess.run(["checkmuxer", "end", name, str(exit_code)], check=True)
    return exit_code


def fifo_path(name: str, stream: str) -> str:
    return subprocess.run(["checkmuxer", "fifo", name, stream], check=True, capture_output=True, text=True).stdout.strip()


def docs_check_fifo() -> int:
    name = "docs-fifo"
    subprocess.run(["checkmuxer", "begin", "--fifo", name], check=True)
    exit_code = 0
    try:
        with Path(fifo_path(name, "stdout")).open("a") as stdout, Path(fifo_path(name, "stderr")).open("a") as stderr:
            for command in DOCS:
                exit_code = subprocess.run(command, stdout=stdout, stderr=stderr, check=False).returncode
                if exit_code != 0:
                    break
    except KeyboardInterrupt:
        exit_code = 130
        raise
    except Exception:
        exit_code = 1
        raise
    finally:
        subprocess.run(["checkmuxer", "end", name, str(exit_code)], check=True)
    return exit_code


DOCS_EVAL_SCRIPT = textwrap.dedent("""\
    set -Eeuo pipefail
    eval "$(checkmuxer begin --fifo --eval docs-eval)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
    sphinx-build -b doctest docs build/doctest
""")


def docs_check_eval() -> int:
    return subprocess.run(["bash", "-c", DOCS_EVAL_SCRIPT], check=False).returncode


def main() -> int:
    checks: list[tuple[str, Command]] = [
        ("lint", ["ruff", "check", "."]),
        ("typecheck", ["mypy", "src"]),
        ("test-unit", ["pytest", "tests/unit"]),
        ("test-integration", ["pytest", "tests/integration"]),
        ("shellcheck", ["bash", "-Eeuo", "pipefail", "-c", "git ls-files '*.sh' | xargs shellcheck --severity=error"]),
    ]
    failed = False
    for name, command in checks:
        failed |= subprocess.run(checked(name, command), check=False).returncode != 0
    for check in [docs_check, docs_check_fifo, docs_check_eval]:
        failed |= check() != 0
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
