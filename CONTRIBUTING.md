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
- `tools/ruleguard/` — checkmuxer's own lint rules, which golangci-lint's
  `gocritic` runs, with their test cases in `testdata/`; a rule that is
  broken on purpose takes a `//nolint:gocritic` that says why.
- `tests/spec/` — the spec tests, with their helpers in
  `tests/support/spec/`.
- `tests/integration/` — the integration tests, against real GitHub, with
  their helpers in `tests/support/integration/`.
- `examples/` — runnable examples for each supported runner, with their
  committed reports; see [`examples/README.md`](examples/README.md).
- `docs/tools/TOOL/code/` — the doc examples, whose regions the code blocks
  of the pages in `docs/tools/` and `docs/integration.md` are copied from,
  between `<!-- snippet: ... -->` and `<!-- endSnippet -->`. Change the code
  here, not on the page, and `task fix`, or `task snippets:fix`, copies it
  in; `task check` fails on a block that doesn't match.
- `tools/snippets/` — the command that copies and checks those blocks.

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
- `task example:go-task:gha:exec -- task validate`: run an example in
  [`examples/`](examples/) against the fake GitHub API, or with `local` in
  place of `gha`, as outside GitHub Actions; see
  [`examples/README.md`](examples/README.md).
- `task test:integration`: run the
  [integration tests](#integration-tests) against real GitHub.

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
