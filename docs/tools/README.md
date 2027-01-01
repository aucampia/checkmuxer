# Tools

How to use checkmuxer with each tool that has an example in
[`examples/`](../../examples/): each of the [methods](../integration.md),
wrapping a command, bracketing commands and redirecting a script, as the tool
uses it, with a link to the tool's example. In a shell, `begin --eval` is the
recommended way to start a check.

- [**go-task**](go-task.md): all three, with `defer:` to end a bracketed
  check.
- [**make**](make.md): all three, the last two under `.ONESHELL:`.
- [**mise**](mise.md): all three, with the check's name passed
  on from `MISE_TASK_NAME`.
- [**npm**](npm.md): wrapping a command and redirecting a script, with the
  check's name passed on from `npm_lifecycle_event`.
- [**Bash scripts**](bash.md): all three, with `--eval` to end a check.
- [**Python**](python.md): all three, with decorators that make a function a
  check, and the redirect done in process.
