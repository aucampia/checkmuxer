# Check runs for `make -s all`

What checkmuxer reported to the fake GitHub API while `make -s all` ran in
`docs/tools/make/code`, as GitHub would show it. Written by `checkmuxer github fake`;
don't edit it by hand.

The command exited with code 0, and made 10 check runs: ✅ 10 success.

## ✅ docs-eval

- `id`: *set*
- `name`: `docs-eval`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: docs-eval: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].

`output.text`:

```
uv sync --group docs: done
sphinx-build -W -b html docs build/html: all checks passed
```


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
uv sync --group docs: done
sphinx-build -W -b html docs build/html: all checks passed
```


## ✅ docs-tee-by-hand

- `id`: *set*
- `name`: `docs-tee-by-hand`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: docs-tee-by-hand: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration].

`output.text`:

```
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
```


## ✅ workflows-eval

- `id`: *set*
- `name`: `workflows-eval`
- `head_sha`: `0000000000000000000000000000000000000000`
- `status`: completed
- `conclusion`: success
- `details_url`: *not set*
- `started_at`: *set*
- `completed_at`: *set*
- `output.title`: workflows-eval: success
- `output.annotations`: *not set*

`output.summary`:

Exit code 0 after [duration]. No findings.

`output.text`:

The tail of the output:

```
uv sync --group lint: done
checkmuxer: workflows-eval: No findings.
```


## 📋 Step summary

What `checkmuxer finalize` wrote to the job's step summary, its headings a
level down.

### Checks

- ✅ [docs-eval](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [docs-fifo](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [docs-tee-by-hand](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [docs-tee](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [lint](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [shellcheck](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [test-integration](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [test-unit](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [workflows-eval](https://github.com/octo/example/runs/[id]): success in [duration]
- ✅ [workflows](https://github.com/octo/example/runs/[id]): success in [duration]
