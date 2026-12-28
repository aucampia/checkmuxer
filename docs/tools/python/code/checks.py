# The code docs/tools/python.md shows, between its snippet markers. See
# tasks/doc-examples.yml to run it.
# begin-snippet: wrap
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
        failed |= run_check(name, command) != 0
    return failed
# end-snippet


# begin-snippet: bracket-tee
DOCS: list[Command] = [
    ["uv", "sync", "--group", "docs"],
    ["sphinx-build", "-W", "-b", "html", "docs", "build/html"],
]


def bracketed_check(name: str, commands: list[Command]) -> int:
    subprocess.run(["checkmuxer", "begin", name], check=True)
    exit_code = 0
    with subprocess.Popen(["checkmuxer", "tee", name], stdin=subprocess.PIPE) as tee:
        if tee.stdin is None:
            raise RuntimeError("checkmuxer tee has no stdin")
        try:
            with tee.stdin:
                for command in commands:
                    exit_code = subprocess.run(
                        command, stdout=tee.stdin, stderr=subprocess.STDOUT, check=False
                    ).returncode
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


def docs_tee() -> int:
    return bracketed_check("docs-tee", DOCS)
# end-snippet


# begin-snippet: bracket-fifo
from pathlib import Path


def fifo_path(name: str, stream: str) -> Path:
    result = subprocess.run(["checkmuxer", "fifo", name, stream], check=True, capture_output=True, text=True)
    return Path(result.stdout.strip())


def bracketed_fifo_check(name: str, commands: list[Command]) -> int:
    subprocess.run(["checkmuxer", "begin", "--fifo", name], check=True)
    exit_code = 0
    try:
        with fifo_path(name, "stdout").open("a") as stdout, fifo_path(name, "stderr").open("a") as stderr:
            for command in commands:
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


def docs_fifo() -> int:
    return bracketed_fifo_check("docs-fifo", DOCS)
# end-snippet


# begin-snippet: redirect
import textwrap

DOCS_SCRIPT = textwrap.dedent("""\
    set -Eeuo pipefail
    eval "$(checkmuxer begin --fifo --eval docs-eval)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
""")


def docs_check() -> int:
    return subprocess.run(["bash", "-c", DOCS_SCRIPT], check=False).returncode
# end-snippet


def main() -> int:
    failed = run_checks()
    failed |= docs_tee() != 0
    failed |= docs_fifo() != 0
    failed |= docs_check() != 0
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
