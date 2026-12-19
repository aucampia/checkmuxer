# Tools

How to use checkmuxer with each tool that has an example in
[`examples/`](../../examples/), by [wrapping](../integration.md) each command
that should be a check, and the tool's example.

- [**go-task**](go-task.md): wrapping each command, with `defer:` for
  `begin` and `end`.
- [**make**](make.md): wrapping each command, with `.ONESHELL:` for `begin`
  and `end`.
- [**mise**](mise.md): wrapping each command, with the check's name from
  `MISE_TASK_NAME`.
- [**npm**](npm.md): wrapping each command, with the check's name from
  `npm_lifecycle_event`.
- [**Bash scripts**](bash.md): wrapping each command, with `EXIT` traps
  for `begin` and `end`.
- [**Python runners**](python.md): wrapping each command, with `finally:`
  for `begin` and `end`.
