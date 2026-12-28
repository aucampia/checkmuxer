# Check runs for `env CHECKMUXER_EXAMPLE_FAIL=sphinx-build mise run --continue-on-error all`

What checkmuxer reported to the fake GitHub API while `env CHECKMUXER_EXAMPLE_FAIL=sphinx-build mise run --continue-on-error all` ran in
`docs/tools/mise/code`, as GitHub would show it. Written by `checkmuxer github fake`;
don't edit it by hand.

The command exited with code 1, and made 5 check runs: ✅ 3 success, ❌ 2 failure.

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


## 📋 Step summary

What `checkmuxer finalize` wrote to the job's step summary, its headings a
level down.

### Checks

- ✅ [lint](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [test-integration](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [test-unit](https://github.com/octo/example/runs/[id]): success in [duration]
- ❌ [docs-eval](https://github.com/octo/example/runs/[id]): failure in [duration]
- ❌ [docs-tee](https://github.com/octo/example/runs/[id]): failure in [duration]
