# Tools

How to use checkmuxer with each tool that has an example in
[`examples/`](../../examples/): the ways of
[integrating](../integration.md) that work with it, which suits it best, and
its example.

- [**go-task**](go-task.md): wrapping each command, with `defer:` for
  `begin` and `end`.
- [**make**](make.md): wrapping each command, with `.ONESHELL:` for `begin`
  and `end`.
- [**mise**](mise.md): wrapping each command, with the check's name from
  `MISE_TASK_NAME`.
- [**npm**](npm.md): wrapping each command, with the check's name from
  `npm_lifecycle_event`.
- [**Shell scripts**](shell.md): wrapping each command, with `EXIT` traps
  for `begin` and `end`.
- [**Python runners**](python.md): wrapping each command, with `finally:`
  for `begin` and `end`.
