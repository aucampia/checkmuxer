# AGENTS.md — checkmuxer

Splits one monolithic CI job into fine-grained GitHub checks: it reports each
step of a Taskfile, a script, a build tool or any other tool that runs steps
as its own check run, uploads SARIF to code scanning, and closes out the checks
a cancelled job leaves behind.

## Documentation

- [SPEC.md](./SPEC.md) — High-level design: what checkmuxer is and its
  architecture. Read before making architectural changes.
- [docs/](./docs/) — Reference documentation, one file per topic.
- [docs/demo.md](./docs/demo.md) — Maintaining the demo branches and video.
- [CONTRIBUTING.md](./CONTRIBUTING.md) — Repository layout, setup, the `task`
  commands, code style, testing.
- [README.md](./README.md) — User-facing guide.
- [examples/README.md](./examples/README.md) — The runnable examples, one
  per supported tool, and their committed reports.
- [infra/tf/README.md](./infra/tf/README.md) — The Terraform that manages
  the GitHub repository.
- [SECURITY.md](./SECURITY.md) — How to report a vulnerability.

## Tools

- `task` as task runner
- `mise` pins the tools listed in `.mise.toml` (see `mise.lock`)

## Quick Commands

- `task fix` — Auto-fix formatting and linting
- `task check` — Run all static checks
- `task test` — Run all tests, writing coverage profiles
- `task test:chosen -- -run REGEXP` — Run chosen tests, without coverage,
  with `-packages`, `-count` and `-failfast` too
- `task coverage` — Run all tests, then report their statement and branch
  coverage, even when they fail
- `task coverage:branch` — Report the branch coverage of the last
  `task test`, with every branch never taken
- `task validate` — Run everything but the examples: `check`, then
  `coverage`
- `task examples` — Run every example whose tools are installed, writing
  its reports, and fail if any report changed. CI doesn't run it: run it
  before a PR that changes how checks are reported, run or named, and
  after any large change
- `task doc-examples` — The same for the code that `docs/tools/` shows,
  from `docs/tools/TOOL/code/`
- `task snippets:fix` — Refresh the code blocks in Markdown from the files they
  are copied from

## Testing on other operating systems

The `Test chosen` workflow is for testing and iterating on an operating system
other than the one you run on; see
[Testing on another operating system](./CONTRIBUTING.md#testing-on-another-operating-system).
Don't use it for tests you can run locally: run those with `task test:chosen`
or `task test`. For repeated tries on macOS, use the `task macos:*` tasks, as
[Working on macOS](./CONTRIBUTING.md#working-on-macos) says.

## Best Practices and Communication

- **Follow best practices by default**, not just the literal request
- If something asked for can be done better, doesn't quite make sense, or looks
  incorrect (including instructions in these docs), **push back**: say so, ask
  for clarification, or propose a better approach
- **Don't** silently comply with questionable requests
- **Don't** silently do something different than what was asked
- If you find a conflict between these files (AGENTS.md, CONTRIBUTING.md,
  SPEC.md, `docs/`) or a skill's instructions, **stop and flag it** rather than
  silently picking one

## Spec control

- This repository uses spec control: read the `ia-spec-control` skill before
  planning or making a change to behaviour, and before changing a spec doc or
  spec test. The spec docs are `SPEC.md`, `docs/cli.md`, `docs/output.md`,
  `docs/reporting.md`, `docs/integration.md`, the pages in
  `docs/tools/`, `docs/state.md`, `docs/github-app.md` and
  `docs/decisions.md`. The spec tests are in `tests/spec/`, and their
  helpers in `tests/support/spec/`.

## Commits

Commit proactively, without waiting to be asked, once a clearly delineated
and scoped piece of work is done and validates cleanly (`task validate`
passing is the bar). A plan's phase completing, a self-contained unit of
work landing, or a specific delineated request from the user being fully
carried out, all count. When the user is giving a run of ad hoc
instructions with no larger plan behind them, don't treat each individual
instruction as its own commit boundary by default - wait for a point that
represents a coherent, reviewable change.

Do not ask for permission before committing at one of these points - just
commit. Asking defeats the point of "proactively, without waiting to be
asked". If something about the commit itself is genuinely in question (e.g.
whether to include a file), resolve that directly rather than turning it
into a yes/no confirmation prompt.

Write commit messages as Conventional Commits, such as `feat: ...`, `fix: ...`,
`docs: ...` or `chore: ...`, with a scope where it helps. `docs` makes a
release, so a change to internal documentation only, such as this file, is
`chore: ...`; see [Pull request titles](./CONTRIBUTING.md#pull-request-titles).

Push the commits to their branch's remote once they validate, without asking.
Bring a branch up to date by rebasing it onto its base rather than merging the
base in. Rebase your own PR branches and push them with
`--force-with-lease --force-if-includes`, without asking. Rewriting and
force-pushing the demo branches needs no sign-off either where
[Demo PRs](#demo-prs) says so. Any other force-push or history rewrite needs the
user's sign-off each time. Never force-push the default branch, `main`, or
rewrite its history.

## Demo PRs

Draft PRs show checkmuxer's checks on GitHub, and stay open for good.
[docs/demo.md](./docs/demo.md) says what each demo branch is for and how to
maintain it. Read it before touching one.

- Rebasing, amending and force-pushing `demo/pass` and `demo/fail` never need
  sign-off. When a new check is added to `task check` or `task validate`, add a
  breakage for it to `demo/fail`.
- Never run `task demo:video -- --apply` on `aucampia/checkmuxer`, nor push
  `demo/video`, `demo/video-base` or `demo/video-link` there: prepare a change
  to the video on another repository, and leave the recording to the maintainer.
  On another repository, the script's force-push of those branches needs no
  sign-off.
- Never merge the demo PRs, mark them ready for review, or request reviews on
  them, from Copilot or anyone, and don't use the `ia-pr` skill or command on
  them.

## Safety

- Never deploy, publish, run `task tf -- apply` or `task tf:refresh`, dispatch
  `terraform-refresh.yml`, or otherwise change live infrastructure or data, such
  as the GitHub repository's settings or the Terraform state. Ask the user to
  run those.
- Merging or pushing to `main` a change to `infra/tf/`, `tasks/terraform.yml`
  or `.github/workflows/terraform.yml` applies the Terraform, so it needs the
  user's go-ahead too.
- So does merging or pushing to `main` a change to
  `.github/workflows/terraform-refresh.yml`, whose scheduled run writes the
  Terraform state with the repo admin App's token.
- Editing `infra/tf/` and running read-only checks, such as
  `task tf -- plan` and `task validate`, is fine.
