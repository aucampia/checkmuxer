# Python runners

## Summary

A Python script that runs a project's checks with `subprocess` is the tool
here: each check is a command or several the script runs, so wrapping each
command suits it best. [`examples/python/`](../../examples/python/) is its
example.

## Wrapping each command

A Python runner wraps the command it would run, for example with a
`checked` helper:

<!-- example: examples/python/checks.py -->

```python
def checked(name: str, command: list[str]) -> list[str]:
    return ["checkmuxer", "run", "--name", name, "--", *command]
```

Several commands as one check run `checkmuxer begin` before them and
`checkmuxer end` in a `finally:`, passing the exit code of the command that
failed, or 0, with their output piped into `checkmuxer tee`. A Ctrl-C
passes 130, so the check reports as `cancelled` rather than `success`:

<!-- example: examples/python/checks.py -->

```python
def docs_check() -> int:
    name = "docs"
    subprocess.run(["checkmuxer", "begin", name], check=True)
    tee = subprocess.Popen(["checkmuxer", "tee", name], stdin=subprocess.PIPE)
    exit_code = 0
    try:
        for command in DOCS:
            exit_code = subprocess.run(command, stdout=tee.stdin, stderr=subprocess.STDOUT).returncode
            if exit_code != 0:
                break
    except KeyboardInterrupt:
        exit_code = 130
        raise
    finally:
        tee.stdin.close()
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
        with open(fifo_path(name, "stdout"), "a") as stdout, open(fifo_path(name, "stderr"), "a") as stderr:
            for command in DOCS:
                exit_code = subprocess.run(command, stdout=stdout, stderr=stderr).returncode
```

The `eval` form needs a shell, so a Python runner hands it the script.

- **Benefits**: exact status and output per check; `finally:` makes the
  `end` after a failure plain.
- **Drawbacks**: the runner pipes or redirects each command's output
  itself.
- **Each step passes or fails as its own check**: exactly.
- **Each check's details and output**: exactly.

## Methods that don't work

As for [shell scripts](shell.md#methods-that-dont-work), a runner written
for checkmuxer calls it directly, which is exact, so the ways that read what
a tool says about its own steps would only add a step.

## The example

[`examples/python/`](../../examples/python/) runs every check with
`checks.py`:

```sh
task example:python:gha:exec -- python3 checks.py
```
