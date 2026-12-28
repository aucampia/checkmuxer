# Check runs for `./checks.sh`

What checkmuxer reported to the fake GitHub API while `./checks.sh` ran in
`examples/gradle`, as GitHub would show it. Written by `checkmuxer github fake`;
don't edit it by hand.

The command exited with code 0, and made 5 check runs: ✅ 5 success.

## ✅ build

- `id`: *set*
- `name`: `build`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: build: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].
- `output.text`: *not set*


## ✅ checkstyle

- `id`: *set*
- `name`: `checkstyle`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: checkstyle: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration]. No findings.
- `output.text`: *not set*


## ✅ package

- `id`: *set*
- `name`: `package`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: package: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].
- `output.text`: *not set*


## ✅ pmd

- `id`: *set*
- `name`: `pmd`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: pmd: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration]. No findings.
- `output.text`: *not set*


## ✅ test

- `id`: *set*
- `name`: `test`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: test: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].
- `output.text`: *not set*


## 🔍 Code scanning upload from checkstyle

- `commit_sha`: `0000000000000000000000000000000000000000`
- `ref`: `refs/heads/main`
- `checkout_uri`: file://.
- `tool_name`: checkstyle
- `results`: *not set*

## 🔍 Code scanning upload from pmd

- `commit_sha`: `0000000000000000000000000000000000000000`
- `ref`: `refs/heads/main`
- `checkout_uri`: file://.
- `tool_name`: pmd
- `results`: *not set*

## 📋 Step summary

What `checkmuxer finalize` wrote to the job's step summary, its headings a
level down.

### Checks

- ✅ [build](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [checkstyle](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [package](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [pmd](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [test](https://github.com/octo/example/runs/[id]): success in [duration]
