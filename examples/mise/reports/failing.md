# Check runs for `env CHECKMUXER_EXAMPLE_FAIL=sphinx-build,zizmor mise run --continue-on-error validate`

What checkmuxer reported to the fake GitHub API while `env CHECKMUXER_EXAMPLE_FAIL=sphinx-build,zizmor mise run --continue-on-error validate` ran in
`examples/mise`, as GitHub would show it. Written by `checkmuxer github fake`;
don't edit it by hand.

The command exited with code 1, and made 11 check runs: ✅ 5 success, ❌ 6 failure.

## ❌ docs

- `id`: *set*
- `name`: `docs`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: failure
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: docs: failure
- `output.annotations`: *not set*

`output.summary`:

Exit code 1 after [duration].

`output.text`:

```
uv sync --group docs: done
sphinx-build: 1 problem found (CHECKMUXER_EXAMPLE_FAIL names sphinx-build)
```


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


## ✅ test-integration

- `id`: *set*
- `name`: `test-integration`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: test-integration: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].

`output.text`:

```
pytest tests/integration: all checks passed
```


## ✅ test-unit

- `id`: *set*
- `name`: `test-unit`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: test-unit: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].

`output.text`:

```
pytest tests/unit: all checks passed
```


## ✅ typecheck

- `id`: *set*
- `name`: `typecheck`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: typecheck: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].

`output.text`:

```
mypy src: all checks passed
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


## 📋 Step summary

What `checkmuxer finalize` wrote to the job's step summary, its headings a
level down.

### Checks

- ✅ [lint](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [shellcheck](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [test-integration](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [test-unit](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [typecheck](https://github.com/octo/example/runs/[id]): success in [duration]
- ❌ [docs-eval](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [docs-fifo](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [docs](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [workflows-eval](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [workflows-fifo](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [workflows](https://github.com/octo/example/runs/[id]): failure in [duration]
