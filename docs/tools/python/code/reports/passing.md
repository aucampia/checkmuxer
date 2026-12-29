# Check runs for `uv run --no-project --python 3.14 checks.py`

What checkmuxer reported to the fake GitHub API while `uv run --no-project --python 3.14 checks.py` ran in
`docs/tools/python/code`, as GitHub would show it. Written by `checkmuxer github fake`;
don't edit it by hand.

The command exited with code 0, and made 7 check runs: ✅ 7 success.

## ✅ docs-fifo

- `id`: *set*
- `name`: `docs-fifo`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: docs-fifo: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].

`output.text`:

```
INFO:root:building the docs
uv sync --group docs: done
sphinx-build -W -b html docs build/html: all checks passed
```


## ✅ docs-tee

- `id`: *set*
- `name`: `docs-tee`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: docs-tee: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].

`output.text`:

```
INFO:root:building the docs
uv sync --group docs: done
sphinx-build -W -b html docs build/html: all checks passed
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


## ✅ workflows

- `id`: *set*
- `name`: `workflows`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: workflows: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration]. No findings.

`output.text`:

The tail of the output:

```
uv sync --group lint: done
checkmuxer: workflows: No findings.
```


## ✅ workflows-fifo

- `id`: *set*
- `name`: `workflows-fifo`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: workflows-fifo: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration]. No findings.

`output.text`:

The tail of the output:

```
uv sync --group lint: done
checkmuxer: workflows-fifo: No findings.
```


## 📋 Step summary

What `checkmuxer finalize` wrote to the job's step summary, its headings a
level down.

### Checks

- ✅ [docs-fifo](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [docs-tee](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [lint](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [test](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [typecheck](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [workflows-fifo](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [workflows](https://github.com/octo/example/runs/[id]): success in [duration]
