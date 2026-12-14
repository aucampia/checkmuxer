# Contributing to checkmuxer

How the repository is laid out and how to work in it. What checkmuxer is
and how it is built is in [SPEC.md](./SPEC.md).

## Layout

- `docs/` — reference documentation, one file per topic.
- `.github/workflows/` — CI, which builds checkmuxer from the commit and runs
  `task validate`, each check reporting as a check run of its own through
  the `CM` vars in `Taskfile.yml`, then `checkmuxer finalize`.
- `infra/tf/` — the Terraform that manages the GitHub repository, with its
  state in git; see [infra/tf/README.md](./infra/tf/README.md).
- `tasks/` — Taskfiles that `Taskfile.yml` includes.
- `main.go` and `internal/` — the code, with `internal/cli` holding the
  command line.
- `tests/spec/` — the spec tests, with their helpers in
  `tests/support/spec/`.
- `examples/` — runnable examples for each supported runner, with their
  committed reports; see [`examples/README.md`](examples/README.md).

## Setup

Install [mise](https://mise.jdx.dev/), which brings the other tools. Then:

```console
task configure
```

That installs the tools mise pins and the [prek](https://prek.j178.dev/) git
hooks, which run the fixers and the quick static checks on the files a commit
changes, and `task validate` on push.

## Tasks

Run `task --list` for every task. The everyday ones:

- `task fix`: apply the automatic fixes for what `check` reports.
- `task check`: run every static check without changing files.
- `task test`: run the tests, writing coverage profiles to
  `.cache/coverage/`, the spec tests' runs of checkmuxer included.
- `task coverage`: run the tests, then report their coverage with
  [go-test-coverage](https://github.com/vladopajic/go-test-coverage), as
  [`.testcoverage.yml`](.testcoverage.yml) configures. It reports even when
  the tests fail, and fails then too.
- `task validate`: `check`, then `coverage`, then check that the examples'
  committed reports are up to date.
- `task check:slow`: the slow checks, such as external links.
- `task example:go-task:gha:exec -- task validate`: run an example in
  [`examples/`](examples/) against the fake GitHub API, or with `local` in
  place of `gha`, as outside GitHub Actions; see
  [`examples/README.md`](examples/README.md).
