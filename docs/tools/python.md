# Python runners

## Summary

A Python script that runs a project's checks with `subprocess` is the tool
here: each check is a command or several the script runs, so all three
[methods](../integration.md) work with it, the last one through a shell.
[`examples/python/`](../../examples/python/) is its example.

## Wrapping a command

The runner is a script that [uv](https://docs.astral.sh/uv/) runs, with its
Python version and dependencies, none here, in its
[inline metadata](https://packaging.python.org/en/latest/specifications/inline-script-metadata/),
so `./checks.py` runs it with nothing installed but uv. It wraps the command
it would run, for example with a `checked` helper:

<!-- example: examples/python/checks.py -->

```python
#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.14"
# dependencies = []
# ///
...
type Command = list[str]
...
def checked(name: str, command: Command) -> Command:
    return ["checkmuxer", "run", "--name", name, "--", *command]
```

- **Benefits**: uv runs the script with no environment to set up, and a
  check is one list.
- **Drawbacks**: none beyond the prefix on each command.

## Bracketing commands

Several commands as one check run `checkmuxer begin` before them and
`checkmuxer end` in a `finally:`, passing the exit code of the command that
failed, or 0, with their output piped into `checkmuxer tee`. A Ctrl-C
passes 130, so the check reports as `cancelled` rather than `success`:

<!-- example: examples/python/checks.py -->

```python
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
        finally:
            tee.wait()
            subprocess.run(["checkmuxer", "end", name, str(exit_code)], check=True)
    return exit_code
```

With FIFOs, the commands write to the files `checkmuxer fifo` names instead,
keeping stdout and stderr apart:

<!-- example: examples/python/checks.py -->

```python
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
```

- **Benefits**: `finally:` makes the `end` after a failure plain.
- **Drawbacks**: the runner pipes or redirects each command's output itself.

## Redirecting a script

`eval` needs a shell, so a Python runner hands bash the script, starting with
`set -Eeuo pipefail`:

<!-- example: examples/python/checks.py -->

```python
def docs_check_eval() -> int:
    script = "set -Eeuo pipefail\n"
    script += 'eval "$(checkmuxer begin --fifo --eval docs-eval)"\n'
    script += "".join(" ".join(command) + "\n" for command in DOCS)
    return subprocess.run(["bash", "-c", script], check=False).returncode
```

- **Benefits**: the shell sets up and ends the check, with nothing to do in
  Python.
- **Drawbacks**: the commands become a shell script, quoted from Python.

## The example

[`examples/python/`](../../examples/python/) runs every check with
`./checks.py`, through uv:

```sh
task example:python:gha:exec -- ./checks.py
```
