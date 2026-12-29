# Check runs for `env CHECKMUXER_EXAMPLE_FAIL=sphinx-build,zizmor ./checks.sh`

What checkmuxer reported to the fake GitHub API while `env CHECKMUXER_EXAMPLE_FAIL=sphinx-build,zizmor ./checks.sh` ran in
`docs/tools/bash/code`, as GitHub would show it. Written by `checkmuxer github fake`;
don't edit it by hand.

The command exited with code 1, and made 10 check runs: ✅ 3 success, ❌ 7 failure.

## ❌ docs-eval

- `id`: *set*
- `name`: `docs-eval`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: failure
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: docs-eval: failure
- `output.annotations`: *not set*

`output.summary`:

Exit code 1 after [duration].

`output.text`:

```
uv sync --group docs: done
sphinx-build: 1 problem found (CHECKMUXER_EXAMPLE_FAIL names sphinx-build)
```


## ❌ docs-fifo

- `id`: *set*
- `name`: `docs-fifo`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: failure
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: docs-fifo: failure
- `output.annotations`: *not set*

`output.summary`:

Exit code 1 after [duration].

`output.text`:

```
uv sync --group docs: done
sphinx-build: 1 problem found (CHECKMUXER_EXAMPLE_FAIL names sphinx-build)
```


## ❌ docs-tee

- `id`: *set*
- `name`: `docs-tee`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: failure
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: docs-tee: failure
- `output.annotations`: *not set*

`output.summary`:

Exit code 1 after [duration].

`output.text`:

```
uv sync --group docs: done
sphinx-build: 1 problem found (CHECKMUXER_EXAMPLE_FAIL names sphinx-build)
```


## ✅ lint

- `id`: *set*
- `name`: `lint`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: lint: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].

`output.text`:

```
ruff check .: all checks passed
```


## ✅ shellcheck

- `id`: *set*
- `name`: `shellcheck`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: shellcheck: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].

`output.text`:

```
shellcheck --severity=error scripts/build.sh scripts/release.sh: all checks passed
```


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

`output.text`:

```
pytest tests: all checks passed
```


## ❌ workflows

- `id`: *set*
- `name`: `workflows`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: failure
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: workflows: failure
- `output.annotations[]`: failure at `.github/workflows/ci.yml` line 12: action is not pinned to a commit

`output.summary`:

Exit code 1 after [duration]. 1 finding: 1 failure.

`output.text`:

- **failure** `unpinned-uses` .github/workflows/ci.yml:12: action is not pinned to a commit


The tail of the output:

```
uv sync --group lint: done
```


## ❌ workflows-eval

- `id`: *set*
- `name`: `workflows-eval`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: failure
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: workflows-eval: failure
- `output.annotations[]`: failure at `.github/workflows/ci.yml` line 12: action is not pinned to a commit

`output.summary`:

Exit code 1 after [duration]. 1 finding: 1 failure.

`output.text`:

- **failure** `unpinned-uses` .github/workflows/ci.yml:12: action is not pinned to a commit


The tail of the output:

```
uv sync --group lint: done
checkmuxer: workflows-eval: 1 finding: 1 failure.
```


## ❌ workflows-fifo

- `id`: *set*
- `name`: `workflows-fifo`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: failure
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: workflows-fifo: failure
- `output.annotations[]`: failure at `.github/workflows/ci.yml` line 12: action is not pinned to a commit

`output.summary`:

Exit code 1 after [duration]. 1 finding: 1 failure.

`output.text`:

- **failure** `unpinned-uses` .github/workflows/ci.yml:12: action is not pinned to a commit


The tail of the output:

```
uv sync --group lint: done
checkmuxer: workflows-fifo: 1 finding: 1 failure.
```


## ❌ workflows-report

- `id`: *set*
- `name`: `workflows-report`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: failure
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: workflows-report: failure
- `output.annotations[]`: failure at `.github/workflows/ci.yml` line 12: action is not pinned to a commit

`output.summary`:

1 finding: 1 failure.

`output.text`:

- **failure** `unpinned-uses` .github/workflows/ci.yml:12: action is not pinned to a commit


## 📋 Step summary

What `checkmuxer finalize` wrote to the job's step summary, its headings a
level down.

### Checks

- ✅ [lint](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [shellcheck](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [test](https://github.com/octo/example/runs/[id]): success in [duration]
- ❌ [docs-eval](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [docs-fifo](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [docs-tee](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [workflows-eval](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [workflows-fifo](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [workflows-report](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [workflows](https://github.com/octo/example/runs/[id]): failure in [duration]
