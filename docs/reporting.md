# Reporting

checkmuxer reports only when `GITHUB_ACTIONS` is `true`, it has a repository and
a head sha, and it has a token or `CHECKMUXER_DRY_RUN` is true. Otherwise `run`
runs the command and nothing else, apart from the result line, so the same
Taskfile works locally and on fork PRs, whose token can't write checks. An API
call that fails never fails the job: `run` carries on without reporting and says
so in the job log.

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
  merge commit on `pull_request`, whose checks the PR doesn't show.
- `CHECKMUXER_STATE_DIR`: the state directory, `${RUNNER_TEMP}/checkmuxer`
  under Actions and `.cache/checkmuxer` otherwise.
- `CHECKMUXER_SCOPE`: replaces the session id that `begin`, `tee`, `fifo` and
  `end` use to find each other.
- `CHECKMUXER_DRY_RUN`: when true, logs each API call instead of making it.
- `NO_COLOR`, `FORCE_COLOR`: see [Colour](output.md#colour).
