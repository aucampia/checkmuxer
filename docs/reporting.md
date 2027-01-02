# Reporting

checkmuxer reports only when `GITHUB_ACTIONS` is `true`, it has a repository and
a head sha, and it has a token or `CHECKMUXER_DRY_RUN` is true, unless reporting
is turned off. Otherwise the commands run as they would without checkmuxer, so
the same Taskfile works locally, where it
[says nothing](output.md#why-a-check-isnt-reported). A job that can't report
warns why. An API call that fails never fails the job: `run` carries on without
reporting and says so in the job log. That is also what happens on fork PRs:
with `GITHUB_TOKEN` set, reporting is on, GitHub refuses the read-only token,
and checkmuxer warns.

A job that runs the same tasks without wanting checks, such as a release job,
sets `CHECKMUXER_REPORT: false` in its `env:`.

## Environment

The environment it reads:

- `CHECKMUXER_TOKEN`: a token for checkmuxer alone, such as a GitHub App
  installation token.
- `CHECKMUXER_APP_CLIENT_ID` and `CHECKMUXER_APP_PRIVATE_KEY`: a GitHub App's
  credentials, from which checkmuxer mints an installation token when
  `CHECKMUXER_TOKEN` isn't set. Each process that reports mints its own,
  limited to the repository. The key is PEM, and may have its newlines
  written as `\n`. When minting fails, checkmuxer says why in the job log and
  reports with `GITHUB_TOKEN` instead, or doesn't report if that isn't set.
- `GITHUB_TOKEN`: the token used when neither of the above is set, which
  needs `checks: write`, and `security-events: write` for SARIF uploads.
- `GITHUB_ACTIONS`, `GITHUB_REPOSITORY`, `GITHUB_API_URL`,
  `GITHUB_SERVER_URL`, `GITHUB_RUN_ID`, `GITHUB_RUN_ATTEMPT`, `GITHUB_JOB`,
  `GITHUB_REF`, `GITHUB_WORKSPACE`, `GITHUB_STEP_SUMMARY`, `RUNNER_TEMP`: as
  GitHub Actions sets them.
- `CHECKMUXER_HEAD_SHA`: the sha the check runs go on, which is the PR head,
  `github.event.pull_request.head.sha || github.sha`. `GITHUB_SHA` is the
  merge commit on `pull_request`, whose checks the PR doesn't show. One that
  isn't 40 lower case hex digits, such as a short sha, is warned of, and
  reporting is off.
- `CHECKMUXER_STATE_DIR`: the state directory, `${RUNNER_TEMP}/checkmuxer`
  under Actions and `.cache/checkmuxer` otherwise.
  [`--state-dir`](cli.md#the-state-directory) wins over it.
- `CHECKMUXER_SCOPE`: replaces the session id that `begin`, `tee`, `fifo`,
  `findings` and `end` use to find each other.
- `CHECKMUXER_NAMESPACE`: the [namespace](cli.md#the-namespace) every check
  is named in, none by default.
- `CHECKMUXER_NAMESPACE_SEPARATOR`: what goes between the namespace and a
  check's name, `/` by default.
- `CHECKMUXER_DRY_RUN`: when true, logs each API call instead of making it.
- `CHECKMUXER_REPORT`: when false, nothing is reported, as with
  [`--no-report`](cli.md#reporting-options); true by default.
- `CHECKMUXER_VERBOSE`: when true, also says what isn't reported where that is
  expected, as with [`--verbose`](cli.md#reporting-options); false by default.
- `NO_COLOR`, `FORCE_COLOR`: see [Colour](output.md#colour).

## Workflow

A job that reports each step as its own check installs checkmuxer, runs the
tool once, and finalizes. Here mise installs a release:

```yaml
env:
  CHECKMUXER_HEAD_SHA: ${{ github.event.pull_request.head.sha || github.sha }}
jobs:
  validate:
    runs-on: ubuntu-latest
    permissions:
      contents: read
      checks: write
      security-events: write
    steps:
      - uses: actions/checkout@<sha> # vX
      - uses: jdx/mise-action@<sha> # vX, installs checkmuxer from .mise.toml
        with:
          version: vX.Y.Z # of mise
      - run: task validate
        env:
          GITHUB_TOKEN: ${{ github.token }}
      - if: always()
        run: checkmuxer finalize
        env:
          GITHUB_TOKEN: ${{ github.token }}
```

`.mise.toml` pins checkmuxer as
`"github:aucampia/checkmuxer" = "X.Y.Z"`, and
[`installing.md`](installing.md) has other ways to install it. Each check
appears on the PR when it starts. When the tool runs inside a container,
as `docker compose run` does, the `CHECKMUXER_*` and
`GITHUB_*` variables have to be passed into the container, and checkmuxer has to
be installed in the container rather than on the runner.

A repository that doesn't use mise can install checkmuxer with
[the action](installing.md#github-actions), alongside however it installs the
job's other tools, such as `task`:

```yaml
- uses: aucampia/checkmuxer@<sha> # vX.Y.Z
```

With a GitHub App rather than `GITHUB_TOKEN`, register one once per owner and
install it on a repository with
`checkmuxer github app setup --repo OWNER/NAME --apply`, adding
`--owner ORG` for an organization's repositories, and install it on more
repositories with `checkmuxer github app install --repo OWNER/NAME --apply`.
These give each repository the app's variables and its
`CHECKMUXER_APP_PRIVATE_KEY` secret, as [`cli.md`](cli.md#github-app) says.

The job then mints a token for the app in a step of its own, so that the
app's private key, which lasts until it is revoked, isn't passed to the
tools the job runs. Those get a token for the one repository that expires
within the hour. Fork PRs get no secrets, so the step is skipped there, and
checkmuxer reports with `GITHUB_TOKEN`. This repository's own
[`validate.yml`](../.github/workflows/validate.yml) also skips the step on
`main`, [to list the checks in the run's sidebar](decisions.md):

```yaml
    env:
      CHECKMUXER_APP_KEY_SET: ${{ secrets.CHECKMUXER_APP_PRIVATE_KEY != '' }}
    steps:
      - id: app
        if: env.CHECKMUXER_APP_KEY_SET == 'true'
        uses: actions/create-github-app-token@<sha> # vX
        with:
          client-id: ${{ vars.CHECKMUXER_APP_CLIENT_ID }}
          private-key: ${{ secrets.CHECKMUXER_APP_PRIVATE_KEY }}
          permission-checks: write
          permission-security-events: write
      - run: task validate
        env:
          CHECKMUXER_TOKEN: ${{ steps.app.outputs.token }}
          GITHUB_TOKEN: ${{ github.token }}
```

checkmuxer can also mint the token itself from `CHECKMUXER_APP_CLIENT_ID` and
`CHECKMUXER_APP_PRIVATE_KEY`, for a job with no other step to do it, such as
one in a container; every tool in that step can then read the key.

### Matrix jobs and several jobs

GitHub keeps only the check run created last with a name, so matrix legs, or
jobs, that run the same checks replace each other's: a failed `lint` is lost to
a later one that passed. Give each a [namespace](cli.md#the-namespace) of its
own, on the job, so every check in it is named apart:

```yaml
jobs:
  validate:
    strategy:
      matrix:
        os: [ubuntu-latest, macos-latest]
    runs-on: ${{ matrix.os }}
    env:
      CHECKMUXER_NAMESPACE: ${{ matrix.os }}
```

The checks are then `ubuntu-latest/lint` and `macos-latest/lint`, the names
branch protection requires. checkmuxer never picks a namespace itself. Legs
that run at the same time and share a
[state directory](state.md#where-state-lives) also need it to stay out of each
other's state. A name
over 1,024 bytes is warned of: GitHub keeps only that much, so a required check
of the full name never matches.

The namespace is part of the code-scanning category too, followed by `/` in
the id a tool sets itself, whatever the separator. Adding or changing one
leaves each alert open under the old category, even once it is fixed, until
that configuration is deleted on the alert's page, or its analyses through the
API.

A namespace that can't be kept in the state directory, as one too long for a
file name, never fails the job: the check isn't reported, and the command runs.

## Trying it without GitHub

`checkmuxer github fake run` runs a command against a fake GitHub API, so
checkmuxer can be wired into a tool and tried before it reports to GitHub,
and writes a report of the check runs as GitHub would show them;
`checkmuxer github fake serve` keeps the fake running for commands from
another shell. [`cli.md`](cli.md#github-fake-run) has their flags:

```sh
checkmuxer github fake run -- task validate
checkmuxer github fake run --fail 'PATCH check-runs 502 x2' -- task validate
```
