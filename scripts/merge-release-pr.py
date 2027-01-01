#!/usr/bin/env -S uv run --script

# dev-instructions:begin
# Place tests inside this file.
# List the available dev tasks:
#   ./merge-release-pr.py --devmode --help
# Format the code and fix auto-fixable linting issues:
#   ./merge-release-pr.py --devmode fix
# Run the checks, then the tests:
#   ./merge-release-pr.py --devmode validate
# dev-instructions:end

# /// script
# requires-python = ">=3.15"
# dependencies = [
#   "typer>=0.35.0,<0.36.0",
#   "httpx>=0.29.0,<0.30.0",
#   "stamina>=26.1.0,<27.0.0",
#   "pydantic>=2.13.0,<3.0.0",
#   "pytest",
#   "mypy",
#   "ruff",
# ]
#
# [tool.uv]
# exclude-newer = "3 days"
# ///

# pyright: reportUnknownMemberType=false, reportUnknownVariableType=false, reportUnknownArgumentType=false

"""Release a repository by merging its release-please pull request.

It merges only once the release workflow and the checks of the default branch's
newest commit, and those of the pull request, have passed, waiting for those
still running. It passes without merging when no release pull request is open or
it is a draft, and fails when a run failed or a release is still a draft.
Without --apply it only says what it would do.

The token in APP_TOKEN merges and lists draft releases, and that in
ACTIONS_TOKEN reads workflow runs.
"""

import pathlib
import time
lazy import logging
lazy import os
lazy import shlex
lazy import subprocess
lazy import sys
lazy from collections.abc import Callable, Iterator
lazy from typing import Annotated, Any

import pydantic
import pytest
import typer
import typer.testing
lazy import httpx
lazy import stamina

SCRIPT_PATH = pathlib.Path(__file__).resolve()

DEV_EPILOG = "Dev tasks: run with --devmode --help as the first argument."

# Without no_args_is_help, as the environment can give every option.
cli = typer.Typer(
    pretty_exceptions_enable=False,
    context_settings={"help_option_names": ["--help", "-h"]},
    epilog=DEV_EPILOG,
)


class BlockedError(Exception):
    """Why nothing can be released."""


class MergeUnknownError(Exception):
    """A merge without a clear answer, so it may or may not have happened."""


class Repository(pydantic.BaseModel):
    full_name: str


class Run(pydantic.BaseModel):
    status: str
    conclusion: str | None = None
    html_url: str
    head_repository: Repository | None = None


class Runs(pydantic.BaseModel):
    workflow_runs: list[Run]


class Release(pydantic.BaseModel):
    tag_name: str
    draft: bool


class User(pydantic.BaseModel):
    login: str


class Head(pydantic.BaseModel):
    sha: str
    repo: Repository | None = None


class PullRequest(pydantic.BaseModel):
    number: int
    draft: bool
    user: User
    head: Head


class Commit(pydantic.BaseModel):
    sha: str


class Config(pydantic.BaseModel):
    repository: str
    app_slug: str
    branch: str
    release_branch: str
    release_check: str
    main_checks: list[str]
    pr_checks: list[str]
    apply: bool
    wait: float
    poll: float


MAX_RETRY_AFTER = 300
NO_RUN = " (no run yet)"


def is_transient(error: BaseException) -> bool | float:
    """Whether a read is worth making again, and after how long, if GitHub said."""
    if isinstance(error, httpx.TransportError):
        return True
    if not isinstance(error, httpx.HTTPStatusError):
        return False
    response = error.response
    limited = response.status_code in (403, 429)
    if limited and (after := response.headers.get("retry-after", "")).isdigit():
        # Longer than this would outlast the job.
        return float(after) if float(after) <= MAX_RETRY_AFTER else False
    return response.status_code == 429 or response.status_code >= 500


def annotate(level: str, message: str) -> None:
    """Print a message, under GitHub Actions as an annotation."""
    if os.environ.get("GITHUB_ACTIONS") == "true":
        # An annotation ends at a newline.
        escaped = message.replace("%", "%25").replace("\r", "%0D")
        print(f"::{level}::" + escaped.replace("\n", "%0A"), flush=True)
    else:
        print(f"{level}: {message}", flush=True)


class Merger:
    def __init__(
        self, config: Config, app: httpx.Client, actions: httpx.Client
    ) -> None:
        self.config = config
        self.app = app
        self.actions = actions
        self.base = f"/repos/{config.repository}"
        self.deadline = time.monotonic() + config.wait

    def get(self, client: httpx.Client, url: str, **params: Any) -> httpx.Response:
        def once() -> httpx.Response:
            return client.get(url, params=params or None).raise_for_status()

        # Past stamina's 45s default, which would skip a longer retry-after, but
        # not so far past the deadline that the job is cancelled.
        last = self.deadline + MAX_RETRY_AFTER + 30
        timeout = max(45.0, last - time.monotonic())
        return stamina.retry(on=is_transient, attempts=5, timeout=timeout)(once)()

    def pages(self, url: str) -> Iterator[Any]:
        response = self.get(self.app, url, per_page=100)
        yield from response.json()
        while following := response.links.get("next"):
            response = self.get(self.app, following["url"])
            yield from response.json()

    def head_sha(self) -> str:
        url = f"{self.base}/commits/{self.config.branch}"
        return Commit.model_validate_json(self.get(self.app, url).content).sha

    def moved(self, event: str, sha: str) -> bool:
        """Whether the branch, or the pull request, is no longer at the commit."""
        if event == "push":
            return self.head_sha() != sha
        pr = self.release_pr()
        return pr is None or pr.head.sha != sha

    def pending(self, checks: list[tuple[str, str, str, str]]) -> list[str]:
        """The names of the checks that haven't finished; raises when one failed.

        Each check is its name, workflow file, event and commit. A run that
        hasn't started yet hasn't finished.
        """
        pending = []
        for name, workflow, event, sha in checks:
            url = f"{self.base}/actions/workflows/{workflow}/runs"
            response = self.get(
                self.actions, url, event=event, head_sha=sha, per_page=100
            )
            runs = Runs.model_validate_json(response.content).workflow_runs
            # Newest first; a fork's run of the same commit doesn't count.
            run = next(
                (
                    run
                    for run in runs
                    if run.head_repository
                    and run.head_repository.full_name == self.config.repository
                ),
                None,
            )
            if run is None:
                pending.append(f"{name}{NO_RUN}")
            elif run.status != "completed":
                pending.append(name)
            elif run.conclusion == "cancelled" and self.moved(event, sha):
                # A newer commit's run took its place; look at that one next.
                pending.append(name)
            elif run.conclusion != "success":
                raise BlockedError(
                    f"{name} didn't pass, see {run.html_url}."
                    " Fix or re-run it, then run this again."
                )
        return pending

    def require_no_draft_release(self) -> None:
        releases = map(Release.model_validate, self.pages(f"{self.base}/releases"))
        if drafts := [release.tag_name for release in releases if release.draft]:
            raise BlockedError(
                f"the release {', '.join(drafts)} is still a draft."
                " Finish it, then run this again."
            )

    def release_pr(self) -> PullRequest | None:
        """The open release pull request.

        Only this repository's branch and the release App's pull request count:
        anyone can open one from a fork's branch of that name.
        """
        owner = self.config.repository.split("/")[0]
        response = self.get(
            self.app,
            f"{self.base}/pulls",
            state="open",
            base=self.config.branch,
            head=f"{owner}:{self.config.release_branch}",
        )
        ours = [
            pr
            for pr in map(PullRequest.model_validate, response.json())
            if pr.head.repo and pr.head.repo.full_name == self.config.repository
        ]
        author = f"{self.config.app_slug}[bot]"
        found = [pr for pr in ours if pr.user.login == author]
        if ours and not found:
            # A wrong slug would otherwise look like nothing to release.
            annotate(
                "warning",
                f"Ignoring pull request #{ours[0].number} on the release branch:"
                f" it is by {ours[0].user.login}, not by {author}.",
            )
        if len(found) > 1:
            raise BlockedError(
                f"{len(found)} release pull requests are open;"
                " close all but one, then run this again."
            )
        return found[0] if found else None

    def attempt(self) -> list[str] | None:
        """Look once: None when there is nothing left to do, else what to wait for."""
        config = self.config
        sha = self.head_sha()
        # First: until the release run has passed, the release pull request may
        # not be open or up to date yet, and a release being published is still
        # a draft.
        release = f"{config.release_check} on {config.branch}"
        if pending := self.pending([(release, config.release_check, "push", sha)]):
            return pending
        self.require_no_draft_release()

        pr = self.release_pr()
        if pr is None:
            annotate("notice", "No release pull request is open: nothing to release.")
            return None
        if pr.draft:
            annotate(
                "notice",
                f"Release pull request #{pr.number} is a draft, so it is held back.",
            )
            return None

        checks = [
            (f"{check} on {config.branch}", check, "push", sha)
            for check in config.main_checks
        ] + [
            (f"{check} on #{pr.number}", check, "pull_request", pr.head.sha)
            for check in config.pr_checks
        ]
        if pending := self.pending(checks):
            return pending
        # Right before merging, since the branch can have moved; the merge
        # itself checks the pull request's head.
        if self.head_sha() != sha:
            return [f"the newest commit of {config.branch}, as it moved"]
        self.merge(pr)
        return None

    def merge(self, pr: PullRequest) -> None:
        if not self.config.apply:
            annotate(
                "notice",
                f"Would merge release pull request #{pr.number}; run with --apply.",
            )
            return
        # Not retried: a merge that got through would then look refused.
        try:
            response = self.app.put(
                f"{self.base}/pulls/{pr.number}/merge",
                json={"sha": pr.head.sha, "merge_method": "squash"},
            )
        except httpx.RequestError as error:
            raise MergeUnknownError(
                f"No answer to merging release pull request #{pr.number}: {error}."
                " Check whether it was merged."
            ) from error
        if response.is_server_error:
            raise MergeUnknownError(
                f"Merging release pull request #{pr.number} got"
                f" {response.status_code}. Check whether it was merged."
            )
        if not response.is_success:
            raise BlockedError(
                f"GitHub refused to merge release pull request #{pr.number}:"
                f" {response.status_code} {response.text}"
            )
        annotate("notice", f"Merged release pull request #{pr.number}.")

    def run(self) -> None:
        while (pending := self.attempt()) is not None:
            waiting = ", ".join(pending)
            if time.monotonic() >= self.deadline:
                advice = " Run this again once that has passed."
                if NO_RUN in waiting:
                    advice += (
                        " A commit that skips CI, or a pull request with conflicts,"
                        " never gets a run: push a commit that does."
                    )
                raise BlockedError(
                    f"still waiting after {self.config.wait:g}s for {waiting}.{advice}"
                )
            print(f"Waiting for {waiting}", flush=True)
            time.sleep(self.config.poll)


def client(
    api_url: str, token: str, transport: httpx.BaseTransport | None = None
) -> httpx.Client:
    return httpx.Client(
        base_url=api_url,
        transport=transport,
        timeout=30,
        headers={
            "Accept": "application/vnd.github+json",
            "Authorization": f"Bearer {token}",
            "X-GitHub-Api-Version": "2022-11-28",
        },
    )


def release(config: Config, app: httpx.Client, actions: httpx.Client) -> int:
    """Merge the release pull request and give the exit code."""
    try:
        Merger(config, app, actions).run()
    except MergeUnknownError as error:
        annotate("error", str(error))
        return 1
    # ValueError: an answer that isn't the JSON expected.
    except (BlockedError, httpx.HTTPError, ValueError) as error:
        annotate("error", f"Nothing was released: {error}")
        return 1
    return 0


# Typer drops the app's epilog when there is only one command.
@cli.command(epilog=DEV_EPILOG)
def cli_run(
    repository: Annotated[
        str, typer.Option(envvar="GITHUB_REPOSITORY", help="OWNER/NAME.")
    ],
    app_slug: Annotated[
        str,
        typer.Option(
            envvar="APP_SLUG", help="The App that opens the release pull request."
        ),
    ],
    app_token: Annotated[str, typer.Option(envvar="APP_TOKEN", show_envvar=True)],
    actions_token: Annotated[
        str, typer.Option(envvar="ACTIONS_TOKEN", show_envvar=True)
    ],
    api_url: Annotated[
        str, typer.Option(envvar="GITHUB_API_URL")
    ] = "https://api.github.com",
    branch: Annotated[str, typer.Option(help="The branch releases are from.")] = "main",
    release_branch: str = "release-please--branches--main",
    release_check: Annotated[
        str, typer.Option(help="The release workflow's file, judged first.")
    ] = "release.yml",
    main_check: Annotated[
        list[str] | None,
        typer.Option(help="A workflow that has to pass on the branch (validate.yml)."),
    ] = None,
    pr_check: Annotated[
        list[str] | None,
        typer.Option(
            help="A workflow that has to pass on the pull request"
            " (validate.yml, pr-title.yml)."
        ),
    ] = None,
    apply: Annotated[bool, typer.Option(help="Merge, rather than only say.")] = False,
    wait: Annotated[float, typer.Option(help="Seconds to wait for runs.")] = 2700,
    poll: Annotated[float, typer.Option(help="Seconds between looks.")] = 30,
    verbose: Annotated[bool, typer.Option("--verbose", "-v")] = False,
) -> None:
    """Merge the release pull request once everything has passed."""
    if verbose:
        logging.root.propagate = True
        logging.root.setLevel(logging.DEBUG)
    else:
        # It logs every request at INFO.
        logging.getLogger("httpx").setLevel(logging.WARNING)
    config = Config(
        repository=repository,
        app_slug=app_slug,
        branch=branch,
        release_branch=release_branch,
        release_check=release_check,
        main_checks=main_check or ["validate.yml"],
        pr_checks=pr_check or ["validate.yml", "pr-title.yml"],
        apply=apply,
        wait=wait,
        poll=poll,
    )
    with client(api_url, app_token) as app, client(api_url, actions_token) as actions:
        raise typer.Exit(release(config, app, actions))


def main() -> None:
    setup_logging()
    if sys.argv[1:2] == [DEV_MODE_FLAG]:
        del sys.argv[1]
        try:
            # The flag is stripped above, so tell Click to keep advertising it in
            # usage and error messages instead of a command that cannot be run.
            dev_cli(prog_name=f"{pathlib.Path(sys.argv[0]).name} {DEV_MODE_FLAG}")
        except subprocess.CalledProcessError as error:
            logging.error("dev task failed with return code %d", error.returncode)
            sys.exit(error.returncode)
        return
    cli()


def setup_logging() -> None:
    logging.basicConfig(
        level=(os.environ.get("PYTHON_LOGGING_LEVEL") or "INFO").upper(),
        stream=sys.stderr,
        datefmt="%Y-%m-%dT%H:%M:%S",
        format=(
            "%(asctime)s.%(msecs)03d %(process)d %(thread)d %(levelno)03d:%(levelname)-8s "
            "%(name)-12s %(module)s:%(lineno)s:%(funcName)s %(message)s"
        ),
    )


########################################################################
# embedded tests
########################################################################

REPOSITORY = "octo/app"


def a_pr(
    number: int = 7,
    *,
    draft: bool = False,
    repo: str = REPOSITORY,
    login: str = "releaser[bot]",
) -> dict[str, Any]:
    head: dict[str, Any] = {"sha": "head", "repo": {"full_name": repo}}
    return {"number": number, "draft": draft, "user": {"login": login}, "head": head}


class FakeGitHub:
    """Answers what the script asks. A list is answered one value a call, the
    last one from then on.
    """

    def __init__(
        self,
        *,
        pulls: list[dict[str, Any]] | None = None,
        runs: dict[str, list[str]] | None = None,
        drafts: list[str] | None = None,
        shas: list[str] | None = None,
        heads: list[str] | None = None,
        broken: str = "",
        status: int = 422,
    ) -> None:
        self.pulls = pulls or []
        # "release.yml push": each a conclusion, "" unfinished, "none" no run.
        self.runs = runs or {}
        self.drafts = drafts or []
        self.shas = shas or ["main"]
        self.heads = heads or ["head"]
        self.broken = broken
        self.status = status
        self.merged: list[tuple[str, bytes]] = []
        self.calls: dict[str, int] = {}

    def next(self, key: str, values: list[str]) -> str:
        count = self.calls.get(key, 0)
        self.calls[key] = count + 1
        return values[min(count, len(values) - 1)]

    def __call__(self, request: httpx.Request) -> httpx.Response:
        path = request.url.path.removeprefix(f"/repos/{REPOSITORY}/")
        if self.broken and self.broken in f"{request.method} {path}":
            return httpx.Response(self.status, text="rule violations\nno")
        if request.method == "PUT":
            self.merged.append((path, request.content))
            return httpx.Response(200, json={"merged": True})
        if path == "commits/main":
            return httpx.Response(200, json={"sha": self.next(path, self.shas)})
        if path.startswith("actions/workflows/"):
            key = f"{path.split('/')[2]} {request.url.params['event']}"
            fork: dict[str, Any] = {
                "status": "completed",
                "conclusion": "failure",
                "html_url": "https://fork",
                "head_repository": {"full_name": "fork/app"},
            }
            runs = [fork]
            conclusion = self.next(key, self.runs.get(key, ["success"]))
            if conclusion != "none":
                runs.append(
                    {
                        "status": "completed" if conclusion else "in_progress",
                        "conclusion": conclusion or None,
                        "html_url": "https://run",
                        "head_repository": {"full_name": REPOSITORY},
                    }
                )
            return httpx.Response(200, json={"workflow_runs": runs})
        if path == "releases" and "page" not in request.url.params:
            # The drafts are on the second page.
            link = f'<{request.url.copy_merge_params({"page": 2})}>; rel="next"'
            published = [{"tag_name": "v1.0.0", "draft": False}]
            return httpx.Response(200, json=published, headers={"link": link})
        if path == "releases":
            drafts = [{"tag_name": tag, "draft": True} for tag in self.drafts]
            return httpx.Response(200, json=drafts)
        if path == "pulls":
            sha = self.next(path, self.heads)
            pulls = [{**pr, "head": {**pr["head"], "sha": sha}} for pr in self.pulls]
            return httpx.Response(200, json=pulls)
        return httpx.Response(404)


def a_config(*, apply: bool = True, wait: float = 60) -> Config:
    return Config(
        repository=REPOSITORY,
        app_slug="releaser",
        branch="main",
        release_branch="release-please--branches--main",
        release_check="release.yml",
        main_checks=["validate.yml"],
        pr_checks=["validate.yml", "pr-title.yml"],
        apply=apply,
        wait=wait,
        poll=0,
    )


def run_fake(
    fake: FakeGitHub, *, apply: bool = True, wait: float = 60
) -> tuple[int, list[tuple[str, bytes]]]:
    config = a_config(apply=apply, wait=wait)
    stamina.set_testing(True, attempts=2)
    try:
        transport = httpx.MockTransport(fake)
        with client("https://api.example", "token", transport) as github:
            return release(config, github, github), fake.merged
    finally:
        stamina.set_testing(False)


MERGE = [("pulls/7/merge", b'{"sha":"head","merge_method":"squash"}')]


@pytest.mark.parametrize(
    ("fake", "code", "says", "merged"),
    [
        (FakeGitHub(pulls=[a_pr()]), 0, "Merged release pull request #7", MERGE),
        (FakeGitHub(), 0, "nothing to release", []),
        (
            FakeGitHub(
                pulls=[a_pr(1, repo="fork/app"), a_pr(2, login="someone")],
            ),
            0,
            "nothing to release",
            [],
        ),
        (
            FakeGitHub(pulls=[a_pr(), a_pr()]),
            1,
            "2 release pull requests are open",
            [],
        ),
        (FakeGitHub(pulls=[a_pr(draft=True)]), 0, "#7 is a draft", []),
        (
            FakeGitHub(runs={"release.yml push": ["failure"]}),
            1,
            "release.yml on main didn't pass, see https://run.",
            [],
        ),
        (
            FakeGitHub(
                pulls=[a_pr()], runs={"release.yml push": ["none", "", "success"]}
            ),
            0,
            "Waiting for release.yml on main",
            MERGE,
        ),
        (
            FakeGitHub(drafts=["v1.1.0", "v1.2.0"]),
            1,
            "the release v1.1.0, v1.2.0 is still a draft",
            [],
        ),
        (
            FakeGitHub(pulls=[a_pr()], runs={"validate.yml push": ["failure"]}),
            1,
            "validate.yml on main didn't pass",
            [],
        ),
        (
            FakeGitHub(pulls=[a_pr()], runs={"validate.yml pull_request": ["failure"]}),
            1,
            "validate.yml on #7 didn't pass",
            [],
        ),
        (
            FakeGitHub(
                pulls=[a_pr()], runs={"pr-title.yml pull_request": ["cancelled"]}
            ),
            1,
            "pr-title.yml on #7 didn't pass",
            [],
        ),
        (
            FakeGitHub(pulls=[a_pr()], shas=["one", "two"]),
            0,
            "the newest commit of main, as it moved",
            MERGE,
        ),
        (
            FakeGitHub(
                pulls=[a_pr()],
                runs={"validate.yml push": ["cancelled", "success"]},
                shas=["one", "two"],
            ),
            0,
            "Waiting for validate.yml on main",
            MERGE,
        ),
        (
            FakeGitHub(
                pulls=[a_pr()],
                runs={"pr-title.yml pull_request": ["cancelled", "success"]},
                heads=["old", "head"],
            ),
            0,
            "Waiting for pr-title.yml on #7",
            MERGE,
        ),
        (FakeGitHub(pulls=[a_pr()], broken="PUT "), 1, "violations%0Ano", []),
        (FakeGitHub(broken="commits/"), 1, "422", []),
        (FakeGitHub(broken="commits/", status=502), 1, "502", []),
    ],
)
def test_release(
    fake: FakeGitHub,
    code: int,
    says: str,
    merged: list[tuple[str, bytes]],
    capsys: pytest.CaptureFixture[str],
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setenv("GITHUB_ACTIONS", "true")
    assert run_fake(fake) == (code, merged)
    assert says in capsys.readouterr().out


def test_long_retry_after_is_waited_out(monkeypatch: pytest.MonkeyPatch) -> None:
    waits: list[float] = []
    monkeypatch.setattr(time, "sleep", waits.append)
    fake = FakeGitHub(pulls=[a_pr()])
    limited = [httpx.Response(429, headers={"retry-after": "60"})]

    def handler(request: httpx.Request) -> httpx.Response:
        return limited.pop() if limited else fake(request)

    with client("https://api.example", "t", httpx.MockTransport(handler)) as github:
        assert release(a_config(), github, github) == 0
    assert waits == [60.0]


def test_merge_without_an_answer(capsys: pytest.CaptureFixture[str]) -> None:
    fake = FakeGitHub(pulls=[a_pr()])

    def handler(request: httpx.Request) -> httpx.Response:
        if request.method == "PUT":
            raise httpx.ReadTimeout("timed out")
        return fake(request)

    with client("https://api.example", "t", httpx.MockTransport(handler)) as github:
        assert release(a_config(), github, github) == 1
    says = capsys.readouterr().out
    assert "Check whether it was merged" in says
    assert "Nothing was released" not in says


def test_merge_answered_with_a_server_error(
    capsys: pytest.CaptureFixture[str],
) -> None:
    fake = FakeGitHub(pulls=[a_pr()], broken="PUT ", status=502)
    code, _ = run_fake(fake)
    assert code == 1
    says = capsys.readouterr().out
    assert "Check whether it was merged" in says
    assert "Nothing was released" not in says


def test_answer_that_is_not_json(capsys: pytest.CaptureFixture[str]) -> None:
    fake = FakeGitHub(broken="GET releases", status=200)
    code, _ = run_fake(fake)
    assert code == 1
    assert "Nothing was released" in capsys.readouterr().out


@pytest.mark.parametrize(
    ("answer", "says"),
    [("redirect", "refused"), ("garbled", "Check whether it was merged")],
)
def test_odd_merge_answers(
    answer: str, says: str, capsys: pytest.CaptureFixture[str]
) -> None:
    fake = FakeGitHub(pulls=[a_pr()])

    def handler(request: httpx.Request) -> httpx.Response:
        if request.method != "PUT":
            return fake(request)
        if answer == "garbled":
            raise httpx.DecodingError("bad gzip")
        return httpx.Response(307, headers={"location": "https://else"})

    with client("https://api.example", "t", httpx.MockTransport(handler)) as github:
        assert release(a_config(), github, github) == 1
    assert says in capsys.readouterr().out


def test_timeout_says_why_there_may_be_no_run(
    capsys: pytest.CaptureFixture[str],
) -> None:
    fake = FakeGitHub(pulls=[a_pr()], runs={"validate.yml push": ["none"]})
    code, merged = run_fake(fake, wait=0)
    assert (code, merged) == (1, [])
    assert "skips CI" in capsys.readouterr().out


def test_release_pr_by_another_author(capsys: pytest.CaptureFixture[str]) -> None:
    other = {**a_pr(), "user": {"login": "someone"}}
    code, merged = run_fake(FakeGitHub(pulls=[other]))
    assert (code, merged) == (0, [])
    assert "not by releaser[bot]" in capsys.readouterr().out


def test_no_long_retry_past_the_deadline(monkeypatch: pytest.MonkeyPatch) -> None:
    waits: list[float] = []
    monkeypatch.setattr(time, "sleep", waits.append)

    def handler(_: httpx.Request) -> httpx.Response:
        return httpx.Response(429, headers={"retry-after": "60"})

    with client("https://api.example", "t", httpx.MockTransport(handler)) as github:
        assert release(a_config(wait=-1000), github, github) == 1
    assert waits == []


def test_without_apply(
    capsys: pytest.CaptureFixture[str], monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv("GITHUB_ACTIONS", raising=False)
    assert run_fake(FakeGitHub(pulls=[a_pr()]), apply=False) == (0, [])
    assert "notice: Would merge release pull request #7" in capsys.readouterr().out


def test_deadline(capsys: pytest.CaptureFixture[str]) -> None:
    fake = FakeGitHub(
        pulls=[a_pr()],
        runs={"validate.yml push": [""], "pr-title.yml pull_request": [""]},
    )
    assert run_fake(fake, wait=0) == (1, [])
    says = "for validate.yml on main, pr-title.yml on #7"
    assert says in capsys.readouterr().out


@pytest.mark.parametrize(
    ("status", "headers", "expected"),
    [
        (502, {}, True),
        (429, {}, True),
        (429, {"retry-after": "3"}, 3.0),
        (403, {"retry-after": "3"}, 3.0),
        (403, {}, False),
        (429, {"retry-after": "3600"}, False),
        (422, {}, False),
    ],
)
def test_is_transient(
    status: int, headers: dict[str, str], expected: bool | float
) -> None:
    request = httpx.Request("GET", "https://api.example")
    response = httpx.Response(status, headers=headers, request=request)
    error = httpx.HTTPStatusError("x", request=request, response=response)
    assert is_transient(error) == expected


def test_is_transient_in_transit() -> None:
    assert is_transient(httpx.ConnectError("x")) is True
    assert is_transient(ValueError()) is False


def test_command_line_is_a_dry_run(monkeypatch: pytest.MonkeyPatch) -> None:
    seen: list[Config] = []

    def fake_release(config: Config, *_: object) -> int:
        seen.append(config)
        return 3

    monkeypatch.setattr(sys.modules[__name__], "release", fake_release)
    args = ["--repository=o/r", "--app-slug=a", "--app-token=t", "--actions-token=u"]
    result = typer.testing.CliRunner().invoke(cli, args)
    assert result.exit_code == 3
    assert not seen[0].apply
    assert seen[0].pr_checks == ["validate.yml", "pr-title.yml"]


########################################################################
# devmode handling
########################################################################

DEV_MODE_FLAG = "--devmode"

# Functions named with this prefix are discovered as dev tasks. Helpers must not
# use it, or they show up as tasks in --help.
DEV_TASK_PREFIX = "dev_task_"

RUFF_TARGET = "--target-version=py315"
RUFF_CHECK_ARGS = [
    "--isolated",
    "--no-cache",
    RUFF_TARGET,
    # Stops directories under the working directory counting as first party.
    "--config=src=[]",
    "--select=E,W,F,I,N,RUF,UP,FA,ANN,PLE,ASYNC,B,S,C4,PT,SLF,FLY,RSE,Q,ISC,PGH,G,DTZ,PLW,BLE,RET,SIM,PIE,PERF,FURB,PTH,ARG,TRY002,TRY201,TRY203,TRY401,COM818,FBT003,TID255",
    "--ignore=E501,E203,E231,E251,UP007,UP045,ANN401,S101,S404,S607,S403,RUF067,S603",
    # Removing an unused import would drop one made for its side effects.
    "--unfixable=F401",
]
RUFF_FORMAT_ARGS = ["--isolated", "--no-cache", RUFF_TARGET]
MYPY_ARGS = [
    # An empty --config-file keeps the settings of a project the script sits
    # in out of the type check, as --isolated does for ruff.
    "--config-file=",
    "--strict",
    "--warn-unreachable",
    "--enable-error-code=deprecated",
    "--enable-error-code=exhaustive-match",
    "--enable-error-code=explicit-override",
    "--enable-error-code=ignore-without-code",
    "--enable-error-code=possibly-undefined",
    "--enable-error-code=redundant-expr",
    "--enable-error-code=truthy-bool",
    "--enable-error-code=unused-awaitable",
]

PYTEST_LOG_FORMAT = r"%(asctime)s %(process)d %(thread)d %(levelno)03d:%(levelname)-8s %(name)-12s %(module)s:%(lineno)s:%(funcName)s %(message)s"
PYTEST_LOG_DATE_FORMAT = r"%Y-%m-%dT%H:%M:%S"


def _devtask_run(args: list[str], cwd: pathlib.Path | None = None) -> None:
    sys.stderr.write(f"+ {shlex.join(args)}\n")
    subprocess.run(args, cwd=cwd, check=True)


def dev_task_check() -> None:
    """Check formatting and linting, then type check with mypy --strict."""
    ruff = [sys.executable, "-P", "-m", "ruff"]
    _devtask_run([*ruff, "format", *RUFF_FORMAT_ARGS, "--check", str(SCRIPT_PATH)])
    _devtask_run([*ruff, "check", *RUFF_CHECK_ARGS, str(SCRIPT_PATH)])
    # mypy searches its working directory for imports.
    _devtask_run(
        [sys.executable, "-P", "-m", "mypy", *MYPY_ARGS, str(SCRIPT_PATH)],
        cwd=SCRIPT_PATH.parent,
    )


def dev_task_fix() -> None:
    """Format the code and fix auto-fixable linting issues."""
    ruff = [sys.executable, "-P", "-m", "ruff"]
    _devtask_run([*ruff, "check", "--fix-only", *RUFF_CHECK_ARGS, str(SCRIPT_PATH)])
    _devtask_run([*ruff, "format", *RUFF_FORMAT_ARGS, str(SCRIPT_PATH)])


def dev_task_test() -> None:
    """Run the tests defined in this file with pytest."""
    _devtask_run(
        [
            sys.executable,
            "-P",
            "-m",
            "pytest",
            # An enclosing project's conftest.py stays out too.
            "--noconftest",
            # An empty config file keeps the settings of a project the script
            # sits in, such as --cov options in its addopts, out of its tests.
            "-c",
            os.devnull,
            f"--rootdir={SCRIPT_PATH.parent}",
            f"--log-format={PYTEST_LOG_FORMAT}",
            f"--log-date-format={PYTEST_LOG_DATE_FORMAT}",
            "--log-level=DEBUG",
            f"--log-cli-format={PYTEST_LOG_FORMAT}",
            f"--log-cli-date-format={PYTEST_LOG_DATE_FORMAT}",
            "--log-cli-level=DEBUG",
            "-vv",
            str(SCRIPT_PATH),
        ]
    )


def dev_task_validate() -> None:
    """Run check, then test."""
    dev_task_check()
    dev_task_test()


def _devtasks() -> dict[str, Callable[[], None]]:
    return {
        name.removeprefix(DEV_TASK_PREFIX): obj
        for name, obj in globals().items()
        if name.startswith(DEV_TASK_PREFIX) and callable(obj)
    }


def _devtask_resolve(name: str) -> Callable[[], None]:
    tasks = _devtasks()
    if (task := tasks.get(name)) is None:
        raise typer.BadParameter(
            f"{name!r} is not a dev task. Valid tasks: {', '.join(tasks)}"
        )
    return task


dev_cli = typer.Typer(
    add_completion=False,
    pretty_exceptions_enable=False,
    context_settings={"help_option_names": ["--help", "-h"]},
    no_args_is_help=True,
)


@dev_cli.command()
def dev_run(
    tasks: Annotated[
        list[str],
        typer.Argument(
            metavar="[" + "|".join(_devtasks()) + "]...",
            help="Dev tasks to run, in order: " + ", ".join(_devtasks()) + ".",
        ),
    ],
) -> None:
    """Run this script's dev tasks, in the order given."""
    # Resolve every name before running anything, so a typo in a later task does
    # not leave earlier ones half-applied.
    resolved = [(name, _devtask_resolve(name)) for name in tasks]
    for name, task in resolved:
        logging.info("running dev task %s", name)
        task()
        logging.info("dev task %s completed successfully", name)


########################################################################
# main entry point
########################################################################

if __name__ == "__main__":
    main()
