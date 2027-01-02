# Contributing to checkmuxer

How the repository is laid out and how to work in it. What checkmuxer is
and how it is built is in [SPEC.md](./SPEC.md).

## Layout

- `docs/` — reference documentation, one file per topic.
- `.github/workflows/` — CI, which builds checkmuxer from the commit and runs
  `task validate`, each check reporting as a check run of its own through the
  `CM` vars in `Taskfile.yml`, then `checkmuxer finalize`. Its `macos` job runs
  `task test` on macOS too, with its checks in the `macos` namespace.
  `test-chosen.yml` runs
  [chosen tests on another operating system](#testing-on-another-operating-system),
  and [`macos-shell.yml`](.github/workflows/macos-shell.yml) hosts the session
  of [working on macOS](#working-on-macos), both set up by
  [`.github/actions/setup-test/`](.github/actions/setup-test/). `pr-title.yml`
  checks [PR titles](#pull-request-titles), and `release.yml` makes
  [releases](#releases), as `release-please-config.json` configures. The
  release, Renovate and Terraform workflows run only in `aucampia/checkmuxer`.
  `terraform.yml` plans the Terraform on pull requests, and applies `main` on a
  merge that changes the Terraform, its task file or the workflow, or when run
  by hand, and `terraform-refresh.yml` records weekly in the Terraform state
  what changed on GitHub outside Terraform, then fails if `main` and GitHub
  differ; see [infra/tf/README.md](./infra/tf/README.md).
- `action.yml` — the GitHub Action that installs a release, which only passes
  inputs and outputs to `scripts/setup-action.sh`. That script holds the logic,
  so the spec tests cover it, and has to run with bash 3.2, as macOS runners'
  composite steps do.
- `renovate-global.json5` — what [Renovate](https://docs.renovatebot.com/)
  updates, and how. `.github/workflows/renovate.yml` runs it every day.
  It can't lock `codespell`, so its update PR fails `validate` until
  `mise lock pipx:codespell` is run on its branch and committed.
  Updates automerge, except those of Terraform providers, `terraform` and
  `terraform-backend-git`, which run with the admin credential that applies
  `infra/tf/`. Merge those by hand, naming the commit reviewed, since Renovate
  can update the PR after the review, and replacing the commit body, which is
  otherwise the PR's description with its release notes:
  `gh pr merge PR_NUMBER --squash --match-head-commit SHA --body "BODY"`, with
  a body such as `terraform: 1.17.2 -> 1.17.3`.
- `infra/tf/` — the Terraform that manages the GitHub repository, with its
  state in git; see [infra/tf/README.md](./infra/tf/README.md).
- `tasks/` — Taskfiles that `Taskfile.yml` includes.
- `main.go` and `internal/` — the code, with `internal/cli` holding the
  command line.
- `tools/ruleguard/` — checkmuxer's own lint rules, which golangci-lint's
  `gocritic` runs, with their test cases in `cases/`; a rule that is
  broken on purpose takes a `//nolint:gocritic` that says why.
- `scripts/merge-release-pr.py` — what merges the release PR; see
  [Releases](#releases). Its tests are in the file; `task scripts:check`,
  `task scripts:test` and `task scripts:fix` run its dev tasks, and are part
  of `check`, `test` and `fix`.
- `scripts/demo-video.py` — what records the demo video, run by
  `task demo:video`; see [`docs/demo.md`](docs/demo.md). The same
  `task scripts:` tasks cover it.
- `tools/branchcover/` — what measures the [branch coverage](#branch-coverage).
- [`tools/macshell/`](tools/macshell/) — what `task macos:*` runs, here and on
  the runner; see [Working on macOS](#working-on-macos).
- `tools/runtests/` — what `task test:chosen` runs; see
  [Testing on another operating system](#testing-on-another-operating-system).
- `tests/spec/` — the spec tests, with their helpers in
  `tests/support/spec/`, which `internal/cli`'s command tests use too.
- `tests/integration/` — the integration tests, against real GitHub, with
  their helpers in `tests/support/integration/`.
- `examples/` — runnable examples for each supported runner, with their
  committed reports; see [`examples/README.md`](examples/README.md).
- `demo/` — the project for the demo video's PR, laid out as a repository of its
  own, with stand-ins for its tools in `demo/bin/`.
- `docs/tools/TOOL/code/` — the doc examples, whose regions the code blocks
  of the pages in `docs/tools/` and `docs/integration.md` are copied from,
  between `<!-- snippet: ... -->` and `<!-- endSnippet -->`. Change the code
  here, not on the page, and `task fix`, or `task snippets:fix`, copies it
  in; `task check` fails on a block that doesn't match. The README copies
  `demo/Taskfile.yml` the same way.
- `tools/snippets/` — the command that copies and checks those blocks.
- `tools/busybox/` — the Dockerfile that pins the busybox the spec tests run,
  which Renovate updates.

## Setup

Install [mise](https://mise.jdx.dev/), which brings the other tools, and on
macOS a bash and a make newer than those it comes with. Then:

```console
task configure
```

That installs the tools mise pins and the [prek](https://prek.j178.dev/) git
hooks, which run the fixers and the quick static checks on the files a commit
changes, and refuse commit messages that name a coding agent, and pushes of
commits that name one.

## Tasks

Run `task --list` for every task. The everyday ones:

- `task fix`: apply the automatic fixes for what `check` reports.
- `task check`: run every static check without changing files. One of them,
  `renovate:validate`, needs Docker. `goreleaser:check` builds the release
  archives into `.cache/goreleaser/`, with the licences `go-licenses` collects,
  as [`.goreleaser.yaml`](.goreleaser.yaml) configures.
- `task test`: run the tests, writing coverage profiles to
  `.cache/coverage/`: `cover.out` for the code the tests run themselves,
  `spec.out` for the binaries they run (the checkmuxer the spec tests and
  `internal/cli`'s command tests build, and
  `tools/branchcover`'s own), and `merged.out` for both, with the
  [branch coverage](#branch-coverage) counts. It tests every package, or
  those `TEST_PACKAGES` names, separated by spaces. `go test` flags go after
  `--`, as in `task test TEST_PACKAGES=./internal/cli -- -run TestName`; a
  package there is refused, so write a flag's value as `-flag=value`.
  It first runs `task busybox`, or with `VALIDATE_PARALLEL=true` runs it beside
  the builds that come before the tests. That task, on Linux with Docker,
  copies the busybox the spec tests run out of the image
  [`tools/busybox/Dockerfile`](tools/busybox/Dockerfile) pins into
  `.cache/busybox/`, which mise puts on `PATH`. Elsewhere they use a system
  busybox, or are skipped when there is none.
  Without `task test`, run `task busybox` after the pin changes.
  Last it runs `task scripts:test`, the tests of the scripts in `scripts/`.
  `TEST_PARALLEL` sets how many tests of a package run at once: unset, half
  the CPU count, at least 1, and four times it on GitHub Actions.
- `task test:chosen`: run chosen tests with `go test`, without coverage, as in
  `task test:chosen -- -run TestName -count 20`; it fails unless a test that
  matches `-run` passes. Its output is verbose, naming every test. `-packages`,
  `-run`, `-count` and `-failfast`, or `TEST_PACKAGES`, `TEST_RUN`, `TEST_COUNT`
  and `TEST_FAILFAST`, choose what runs.
- `task coverage`: run the tests, then report their statement coverage with
  [go-test-coverage](https://github.com/vladopajic/go-test-coverage), as
  [`.testcoverage.yml`](.testcoverage.yml) configures, and their branch
  coverage with `coverage:branch`. It reports even when the tests fail, and
  fails then too.
- `task coverage:branch`: report the branch coverage of the profile the last
  `task test` wrote, listing each branch never taken. It fails below its
  threshold, 80%, which `BRANCH_REPORT` in [`Taskfile.yml`](Taskfile.yml)
  sets.
- `task validate`: `check`, then `coverage`. It runs no examples, and
  neither does CI.
- `task examples`: run every example in [`examples/`](examples/) whose
  tools are installed, writing its reports to `examples/EXAMPLE/reports/`,
  and fail if any report changed, so the change can be checked and
  committed. Run it before a PR that changes how checks are reported, run
  or named, and after any large change.
- `task doc-examples`: the same for the doc examples in
  `docs/tools/TOOL/code/`, writing their reports to `reports/` there; and
  `task doc-example:go-task:gha:exec -- task docs-tee` runs one, as
  `example:` does.
- `task check:slow`: the slow checks, such as external links.
- `task renovate:dry-run`: log what Renovate would do with the
  `renovate-global.json5` in the working copy. It reads the dependencies from
  the default branch on GitHub.
- `task example:go-task:gha:exec -- task validate`: run an example in
  [`examples/`](examples/) against the fake GitHub API, or with `local` in
  place of `gha`, as outside GitHub Actions; see
  [`examples/README.md`](examples/README.md).
- `task demo:gha:exec`: run [`demo/`](demo/) against the fake GitHub API.
- `task demo:video`: say what recording the demo video would do, and do it with
  `-- --apply`; see [`docs/demo.md`](docs/demo.md).
- `task test:integration`: run the
  [integration tests](#integration-tests) against real GitHub.

## Testing on another operating system

To work on a failure on an operating system other than your own, or to repeat a
flaky test there, run `task test:chosen` on a pushed branch with the
[`Test chosen` workflow](.github/workflows/test-chosen.yml). On your own, run
the task itself. The branch has to have that file, so rebase an older one on
`main` first. It reports no checkmuxer check runs, only GitHub's own for its
job, `chosen-tests`, so `validate.yml`'s `validate` and `macos` jobs remain the
full checks. Its inputs are `os`, `ubuntu-latest` or `macos-latest`, and,
optionally, `packages`, separated by spaces, `run`, `count` and `failfast`.

The checkmuxer the spec tests run is built without coverage there, unlike in
`task test`, so a failure that depends on the coverage build may not show.
`go test` stops a package's tests after 20 minutes, all repeats together, so
keep `count` low enough to finish in that. The whole job, setup included, is
cancelled after 30 minutes, without a hung test's stacks.

```sh
gh workflow run test-chosen.yml --ref BRANCH -f os=macos-latest \
  -f packages=./tests/spec -f run='TestHelpShowsNameAsOptional/tee' -f count=20
gh run list --workflow test-chosen.yml --branch BRANCH
gh run watch RUN_ID
gh run view RUN_ID --log
```

## Working on macOS

The `task macos:*` tasks run commands on a GitHub macOS runner with your local
code, which is quicker than pushing for each try. They need `gh`, signed in to
an account that can run the repository's workflows, and an SSH key of the
`aucampia` GitHub account in your SSH agent: only its keys can connect, so the
tasks are the maintainer's. Others have the
[`Test chosen` workflow](#testing-on-another-operating-system).

```sh
task macos:start                  # queue for a runner early
task -x macos:run -- task test:chosen -- -run TestName -count 20
task macos:watch -- task test     # again on every saved change
task macos:shell                  # a terminal on the Mac
task macos:stop
```

The Mac is an Intel one (`x86_64`), for which a runner often comes in minutes.
The `macos` job's is arm64, which can behave otherwise:
`task macos:start MACOS_ARCH=arm64` starts one of those, though waiting for its
runner can take hours. The other tasks use whichever session is running, unless
given `MACOS_ARCH` too, and `stop` ends them all.

- Every task but `stop` starts a session when none is running, through the
  [`macOS shell` workflow](.github/workflows/macos-shell.yml) on `main`, which
  waits for a runner: minutes, and at times hours. It gives up after 8 runs that
  GitHub drops for want of one, which takes about two hours. Every worktree
  shares the session, and it ends by itself after an hour with nothing running
  and no shell open, and after 6 hours at the latest.
- The Mac gets the working tree as it is, unpushed commits, uncommitted changes
  and new files included, but nothing git ignores. Only what changed is sent.
  The `checkmuxer` of a command is built from it first, and `task macos:shell`
  opens even if that build fails. Each worktree has a directory of its own
  there, whose files are replaced by yours each time.
- The Mac's side of the tasks is `main`'s: the workflow, and the
  `tools/macshell` it builds. A change to them is not tried until it is merged,
  and one to how the two sides talk fails until then.
- A command runs as a step of the `macos` job does, with its tools and
  environment, but for the architecture, and with `checkmuxer` built from your
  code on `PATH`. It is run as it is, without a shell, and gets no input, so use
  `bash -c` for a shell's syntax. It has no terminal either, so what depends on
  one may behave otherwise in `task macos:shell`.
- One command runs at a time. It and every process it started are killed when
  it ends, on Ctrl-C, and when your computer has said nothing for 30 seconds.
- `task` gives its own status for a failed command; `task -x` gives the
  command's.
- `task` reads `{{...}}` in a command as a template of its own. Write each `{{`
  as `{{"{{"}}`, as in `task macos:run -- go list -f '{{"{{"}}.Dir}}' .`.
- The tasks build `tools/macshell` from your code first, so they fail while it,
  or a package of `internal/` it uses, doesn't compile.
- For a flaky test, raise `-count`.

The session goes through [upterm](https://github.com/owenthereal/upterm)'s
public relay, and with it your uncommitted code. Keep the sessions to work on
checkmuxer: GitHub's terms allow its runners for nothing else.

## Pull request titles

A PR's title becomes the subject of its squash commit, from which
[releases](#releases) take their version and notes, so it has to be a
[Conventional Commit](https://www.conventionalcommits.org/), such as
`fix(end): print the output`. The `pr-title` check refuses any other:

- **Type**: one of `build`, `chore`, `ci`, `docs`, `feat`, `fix`, `perf`,
  `refactor`, `revert`, `style` and `test`, in lower case. `feat`, `fix`,
  `perf`, `revert`, `docs` and `refactor` [make a release](#releases), so title
  a change to internal documentation only, such as `AGENTS.md` or
  `CONTRIBUTING.md`, `chore: ...` rather than `docs: ...`.
- **Scope**: optional, in parentheses.
- **Breaking change**: a `!` before the colon.
- **Description**: after a colon and one space.

The check can't tell a wrong type, such as `fix` for a feature. GitHub's revert
button titles a PR `Revert "..."`: retitle it `revert: ...`.

## Releases

[release-please](https://github.com/googleapis/release-please) keeps a release
PR open with the next version and its notes, once a `feat`, `fix`, `perf`,
`revert`, `docs`, `refactor` or breaking change is on `main`. Below `1.0.0`, a
breaking change and `feat` bump the minor version, and the others the patch
version. Merging the release PR, each week or by hand, makes the release: the
[`Release` workflow](.github/workflows/release.yml) tags the merge commit,
builds and attests the assets, and publishes it. A published release's tag and
assets can't be changed; its notes can. Above release-please's notes, the
workflow puts how to install the release, from
[`release-notes-install.md`](.github/release-notes-install.md), with `X.Y.Z`
replaced by the version and `COMMIT_SHA` by the tagged commit; change it and
[docs/installing.md](docs/installing.md) together. `task release:notes` prints
the result; `task --summary release:notes` shows how to try it. release-please
also sets the default version of [`action.yml`](action.yml) to the release's,
so from the release PR's merge until the release is published, the action on
`main` installs a release that doesn't exist yet. The same goes for the
release's tag while the release is a draft, for good if it is given up on.

- **Weekly releases**: every Monday at about 06:17 Oslo time, the
  [`Merge release PR` workflow](.github/workflows/merge-release-pr.yml) merges
  the release PR, once the `Release` workflow and `validate` have passed for the
  newest commit on `main`, and `validate` and `pr-title` for the PR. It waits up
  to 45 minutes for those still running.

  - **Release sooner**: run it, or do the same from a checkout of `main`,
    which makes the same checks and only says what it would do without
    `--apply`, as the workflow does with `dry-run`:

    ```sh
    gh workflow run merge-release-pr.yml
    gh workflow run merge-release-pr.yml -f dry-run=true

    task release:merge
    task release:merge -- --apply
    ```

  - **Hold a release back**: make the release PR a draft, with
    `gh pr ready --undo PR_NUMBER`, and it stays one as release-please updates
    it. Mark it ready, with `gh pr ready PR_NUMBER`, to release again. The
    weekly run still fails, held back or not, when the `Release` workflow failed
    on `main` or an earlier release is still a draft.

  - **A failed run**: its error annotation says why. Fix or re-run the check it
    names, or finish the draft release, as below, then run the workflow again,
    or leave it to the next Monday. Nothing was released, unless it says to
    check whether the release PR was merged.

- **Merging by hand**: only once the `Release` workflow and `validate` have
  passed for the newest commit on `main`. Otherwise a PR merged since the
  release PR was last updated ships without being in the notes or counting
  towards the version, and no later release lists it.

- **Choosing the version**: end the description of a PR merged to `main` with a
  `Release-As: X.Y.Z` footer, and the release PR takes that version. Not one
  with a suffix, such as `-rc.1`: nothing marks a release as a prerelease.

- **A new major version**, from `2.0.0` on: Go needs the module path in `go.mod`
  and the imports to end in `/v2`, and so on, changed before the release PR is
  merged. That is merged weekly without anyone looking, so make the change in
  the PR that brings the new major version, along with the module path in the
  `go` commands of
  [`release-notes-install.md`](.github/release-notes-install.md) and
  [docs/installing.md](docs/installing.md).

- **A failed build**: the release stays a draft, which only those with write
  access see. Re-run the `publish` job, which completes it:

  ```sh
  gh run view RUN_ID --json jobs --jq '.jobs[] | select(.name == "publish").databaseId'
  gh run rerun --job JOB_ID
  ```

  Not all the failed jobs: when `release-please` failed too, after making the
  release, its re-run makes none, and `publish` is skipped.

  A re-run builds the tagged commit again, so a fault in the code or the
  workflow there needs a new version: merge the fix as a `fix:`, or with a
  `Release-As` footer, since a `ci:` or `build:` alone opens no release PR, and
  delete the old draft. Publishing an older release after a newer
  one can mark the older as the latest; put that right with
  `gh release edit vX.Y.Z --latest`, naming the newer one.

- **A draft release, but `publish` skipped**: `release-please` failed before
  reporting the release it made. Delete the draft, keeping its tag, with
  `gh release delete vX.Y.Z`, and re-run the failed jobs, which makes it again.

- **`publish` finds more than one release of the tag**: a later run made another
  draft before the failed one was recovered. Delete all but one of them on the
  repository's releases page, keeping the tag, and re-run the `publish` job.

## Branch coverage

[`tools/branchcover`](tools/branchcover) measures it, over the unit and the
spec tests together: whether each `if`, `switch`, `select` and loop went
each way, whether each condition, those within `&&`, `||` and `!` included, was
both true and false, and whether each value or type of a `case` matched. An `if`
of a single condition counts once, by its condition.

`task test` first has it type-check the packages and plan what to add to count
these, and then builds with it as Go's `-toolexec`, which adds that to the
copies of the sources that `go tool cover` reads. It never changes the sources
themselves, and a source changed after the plan was made fails the build. The
counts it adds are taken out of `cover.out` and `spec.out`, so statement
coverage is as without it. The percentages `go test` itself prints have them in,
and so are lower.

The calls it adds can keep Go from inlining a function, so a test of how much
one allocates, as with `testing.AllocsPerRun`, can fail under `task test` only.

What can go only one way isn't counted: a condition that is a constant, a loop
over a constant, an array or a literal, and what Go doesn't evaluate, such as
the argument of `unsafe.Sizeof`.

It can't tell everything:

- A `case` value whose comparison panics looks as if it matched.
- A loop that always runs for a reason that isn't in its `range`, as in
  `for i := 0; i < 3; i++`, is listed as never skipped.
- Generated files are left out.
- A file for another system, such as `scope_darwin.go` on Linux, isn't
  counted.
- A checkmuxer killed before it exits loses its counts, so what it ran can
  look missed.

## Integration tests

`tests/integration/` runs the `github app` commands against real GitHub, for
what the spec tests' fake can't show, such as whether an organization's
secret reaches a private repository on GitHub Free. Only
`task test:integration` runs them: it sets `CHECKMUXER_TEST_GITHUB=1`,
without which they are skipped, so `task test` never touches GitHub. They
need these variables, set however you like, and stop naming the one missing:

- **`CHECKMUXER_TEST_GITHUB_USER_A`**, **`CHECKMUXER_TEST_GITHUB_USER_B`**:
  two users, both admins of the organization.
- **`CHECKMUXER_TEST_GITHUB_ORG`**: the organization.
- **`CHECKMUXER_TEST_GITHUB_ORG_REPO`**: a repository of the organization.
- **`CHECKMUXER_TEST_GITHUB_USER_REPO`**: a repository of user A.

For example:

```sh
export CHECKMUXER_TEST_GITHUB_USER_A=example-test-a
export CHECKMUXER_TEST_GITHUB_USER_B=example-test-b
export CHECKMUXER_TEST_GITHUB_ORG=example-test
export CHECKMUXER_TEST_GITHUB_ORG_REPO=example-test/test-repo
export CHECKMUXER_TEST_GITHUB_USER_REPO=example-test-a/test-repo
```

Log both users in to gh, adding the scopes the tests need:

```sh
gh auth login --hostname github.com --scopes admin:org,repo,workflow
```

The variables name accounts only: each run gets a user's token with
`gh auth token -u USER` and passes it as `GH_TOKEN`, so no token is written
to a file, and gh's active account isn't switched. Use accounts made for
testing, since the tests change their secrets, variables and workflows.

They keep well below GitHub's
[rate limits](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api)
by pacing every call to GitHub, with the state in a directory of the run,
as `tests/support/integration/pace` does: each `gh` run goes through
`tests/support/integration/ghpace`, a `gh` wrapper first on `PATH`,
checkmuxer's included, and checkmuxer's own calls to the API through a local
proxy it is given as `GITHUB_API_URL`:

- Tests run one at a time, and only one call to GitHub is made at once.
- Each call starts at least two seconds after the last one ended: at most
  30 a minute and 1,800 an hour.
- Before the first test, the run reads each user's `gh api rate_limit`, which
  doesn't count against it, and skips the run, saying why, when fewer than
  1,000 core requests are left.
- A run makes at most 300 calls, so a bug that loops can't run up the
  limits.
- When a call hits a rate limit, the remaining tests are skipped; nothing is
  retried.

Each test removes every secret, variable and workflow file it sets, with
`t.Cleanup`, also when it fails. Steps that need an app registered and
installed, such as polling for the installation, are left to the spec tests,
since registering an app needs a browser.
