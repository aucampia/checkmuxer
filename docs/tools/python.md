# Python

## Summary

A Python script can run a project's checks itself, with `subprocess`, and
report each as a check: all three [methods](../integration.md) work from
Python, the last one by handing the check to bash.

## Integration methods

### Wrapping a command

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
        failed |= run_check(name, command) != 0
    return failed
```
<!-- endSnippet -->

A pipeline goes to bash as one command, as in
`["bash", "-Eeuo", "pipefail", "-c", "git ls-files '*.sh' | xargs shellcheck"]`.

### Bracketing commands

Several commands as one check run `checkmuxer begin` before them and
`checkmuxer end` in a `finally:`, passing the exit code of the command that
failed, or 0. Their output goes to `checkmuxer tee` through one pipe, with
stderr merged into stdout. A Ctrl-C passes 130, so the check reports as
`cancelled` rather than `success`, and any other exception, such as a
command that can't start, passes 1:

<!-- snippet: python/code/checks.py#bracket-tee -->
```python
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
```
<!-- endSnippet -->

With `begin --fifo`, the commands write to the files `checkmuxer fifo` names
instead, which keeps stdout and stderr apart. The files are opened to
append, since outside GitHub Actions they are `/dev/stdout` and
`/dev/stderr`:

<!-- snippet: python/code/checks.py#bracket-fifo -->
```python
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
```
<!-- endSnippet -->

### Redirecting a script

`eval "$(checkmuxer begin --fifo --eval NAME)"` needs a shell, so the check
becomes a bash script, written as a multi-line string, which Python hands to
`bash -c`:

<!-- snippet: python/code/checks.py#redirect -->
```python
import textwrap

DOCS_SCRIPT = textwrap.dedent("""\
    set -Eeuo pipefail
    eval "$(checkmuxer begin --fifo --eval docs-eval)"
    uv sync --group docs
    sphinx-build -W -b html docs build/html
""")


def docs_check() -> int:
    return subprocess.run(["bash", "-c", DOCS_SCRIPT], check=False).returncode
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
