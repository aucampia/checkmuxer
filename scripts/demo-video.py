#!/usr/bin/env -S uv run --script

# dev-instructions:begin
# Place tests inside this file.
# List the available dev tasks:
#   ./demo-video.py --devmode --help
# Format the code and fix auto-fixable linting issues:
#   ./demo-video.py --devmode fix
# Run the checks, then the tests:
#   ./demo-video.py --devmode validate
# dev-instructions:end

# /// script
# requires-python = ">=3.15"
# dependencies = [
#   "typer>=0.35.0,<0.36.0",
#   "playwright>=1.66.0,<2.0.0",
#   "pydantic>=2.13.0,<3.0.0",
#   "pyyaml>=6.0.0,<7.0.0",
#   "types-pyyaml",
#   "pytest",
#   "mypy",
#   "ruff",
# ]
#
# [tool.uv]
# exclude-newer = "3 days"
# ///

# pyright: reportUnknownMemberType=false, reportUnknownVariableType=false, reportUnknownArgumentType=false

"""Record the demo video of checkmuxer's checks on a pull request.

It makes demo/video-base from demo/, and demo/video as one commit on it, opens
a draft pull request between them when there is none, records its pages while
the checks run and, once you have watched the video and said so, uploads it in
a comment on it and, for this project's repository, opens a pull request that
puts the video's link in README.md, set to auto-merge. It never changes the
checkout it runs in. Without a terminal to ask on, it only uploads with --yes.
Without --apply it only says what it would do.

It pushes and opens the pull request as whoever gh is signed in as, and views,
uploads and comments as the test account, signed in in a browser profile of
its own.
"""

import dataclasses
import pathlib
import time
lazy import ast
lazy import base64
lazy import concurrent.futures
lazy import contextlib
lazy import logging
lazy import os
lazy import re
lazy import shlex
lazy import shutil
lazy import subprocess
lazy import sys
lazy import tempfile
lazy import termios
lazy from collections.abc import Callable, Iterable, Iterator
lazy from typing import Annotated, Self

import pydantic
import pytest
import typer
import typer.testing
lazy import yaml
lazy from playwright import sync_api

SCRIPT_PATH = pathlib.Path(__file__).resolve()
ROOT = SCRIPT_PATH.parents[1]

DEV_EPILOG = "Dev tasks: run with --devmode --help as the first argument."

# Without no_args_is_help, as every option has a default.
cli = typer.Typer(
    pretty_exceptions_enable=False,
    context_settings={"help_option_names": ["--help", "-h"]},
    epilog=DEV_EPILOG,
)

REPOSITORY = "aucampia/checkmuxer"
ACCOUNT = "aucampia-test-a"
BASE_BRANCH = "demo/video-base"
HEAD_BRANCH = "demo/video"
TITLE = "feat: import os in greet"
BODY = "A demo of checkmuxer's checks. The tools in bin/ are stand-ins."
# The pull request that puts the video's link in the README.
README_BRANCH = "demo/video-link"
# Not docs:, which would make a release.
README_TITLE = "chore: link the new demo video in the README"
CHANGED_FILE = "src/greet.py"
# What the job runs, and the task of its that the unused import fails. The rest is
# read from demo/: see DemoChecks.
VALIDATE_TASK = "validate"
FAILING_CHECK = "lint"
# How many seconds the overview gets to show what the API already says.
PAGE_LAG = 10
MARKER_BEGIN = "<!-- demo-video:begin -->"
MARKER_END = "<!-- demo-video:end -->"
# GitHub's limit for a video on a free plan.
UPLOAD_LIMIT = 10_000_000
# The README's column is about 830 pixels wide, so a wider page would make its
# text too small; twice the pixels keeps it sharp on a dense screen.
VIEWPORT: sync_api.ViewportSize = {"width": 960, "height": 720}
SCALE = 2
ATTACHMENT_PATTERN = r"https://github\.com/user-attachments/assets/[0-9a-f-]+"


# What points git at a repository other than the one it runs in, as git sets for
# the commands a rebase or a hook runs.
GIT_REPOSITORY_VARIABLES = (
    "GIT_ALTERNATE_OBJECT_DIRECTORIES",
    "GIT_COMMON_DIR",
    "GIT_DIR",
    "GIT_INDEX_FILE",
    "GIT_NAMESPACE",
    "GIT_OBJECT_DIRECTORY",
    "GIT_PREFIX",
    "GIT_WORK_TREE",
)
# What makes gh write for a terminal, with colours, whatever it writes to.
TERMINAL_VARIABLES = ("CLICOLOR_FORCE", "GH_FORCE_TTY")


class DemoError(Exception):
    """Why no video can be made."""


class CommandError(DemoError):
    """A command that failed."""


class Head(pydantic.BaseModel):
    sha: str


class PullRequest(pydantic.BaseModel):
    number: int
    title: str
    head: Head


class App(pydantic.BaseModel):
    slug: str


class CheckRun(pydantic.BaseModel):
    id: int
    app: App | None
    name: str
    status: str
    conclusion: str | None = None
    html_url: str | None


class CheckRuns(pydantic.BaseModel):
    check_runs: list[CheckRun]


class Verification(pydantic.BaseModel):
    verified: bool
    reason: str


class CommitDetails(pydantic.BaseModel):
    verification: Verification


class Commit(pydantic.BaseModel):
    commit: CommitDetails


class Content(pydantic.BaseModel):
    content: str


class User(pydantic.BaseModel):
    login: str


class Job(pydantic.BaseModel):
    name: str | None = None


class Workflow(pydantic.BaseModel):
    name: str
    jobs: dict[str, Job]


class TaskCall(pydantic.BaseModel):
    task: str


class ValidateTask(pydantic.BaseModel):
    cmds: list[TaskCall]


class Taskfile(pydantic.BaseModel):
    tasks: dict[str, object]


def read_yaml[M: pydantic.BaseModel](path: pathlib.Path, model: type[M]) -> M:
    try:
        return model.model_validate(yaml.safe_load(path.read_text()))
    except (yaml.YAMLError, pydantic.ValidationError) as error:
        raise DemoError(f"{path} isn't as expected: {error}") from error


@dataclasses.dataclass(frozen=True)
class DemoChecks:
    """The checks on the demo pull request, as demo/ defines them."""

    workflow: str
    job: str
    # Those checkmuxer reports, in order, up to the one that fails and ends the job.
    reported: tuple[str, ...]

    @classmethod
    def read(cls, project: pathlib.Path) -> Self:
        paths = list((project / ".github/workflows").glob("*.y*ml"))
        if len(paths) != 1:
            raise DemoError(f"{project} has {len(paths)} workflows, not one")
        [path] = paths
        workflow = read_yaml(path, Workflow)
        if len(workflow.jobs) != 1:
            raise DemoError(f"{path} has {len(workflow.jobs)} jobs, not one")
        [(key, job)] = workflow.jobs.items()
        path = project / "Taskfile.yml"
        task = read_yaml(path, Taskfile).tasks.get(VALIDATE_TASK)
        try:
            validate = ValidateTask.model_validate(task)
        except pydantic.ValidationError as error:
            raise DemoError(
                f"{path} has no {VALIDATE_TASK} task of only `task:` commands:"
                f" change VALIDATE_TASK if it was renamed: {error}"
            ) from error
        names = [call.task for call in validate.cmds]
        if FAILING_CHECK not in names:
            raise DemoError(
                f"{path}'s {VALIDATE_TASK} task runs {names}, without"
                f" {FAILING_CHECK}: change FAILING_CHECK if it was renamed"
            )
        end = names.index(FAILING_CHECK) + 1
        return cls(workflow.name, job.name or key, tuple(names[:end]))

    @property
    def results(self) -> dict[str, str]:
        """How each check ends."""
        passing = dict.fromkeys(self.reported[:-1], "success")
        return passing | {FAILING_CHECK: "failure", self.job: "failure"}

    def label(self, name: str, state: str = "") -> re.Pattern[str]:
        """How the overview's list names a check run of the job."""
        # Playwright reads it as a JavaScript pattern, where a bare slash ends it.
        listed = re.escape(f"{self.workflow} / {name} (").replace("/", r"\/")
        return re.compile(rf"^{listed}\w+\) {state}")


class Permissions(pydantic.BaseModel):
    push: bool


class Repository(pydantic.BaseModel):
    permissions: Permissions
    allow_auto_merge: bool = False


class Comment(pydantic.BaseModel):
    id: int
    body: str
    # None for some deleted accounts.
    user: User | None


def run(
    args: list[str],
    *,
    cwd: pathlib.Path | None = None,
    env: dict[str, str] | None = None,
    timeout: float = 120,
) -> str:
    """Run a command, with env added to its environment, and give its stdout."""
    logging.debug("running %s", shlex.join(args))
    try:
        done = subprocess.run(
            args,
            cwd=cwd,
            env={
                name: value
                for name, value in os.environ.items()
                if name not in GIT_REPOSITORY_VARIABLES + TERMINAL_VARIABLES
            }
            | (env or {}),
            check=False,
            # A key pressed meanwhile is a command to ffmpeg, as q is to stop.
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            timeout=timeout,
        )
    except subprocess.TimeoutExpired:
        raise CommandError(
            f"{shlex.join(args)} didn't finish within {timeout:g}s"
        ) from None
    if done.returncode:
        raise CommandError(f"{shlex.join(args)} failed: {done.stderr.strip()}")
    return done.stdout


def poll[T](
    ask: Callable[[], T | None],
    failure: str,
    timeout: float,
    wait: Callable[[float], None] = time.sleep,
) -> T:
    """Ask until there is an answer, and give it.

    A command that fails is run again, as one bad response from GitHub
    shouldn't lose a recording.
    """
    deadline = time.monotonic() + timeout
    while True:
        reason = ""
        try:
            answer = ask()
        except CommandError as error:
            reason = f": {error}"
        else:
            if answer is not None:
                return answer
        if time.monotonic() >= deadline:
            raise DemoError(f"{failure} within {timeout:g}s{reason}")
        wait(2)


class GitHub:
    """The API, as whoever gh is signed in as."""

    def __init__(self, repository: str) -> None:
        self.repository = repository

    def get[T](self, kind: type[T], path: str, *options: str) -> T:
        command = ["gh", "api", *options, f"repos/{self.repository}/{path}".rstrip("/")]
        output = run(command, timeout=30)
        try:
            return pydantic.TypeAdapter(kind).validate_json(output)
        except pydantic.ValidationError as error:
            raise DemoError(f"GitHub's {path} isn't as expected: {error}") from error

    def may_push(self) -> bool:
        return self.get(Repository, "").permissions.push

    def allows_auto_merge(self) -> bool:
        return self.get(Repository, "").allow_auto_merge

    def auto_merge(self, url: str) -> None:
        """Have the pull request squash merged once it meets main's rules."""
        run(["gh", "pr", "merge", url, "--auto", "--squash"])

    def verification(self, ref: str) -> Verification:
        """Whether GitHub trusts the signature of the commit there."""
        return self.get(Commit, f"commits/{ref}").commit.verification

    def readme(self) -> str:
        """README.md as it is on main."""
        content = self.get(Content, "contents/README.md?ref=main").content
        return base64.b64decode(content).decode()

    def pull_request(
        self, base: str = BASE_BRANCH, head: str = HEAD_BRANCH
    ) -> PullRequest | None:
        owner = self.repository.split("/")[0]
        path = f"pulls?state=open&base={base}&head={owner}:{head}"
        found = poll(
            lambda: self.get(list[PullRequest], path), "GitHub didn't answer", 30
        )
        return found[0] if found else None

    def open_pull_request(self) -> None:
        run(
            [
                *("gh", "pr", "create", "--draft", "--repo", self.repository),
                *("--base", BASE_BRANCH, "--head", HEAD_BRANCH),
                *("--title", TITLE, "--body", BODY),
            ]
        )

    def open_readme_pull_request(self, demo_number: int) -> str:
        """Open the pull request of README_BRANCH, or update it, and give its URL."""
        body = f"The video of https://github.com/{self.repository}/pull/{demo_number}."
        if found := self.pull_request("main", README_BRANCH):
            url = f"https://github.com/{self.repository}/pull/{found.number}"
            # The demo pull request can be another than the last video's.
            try:
                run(["gh", "pr", "edit", url, "--body", body])
            except CommandError as error:
                # Not worth leaving the rest undone, such as auto-merge.
                logging.warning("%s has the last video's description: %s", url, error)
            return url
        return run(
            [
                *("gh", "pr", "create", "--repo", self.repository),
                *("--base", "main", "--head", README_BRANCH),
                *("--title", README_TITLE, "--body", body),
            ]
        ).strip()

    def check_runs(self, sha: str) -> list[CheckRun]:
        """Those of GitHub Actions, as another app's can have the same names."""
        path = f"commits/{sha}/check-runs?per_page=100"
        runs = self.get(CheckRuns, path).check_runs
        return [run for run in runs if run.app and run.app.slug == "github-actions"]

    def comments(self, number: int) -> list[Comment]:
        path = f"issues/{number}/comments?per_page=100"
        pages = self.get(list[list[Comment]], path, "--paginate", "--slurp")
        return [comment for page in pages for comment in page]


def check_scopes(response: str) -> None:
    """Raise when GitHub's response says gh's token can't push a workflow."""
    # A fine-grained token has no scopes, and so no such header.
    header = re.search(r"^x-oauth-scopes:(.*)$", response, re.IGNORECASE | re.MULTILINE)
    if header and "workflow" not in re.split(r"[,\s]+", header[1]):
        raise DemoError(
            "gh's token lacks the workflow scope, which pushing the demo's workflow"
            " needs: run gh auth refresh --scopes workflow"
        )


def identity_variables() -> dict[str, str]:
    """Who git commits as in this repository, as environment variables.

    Raises without an identity to commit as.
    """
    variables = {}
    for role in ("AUTHOR", "COMMITTER"):
        ident = run(["git", "var", f"GIT_{role}_IDENT"], cwd=ROOT)
        name, _, rest = ident.partition(" <")
        variables[f"GIT_{role}_NAME"] = name
        variables[f"GIT_{role}_EMAIL"] = rest.partition(">")[0]
    return variables


def signing_options() -> list[str]:
    """How git signs commits in this repository, as options."""
    pattern = r"^(user\.signingkey|gpg\..*)$"
    try:
        found = run(["git", "config", "--null", "--get-regexp", pattern], cwd=ROOT)
    except CommandError:
        return []  # None set, so git's defaults.
    settings = (entry.replace("\n", "=", 1) for entry in found.split("\0") if entry)
    return [option for setting in settings for option in ("-c", setting)]


class Branches:
    """The branches the script pushes, built in a repository of their own."""

    def __init__(self, directory: pathlib.Path, remote: str) -> None:
        self.directory = directory
        self.remote = remote
        self.identity = identity_variables()

    def git(self, *args: str) -> str:
        # Without the maintainer's config, whose URL rewrites would push with
        # other credentials than gh's token, and whose hooks and signing
        # aren't for these commits. Only their identity is taken from it. And
        # with no prompt, on the terminal or in a window, for a password.
        config = ["credential.helper=", "credential.helper=!gh auth git-credential"]
        options = [option for value in config for option in ("-c", value)]
        isolated = {
            "GIT_CONFIG_GLOBAL": os.devnull,
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_CONFIG_COUNT": "0",
            "GIT_CONFIG_PARAMETERS": "",
            "GIT_TEMPLATE_DIR": "",
            "GIT_ASKPASS": "",
            "GIT_TERMINAL_PROMPT": "0",
        }
        return run(
            ["git", *options, *args],
            cwd=self.directory,
            env=isolated | self.identity,
        )

    def commit(self, message: str) -> str:
        self.git("add", "--all", "--force")
        self.git("commit", "--quiet", "--message", message)
        return self.git("rev-parse", "HEAD").strip()

    def push(
        self,
        project: pathlib.Path,
        files: Iterable[pathlib.Path],
        head_run: Callable[[str], None],
    ) -> str:
        """Push both branches and give the new head, which has no checks yet.

        The base is made from the project's files, on the one already there, so
        that the pull request's branches keep their history in common.

        A head pushed right after its base gets two runs, and the checks
        checkmuxer reports can land on the cancelled one, out of sight. So a
        changed base gets a head to be replaced first: once head_run has seen
        its run, GitHub has taken the base in.
        """
        self.git("init", "--quiet")
        exists = bool(self.git("ls-remote", self.remote, f"refs/heads/{BASE_BRANCH}"))
        if exists:
            self.git("fetch", "--quiet", self.remote, BASE_BRANCH)
            self.git("reset", "--quiet", "--soft", "FETCH_HEAD")
        for file in files:
            target = self.directory / file
            target.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy(project / file, target)
        self.git("add", "--all", "--force")
        changes = not exists or bool(self.git("status", "--porcelain"))
        if changes:
            self.commit("chore: the demo project")
        base = self.git("rev-parse", "HEAD").strip()
        changed = self.directory / CHANGED_FILE
        changed.write_text(with_unused_import(changed.read_text()))
        refspec = f"HEAD:refs/heads/{HEAD_BRANCH}"
        if changes:
            self.git("push", "--quiet", self.remote, f"{base}:refs/heads/{BASE_BRANCH}")
            first = self.commit(f"{TITLE}\n\nReplaced once it has a run.")
            self.git("push", "--quiet", "--force", self.remote, refspec)
            head_run(first)
            self.git("commit", "--quiet", "--amend", "--message", TITLE)
        else:
            self.commit(TITLE)
        head = self.git("rev-parse", "HEAD").strip()
        self.git("push", "--quiet", "--force", self.remote, refspec)
        return head

    def sign(self, message: str, *options: str) -> None:
        """Commit, signed as the maintainer signs: main takes no unsigned commit."""
        commit = ["commit", "--quiet", "--gpg-sign", "--message", message]
        self.git(*signing_options(), *commit, *options)

    def check_signing(self) -> None:
        self.git("init", "--quiet")
        try:
            self.sign("check signing", "--allow-empty")
        except CommandError as error:
            raise DemoError(
                "git can't sign a commit, which the README's pull request needs:"
                f" {error}"
            ) from error

    def push_link(self, url: str) -> bool:
        """Push README_BRANCH: main with the link in its README.

        Not when main already has it.
        """
        self.git("init", "--quiet")
        self.git("fetch", "--quiet", "--depth=1", self.remote, "main")
        self.git("checkout", "--quiet", "--detach", "FETCH_HEAD")
        readme = self.directory / "README.md"
        before = readme.read_bytes().decode()
        after = with_link(before, url)
        if after == before:
            return False
        readme.write_bytes(after.encode())
        self.git("add", "README.md")
        self.sign(README_TITLE)
        refspec = f"HEAD:refs/heads/{README_BRANCH}"
        self.git("push", "--quiet", "--force", self.remote, refspec)
        return True


def with_unused_import(source: str) -> str:
    """The module with an unused import, where a module's imports start."""
    lines = source.splitlines(keepends=True)
    # A shebang or licence, which ast leaves out.
    end = next(
        (at for at, line in enumerate(lines) if not line.startswith("#")), len(lines)
    )
    for node in ast.parse(source).body:
        match node:
            case ast.Expr(value=ast.Constant(value=str()), end_lineno=int(line)):
                end = line
            case ast.ImportFrom(module="__future__", end_lineno=int(line)):
                end = line
            case _:
                break
    added = "\nimport os\n" if end else "import os\n\n"
    return "".join([*lines[:end], added, *lines[end:]])


def demo_files() -> list[pathlib.Path]:
    """The files of demo/ that git tracks and are there, relative to it.

    Not the untracked ones, as whatever is pushed is published.
    """
    listed = run(["git", "ls-files", "-z"], cwd=ROOT / "demo").split("\0")
    return [pathlib.Path(name) for name in listed if (ROOT / "demo" / name).is_file()]


def with_link(readme: str, url: str) -> str:
    """The README with the video's URL alone between the marker comments."""
    begin = readme.find(MARKER_BEGIN)
    end = readme.find(MARKER_END)
    if begin < 0 or end < begin:
        raise DemoError(f"README.md lacks {MARKER_BEGIN} followed by {MARKER_END}")
    # Bare, as GitHub makes a video player of that, which rumdl would undo.
    link = f"<!-- rumdl-disable-next-line MD034 -->\n{url}"
    return f"{readme[: begin + len(MARKER_BEGIN)]}\n\n{link}\n\n{readme[end:]}"


class Film:
    """The frames of a recording, and the spans of it to keep."""

    def __init__(self, directory: pathlib.Path) -> None:
        self.directory = directory
        # When each was drawn, in seconds since the epoch.
        self.frames: list[tuple[float, pathlib.Path]] = []
        self.spans: list[tuple[float, float]] = []

    def add(self, frame: sync_api.ScreencastFrame) -> None:
        path = self.directory / f"{len(self.frames):06d}.jpg"
        path.write_bytes(frame["data"])
        self.frames.append((frame["timestamp"] / 1000, path))

    def keep(self, start: float, end: float) -> None:
        self.spans.append((start, end))

    def shown(self) -> Iterator[tuple[pathlib.Path, float]]:
        """Each frame the kept spans show, and for how many seconds."""
        for start, end in self.spans:
            before = [frame for frame in self.frames if frame[0] <= start]
            during = [frame for frame in self.frames if start < frame[0] < end]
            chosen = before[-1:] + during
            if not chosen:
                raise DemoError("the recording has no frame for part of the video")
            times = [start, *(at for at, _ in chosen[1:]), end]
            for index, (_, path) in enumerate(chosen):
                yield path, times[index + 1] - times[index]

    def encode(self, video: pathlib.Path) -> None:
        shown = list(self.shown())
        lines = [f"file '{path.name}'\nduration {length:.3f}" for path, length in shown]
        # The last duration only counts with a file after it.
        lines.append(f"file '{shown[-1][0].name}'")
        listing = self.directory / "frames.txt"
        listing.write_text("\n".join(lines) + "\n")
        total = sum(length for _, length in shown)
        video.parent.mkdir(parents=True, exist_ok=True)
        # H.264 with yuv420p, as other codecs can upload and then not play.
        run(
            [
                *("ffmpeg", "-y", "-loglevel", "error"),
                *("-f", "concat", "-i", str(listing)),
                # The JPEG frames use the full range, which players expect not to.
                *("-vf", "fps=25,scale=in_range=full:out_range=tv,format=yuv420p"),
                *("-c:v", "libx264", "-t", f"{total:.3f}"),
                *("-preset", "slow", "-crf", "24", "-movflags", "+faststart"),
                str(video.resolve()),
            ],
            timeout=1800,
        )
        size = video.stat().st_size
        if size > UPLOAD_LIMIT:
            raise DemoError(f"{video} is {size} bytes, over GitHub's {UPLOAD_LIMIT}")


class Traffic:
    """The requests of a page, to tell when it has loaded what it shows.

    Not Playwright's networkidle, which GitHub's pages never reach: the script
    of a worker of theirs never counts as finished.
    """

    def __init__(self, page: sync_api.Page) -> None:
        self.page = page
        self.fetches: set[sync_api.Request] = set()
        self.last = time.monotonic()
        page.on("request", self.started)
        page.on("requestfinished", self.ended)
        page.on("requestfailed", self.ended)

    def started(self, request: sync_api.Request) -> None:
        # Not those that report usage, which come at any time.
        if request.resource_type != "ping":
            self.last = time.monotonic()
        if request.resource_type in ("fetch", "xhr"):
            self.fetches.add(request)

    def ended(self, request: sync_api.Request) -> None:
        if request.resource_type != "ping":
            self.last = time.monotonic()
        self.fetches.discard(request)

    def wait_until_quiet(self, quiet: float = 0.5, timeout: float = 10) -> None:
        """Wait for the requests to stop, or for the timeout.

        A page that keeps fetching is drawn all the same.
        """
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            if not self.fetches and time.monotonic() - self.last >= quiet:
                return
            self.page.wait_for_timeout(50)


@dataclasses.dataclass(frozen=True)
class Timing:
    """How long the video lingers, in seconds."""

    lead: float = 1.5  # Before the first check appears.
    result: float = 2.5  # On the overview, once every check has ended.
    failure: float = 4  # On the failed check, on the checks page.
    finding: float = 4  # On the finding in the diff.


class Browser:
    """Chromium with a profile of its own, signed in as the test account."""

    def __init__(self, playwright: sync_api.Playwright, profile: pathlib.Path) -> None:
        self.playwright = playwright
        self.profile = profile

    def open(self, *, headless: bool) -> sync_api.BrowserContext:
        # The profile holds the session, a credential.
        self.profile.mkdir(parents=True, exist_ok=True)
        self.profile.chmod(0o700)
        return self.playwright.chromium.launch_persistent_context(
            self.profile,
            channel="chromium",
            headless=headless,
            viewport=VIEWPORT,
            args=[f"--force-device-scale-factor={SCALE}"] if headless else [],
            color_scheme="light",
        )


def signed_in_as(page: sync_api.Page) -> str:
    meta = page.locator('meta[name="user-login"]')
    return (meta.get_attribute("content") or "") if meta.count() else ""


def wrong_account(profile: pathlib.Path, login: str, account: str) -> DemoError:
    return DemoError(
        f"{profile} is signed in as {login}, not {account}:"
        " delete that directory and run this again"
    )


def sign_in(browser: Browser, account: str, timeout: float = 900) -> None:
    """Open a window to sign in with, only when the saved session has expired."""
    with browser.open(headless=True) as context:
        page = context.new_page()
        page.goto("https://github.com/")
        login = signed_in_as(page)
    if login.lower() == account.lower():
        return
    if login:
        raise wrong_account(browser.profile, login, account)
    print(f"Sign in as {account} in the window that opens.", flush=True)
    with browser.open(headless=False) as context:
        page = context.new_page()
        page.goto("https://github.com/login")
        # Empty until someone is signed in; waits through every page on the way.
        signed_in = 'meta[name="user-login"][content]:not([content=""])'
        try:
            page.wait_for_selector(signed_in, state="attached", timeout=timeout * 1000)
        except sync_api.TimeoutError:
            raise DemoError(
                f"nobody signed in as {account} within {timeout:g}s"
            ) from None
        except sync_api.Error:
            raise DemoError("the sign-in window was closed") from None
        login = signed_in_as(page)
        if login.lower() != account.lower():
            raise wrong_account(browser.profile, login, account)


class Recording:
    """The visit to the demo pull request's pages that the video is made from."""

    def __init__(
        self,
        page: sync_api.Page,
        film: Film,
        github: GitHub,
        pull: PullRequest,
        demo_checks: DemoChecks,
        screenshot: pathlib.Path,
        timing: Timing,
    ) -> None:
        self.demo_checks = demo_checks
        self.timing = timing
        self.page = page
        self.traffic = Traffic(page)
        self.film = film
        self.github = github
        self.sha = pull.head.sha
        self.title = pull.title
        self.screenshot = screenshot
        self.url = f"https://github.com/{github.repository}/pull/{pull.number}"

    def wait_until_drawn(self) -> None:
        """Wait for what is on screen to have loaded and been painted."""
        self.traffic.wait_until_quiet()
        # Images that are hidden or off screen may load lazily, and so never.
        self.page.wait_for_function(
            """() => document.fonts.status === "loaded" && [...document.images].every(
                (image) => {
                    const { top, bottom } = image.getBoundingClientRect();
                    return image.complete || !image.checkVisibility()
                        || top > window.innerHeight || bottom < 0;
                }
            )"""
        )
        self.page.evaluate(
            "() => new Promise((done) =>"
            " requestAnimationFrame(() => requestAnimationFrame(done)))"
        )

    def dismiss_banners(self) -> None:
        # Once the page is there, as a banner can come late.
        self.wait_until_drawn()
        # The two-factor banner, the diff's line height tip, and Copilot's.
        for name in ("Dismiss this message", "Dismiss", "Dismiss suggestion"):
            buttons = self.page.get_by_role("button", name=name, exact=True)
            shown = buttons.filter(visible=True)
            deadline = time.monotonic() + 10
            while shown.count():
                if time.monotonic() >= deadline:
                    raise DemoError(f"a banner with a {name} button stayed")
                # It can go by itself, and another can come.
                with contextlib.suppress(sync_api.TimeoutError):
                    shown.first.click(timeout=2000)
                self.wait(0.2)

    def show_title(self) -> None:
        """Scroll past the repository's header, to the pull request's title."""
        # The first, as a comment further down can have the same heading.
        titles = self.page.get_by_role("heading", level=1, name=self.title)
        title = titles.first
        # In the empty left margin, so nothing opens under it.
        self.page.mouse.move(4, VIEWPORT["height"] / 2)
        # Below the bar that sticks to the top once scrolled.
        title.evaluate(
            "(title) => window.scrollBy(0, title.getBoundingClientRect().top - 56)"
        )
        self.wait_until_drawn()

    def hold(self, seconds: float) -> None:
        start = time.time()
        self.page.wait_for_timeout(seconds * 1000)
        self.film.keep(start, time.time())

    def wait(self, seconds: float) -> None:
        """Wait through the page, which lets its frames arrive."""
        self.page.wait_for_timeout(seconds * 1000)

    def check_runs(
        self, meanwhile: Callable[[], None] = lambda: None
    ) -> dict[str, CheckRun]:
        # In a thread, as the page gets no more frames once a few have waited
        # for this one, and never gives the last again.
        with concurrent.futures.ThreadPoolExecutor(1) as pool:
            asked = pool.submit(self.github.check_runs, self.sha)
            while not asked.done():
                self.wait(0.05)
                meanwhile()
        return {run.name: run for run in asked.result()}

    def wait_for_job(self) -> None:
        job = self.demo_checks.job
        poll(
            lambda: self.check_runs().get(job),
            f"no {job} check run on {self.sha}",
            300,
            self.wait,
        )

    def wait_for_checks(self) -> None:
        expected = self.demo_checks.results

        def ended() -> bool | None:
            runs = self.check_runs()
            results = {
                name: runs[name].conclusion
                for name in expected
                if name in runs and runs[name].status == "completed"
            }
            if results == expected:
                return True
            if results.keys() == expected.keys():
                raise DemoError(
                    f"the checks ended as {results}, not {expected}: see {self.url}"
                )
            if self.demo_checks.job in results:
                raise DemoError(
                    f"{self.demo_checks.job} ended with checks missing or unfinished:"
                    f" see {runs[self.demo_checks.job].html_url}"
                )
            return None

        poll(ended, f"the checks on {self.url} didn't finish", 600, self.wait)

    def expand_checks(self, timeout: float = 60) -> None:
        """Open the overview's list of checks."""
        button = self.page.get_by_role(
            "button", name=re.compile("^Checks.*Expand checks$")
        )
        listed = self.page.get_by_role("region", name="Checks", exact=True)
        button.or_(listed).first.wait_for()
        deadline = time.monotonic() + timeout
        while not listed.is_visible():
            if time.monotonic() >= deadline:
                raise DemoError("the list of checks didn't open")
            # A click before the page's scripts run does nothing.
            if button.is_visible():
                button.click()
            with contextlib.suppress(sync_api.TimeoutError):
                listed.wait_for(timeout=2000)

    def wait_for_first_check(self, listed: sync_api.Locator) -> float:
        """Wait for the page to list it, and give when it did."""
        first = self.demo_checks.reported[0]
        created: float | None = None
        appeared: float | None = None

        def look() -> None:
            nonlocal appeared
            if appeared is None and listed.is_visible():
                appeared = time.time()

        def shown() -> float | None:
            nonlocal created
            with contextlib.suppress(sync_api.TimeoutError):
                listed.wait_for(timeout=2000)
                return time.time()
            runs = self.check_runs(look)
            if appeared is not None:
                return appeared
            job = runs.get(self.demo_checks.job)
            if first in runs:
                created = created or time.monotonic()
                if time.monotonic() - created > PAGE_LAG:
                    raise DemoError(f"the page missed {first} starting: run this again")
            elif job and job.status == "completed":
                raise DemoError(
                    f"{job.name} ended without a {first} check: see {job.html_url}"
                )
            return None

        # It waits for the page itself.
        return poll(shown, f"{first} wasn't listed", 300, lambda _: None)

    def overview(self) -> None:
        """The checks appearing and finishing, from before the first one."""
        page = self.page
        checks = self.demo_checks
        self.wait_for_job()
        page.goto(f"{self.url}?overview=true")
        self.expand_checks()
        self.dismiss_banners()
        self.show_title()
        page.screencast.start(
            on_frame=self.film.add,
            size={
                "width": VIEWPORT["width"] * SCALE,
                "height": VIEWPORT["height"] * SCALE,
            },
            quality=95,
        )
        # A screencast that fails to start raises nothing.
        poll(
            lambda: self.film.frames or None,
            "the screencast gave no frame",
            30,
            lambda _: self.wait(0.05),
        )
        first = page.get_by_role("listitem", name=checks.label(checks.reported[0]))
        if first.count():
            raise DemoError(
                f"{checks.reported[0]} started before the page was ready: run this again"
            )
        # The page lags the run's start by seconds, so the cut goes by the page.
        start = self.wait_for_first_check(first) - self.timing.lead
        self.wait_for_checks()
        # The page follows the API by a moment.
        failed = [
            page.get_by_role("listitem", name=checks.label(name, "failing"))
            for name in (FAILING_CHECK, checks.job)
        ]
        seen = time.time()
        try:
            for item in failed:
                item.wait_for(timeout=PAGE_LAG * 1000)
        except sync_api.TimeoutError:
            # The page can miss an update for good, so cut to a fresh one.
            self.film.keep(start, seen)
            page.reload()
            self.expand_checks()
            for item in failed:
                item.wait_for()
            self.dismiss_banners()
            self.show_title()
            self.hold(self.timing.result)
        else:
            page.wait_for_timeout(self.timing.result * 1000)
            self.film.keep(start, time.time())

    def checks(self) -> None:
        """The failed check on the checks page, beside the list of the others."""
        page = self.page
        failed = poll(
            lambda: self.check_runs().get(FAILING_CHECK),
            f"no {FAILING_CHECK} check run on {self.sha}",
            60,
            self.wait,
        )
        # Plain /checks can leave the list collapsed and nothing selected, as it
        # does when other apps have check suites on the commit.
        page.goto(f"{self.url}/checks?check_run_id={failed.id}")
        page.get_by_role("button", name=self.sha[:7]).wait_for()
        page.get_by_role("heading", name=f"{FAILING_CHECK}: failure").wait_for()
        for name in (self.demo_checks.job, *self.demo_checks.reported):
            # The first, as another app's check can have the same name.
            page.get_by_role("link", name=name, exact=True).first.wait_for()
        self.dismiss_banners()
        self.show_title()
        self.hold(self.timing.failure)

    def files(self) -> None:
        """The finding below the line it is about."""
        page = self.page
        page.goto(f"{self.url}/files")
        page.get_by_text("Check failure on line").wait_for()
        self.dismiss_banners()
        self.show_title()
        self.hold(self.timing.finding)

    def record(self) -> None:
        try:
            self.overview()
            self.checks()
            self.files()
            self.page.screencast.stop()
        except (sync_api.Error, DemoError) as error:
            raise page_failure(self.page, self.screenshot, error) from error


def page_failure(
    page: sync_api.Page, screenshot: pathlib.Path, error: Exception
) -> DemoError:
    """What went wrong on a page, with a screenshot of it when it still can."""
    message = str(error)
    if isinstance(error, sync_api.Error):
        message = (
            f"{page.url} isn't as expected; GitHub's pages may have changed: {error}"
        )
    with contextlib.suppress(sync_api.Error):
        page.screenshot(path=screenshot)
        message += f"\nScreenshot: {screenshot}"
    return DemoError(message)


def posted(comments: Iterable[Comment], account: str, url: str) -> bool:
    """Whether the account posted the URL, as anyone may comment."""
    return any(
        comment.user.login.lower() == account.lower() and url in comment.body
        for comment in comments
        if comment.user
    )


def upload(
    page: sync_api.Page,
    github: GitHub,
    number: int,
    video: pathlib.Path,
    account: str,
) -> str:
    """Post the video in a comment on the pull request and give its URL."""
    page.goto(f"https://github.com/{github.repository}/pull/{number}?overview=true")
    form = page.get_by_role("form", name="Add comment form")
    attach = form.get_by_role("button", name="Paste, drop, or click to add files")

    def choose() -> sync_api.FileChooser | None:
        # A click before the page's scripts run does nothing.
        with contextlib.suppress(sync_api.TimeoutError):
            with page.expect_file_chooser(timeout=3000) as chooser:
                attach.click()
            return chooser.value
        return None

    chooser = poll(choose, "the file chooser didn't open", 60, lambda _: None)
    box = form.get_by_role("textbox", name="Markdown value")
    # A draft kept from a run that failed would hold that run's video.
    box.fill("")
    chooser.set_files(video)
    attached = re.compile(ATTACHMENT_PATTERN)
    sync_api.expect(box).to_have_value(attached, timeout=300_000)
    found = attached.search(box.input_value())
    if not found:
        raise DemoError(f"the upload of {video} didn't finish: see {page.url}")
    form.get_by_role("button", name="Comment", exact=True).click()
    url = found.group()
    poll(
        lambda: posted(github.comments(number), account, url) or None,
        f"the comment with {url} wasn't seen on {page.url}, though it may be there,",
        60,
        lambda seconds: page.wait_for_timeout(seconds * 1000),
    )
    return url


@dataclasses.dataclass(frozen=True)
class Demo:
    repository: str
    account: str
    profile: pathlib.Path
    video: pathlib.Path
    timing: Timing = Timing()
    yes: bool = False
    # For another repository too, to try it there.
    link_readme: bool = False

    @property
    def is_project(self) -> bool:
        return self.repository.lower() == REPOSITORY

    @property
    def auto_merge_note(self) -> str:
        """What can be promised: only the project has to allow auto-merge."""
        return "auto-merge" if self.is_project else "auto-merge where allowed"

    @property
    def links_readme(self) -> bool:
        return self.is_project or self.link_readme

    def plan(self, pull: PullRequest | None) -> Iterator[str]:
        """What --apply would do."""
        yield f"Sign in as {self.account}, if {self.profile} has no live session."
        yield (
            f"Push {BASE_BRANCH} to {self.repository} if demo/ changed, and"
            f" force-push {HEAD_BRANCH} as one new commit on it."
        )
        if pull is None:
            yield f"Open a draft pull request from {HEAD_BRANCH}."
        else:
            yield f"Update pull request #{pull.number}."
        yield f"Record its pages while the checks run, into {self.video}."
        if not self.yes:
            yield "Ask you to watch it, and stop there unless you say to upload it."
        yield f"Upload the video in a comment on it, as {self.account}."
        if self.links_readme:
            yield (
                "Open a pull request into main, or update the open one, that puts the"
                f" video's link in README.md, from {README_BRANCH}, with {self.auto_merge_note}."
            )
        else:
            yield f"Leave README.md alone, as this isn't {REPOSITORY}."

    def check(self) -> None:
        """Raise when something that making the video needs isn't there."""
        for tool in ("ffmpeg", "gh", "git"):
            if not shutil.which(tool):
                raise DemoError(f"{tool} isn't installed")
        DemoChecks.read(ROOT / "demo")
        if self.video.suffix != ".mp4":
            raise DemoError(f"{self.video} has to end in .mp4")
        listing = ["git", "status", "--porcelain", "--untracked-files=all"]
        status = run([*listing, "--", "demo"], cwd=ROOT)
        if "?? " in status:
            raise DemoError(
                "demo/ has untracked files, which would be left out:"
                " git add or remove them"
            )
        if self.is_project and status:
            raise DemoError("demo/ has uncommitted changes: commit or drop them")
        if self.is_project:
            remote = f"https://github.com/{self.repository}.git"
            run(["git", "fetch", "--quiet", remote, "main"], cwd=ROOT)
            newer = ["git", "rev-list", "HEAD..FETCH_HEAD", "--", "demo"]
            # A squash merge of this branch is a new commit with the same files.
            differ = ["git", "diff", "--name-only", "HEAD", "FETCH_HEAD", "--", "demo"]
            if run(newer, cwd=ROOT) and run(differ, cwd=ROOT):
                raise DemoError("main has newer changes to demo/: bring them in first")
        if "libx264" not in run(["ffmpeg", "-hide_banner", "-encoders"]):
            raise DemoError("ffmpeg has no libx264, which encodes the video")
        check_scopes(run(["gh", "api", "--include", "user"]))
        # Without asking again, as a mistyped name stays wrong.
        if not GitHub(self.repository).may_push():
            raise DemoError(f"gh's account may not push to {self.repository}")
        if self.links_readme:
            # Only a must for the project: a free private repository, to try
            # this on, can't have it.
            if self.is_project and not GitHub(self.repository).allows_auto_merge():
                raise DemoError(f"{self.repository} doesn't allow auto-merge")
            # That main's README has the markers.
            try:
                with_link(GitHub(self.repository).readme(), "")
            except DemoError as error:
                raise DemoError(f"on {self.repository}'s main, {error}") from error
        identity_variables()
        if self.links_readme:
            with tempfile.TemporaryDirectory() as directory:
                Branches(pathlib.Path(directory), "").check_signing()

    def approved(self, umask: int = -1) -> bool:
        """Whether to upload the video, asking when there is a terminal to."""
        if self.yes:
            return True
        print(f"Recorded {self.video}", flush=True)
        # Not stdout, which can be piped to a log with someone still there.
        if not (sys.stdin.isatty() and sys.stderr.isatty()):
            print("Not asking, as stdin and stderr aren't both a terminal.")
            return False
        if opener := shutil.which("xdg-open"):
            # Not waited for, as it can last as long as the player it starts.
            subprocess.Popen(
                [opener, str(self.video)],
                stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                start_new_session=True,
                # The player's own files aren't for this user alone.
                umask=umask,
            )
        # A key pressed while recording would answer before the video is seen.
        termios.tcflush(sys.stdin, termios.TCIFLUSH)
        question = "Upload it?"
        if self.links_readme:
            question = (
                "Upload it, and open a PR that links it in README.md, with"
                f" {self.auto_merge_note}?"
            )
        return typer.confirm(question, err=True)

    def publish(
        self,
        upload_video: Callable[[], str],
        link: Callable[[str], str | None],
        umask: int = -1,
    ) -> str | None:
        """Upload the video and link it, when approved, and give its URL."""
        if not self.approved(umask):
            return None
        url = upload_video()
        # At once, as what follows can fail or be interrupted.
        print(f"Uploaded: {url}", flush=True)
        if not self.links_readme:
            return url
        try:
            pull = link(url)
        except (DemoError, OSError) as error:
            raise DemoError(
                f"the video was uploaded, but linking it in README.md failed: {error}"
            ) from error
        if pull:
            print(f"Pull request: {pull}")
        else:
            print("main's README.md already has the link, so no pull request.")
        return url

    def open_readme_pull_request(
        self, github: GitHub, url: str, demo_number: int
    ) -> str | None:
        """Put the link on main through a pull request, and give its URL."""
        with tempfile.TemporaryDirectory() as directory:
            remote = f"https://github.com/{self.repository}.git"
            if not Branches(pathlib.Path(directory), remote).push_link(url):
                return None
        try:
            pull = github.open_readme_pull_request(demo_number)
        except DemoError as error:
            raise DemoError(
                f"{README_BRANCH} is pushed: open its pull request by hand if there"
                f" is none: {error}"
            ) from error
        try:
            signature = github.verification(README_BRANCH)
            if not signature.verified:
                print(
                    f"GitHub doesn't verify the commit's signature ({signature.reason}),"
                    f" so main's rules would keep {pull} from merging."
                )
            if github.allows_auto_merge():
                github.auto_merge(pull)
            else:
                print(f"{self.repository} doesn't allow auto-merge: merge {pull}.")
        except DemoError as error:
            raise DemoError(f"{pull} isn't set to auto-merge: {error}") from error
        return pull

    def make(self) -> str | None:
        """Make the video, and give its URL if it was uploaded."""
        github = GitHub(self.repository)
        checks = DemoChecks.read(ROOT / "demo")
        failed = self.video.with_suffix(".failed.png")
        # The profile and the frames are for this user alone.
        umask = os.umask(0o077)
        run(
            [sys.executable, "-P", "-m", "playwright", "install", "chromium"],
            timeout=1800,
        )
        with sync_api.sync_playwright() as playwright:
            browser = Browser(playwright, self.profile)
            sign_in(browser, self.account)
            with tempfile.TemporaryDirectory() as directory:
                remote = f"https://github.com/{self.repository}.git"
                branches = Branches(pathlib.Path(directory), remote)
                sha = branches.push(
                    ROOT / "demo",
                    demo_files(),
                    lambda first: self.wait_for_run(github, first, checks.job),
                )
            if github.pull_request() is None:
                github.open_pull_request()
            pull = self.wait_for_head(github, sha)
            logging.info("recording pull request #%d at %s", pull.number, sha)
            with (
                tempfile.TemporaryDirectory() as directory,
                browser.open(headless=True) as context,
            ):
                film = Film(pathlib.Path(directory))
                page = context.new_page()
                Recording(
                    page, film, github, pull, checks, failed, self.timing
                ).record()
                film.encode(self.video)
            logging.info("recorded %s", self.video)

            def upload_video() -> str:
                with browser.open(headless=True) as context:
                    page = context.new_page()
                    try:
                        return upload(
                            page, github, pull.number, self.video, self.account
                        )
                    except (sync_api.Error, AssertionError, DemoError) as error:
                        raise page_failure(page, failed, error) from error

            return self.publish(
                upload_video,
                lambda url: self.open_readme_pull_request(github, url, pull.number),
                umask,
            )

    def wait_for_run(self, github: GitHub, sha: str, job: str) -> None:
        if github.pull_request() is None:
            return  # No pull request, so no run until it is opened.
        poll(
            lambda: any(run.name == job for run in github.check_runs(sha)) or None,
            f"no run started for {sha}",
            120,
        )

    def wait_for_head(self, github: GitHub, sha: str) -> PullRequest:
        def updated() -> PullRequest | None:
            pull = github.pull_request()
            return pull if pull and pull.head.sha == sha else None

        return poll(updated, f"no pull request had {sha} as its head", 120)


def state_home() -> pathlib.Path:
    configured = os.environ.get("XDG_STATE_HOME", "")
    path = pathlib.Path(configured)
    return path if path.is_absolute() else pathlib.Path.home() / ".local/state"


# Typer drops the app's epilog when there is only one command.
@cli.command(epilog=DEV_EPILOG)
def cli_run(
    repository: Annotated[
        str, typer.Option(help="OWNER/NAME of where the demo pull request is.")
    ] = REPOSITORY,
    account: Annotated[
        str, typer.Option(help="The account the browser views and uploads as.")
    ] = ACCOUNT,
    profile: Annotated[
        pathlib.Path | None,
        typer.Option(help="The browser's profile, which holds its session."),
    ] = None,
    video: Annotated[
        pathlib.Path, typer.Option(help="Where to write the video, an .mp4.")
    ] = ROOT / ".cache/demo-video/demo.mp4",
    lead: Annotated[
        float, typer.Option(min=0, help="Seconds shown before the first check.")
    ] = Timing.lead,
    result: Annotated[
        float, typer.Option(min=0, help="Seconds on the checks' results.")
    ] = Timing.result,
    failure: Annotated[
        float, typer.Option(min=0, help="Seconds on the failed check.")
    ] = Timing.failure,
    finding: Annotated[
        float, typer.Option(min=0, help="Seconds on the finding in the diff.")
    ] = Timing.finding,
    apply: Annotated[
        bool, typer.Option("--apply", help="Do it, rather than only say.")
    ] = False,
    yes: Annotated[
        bool, typer.Option("--yes", help="Upload the video without asking.")
    ] = False,
    link_readme: Annotated[
        bool,
        typer.Option(
            "--link-readme",
            help="Open the README's pull request on another --repository too.",
        ),
    ] = False,
    verbose: Annotated[bool, typer.Option("--verbose", "-v")] = False,
) -> None:
    """Make the demo video of checkmuxer's checks on a pull request."""
    if verbose:
        logging.root.setLevel(logging.DEBUG)
    demo = Demo(
        repository=repository,
        account=account,
        profile=profile or state_home() / "checkmuxer/demo-video/profile",
        video=video.resolve(),
        timing=Timing(lead, result, failure, finding),
        yes=yes,
        link_readme=link_readme,
    )
    try:
        demo.check()
        if not apply:
            for line in demo.plan(GitHub(repository).pull_request()):
                print(f"Would: {line}")
            print("Run with --apply to do it.")
            return
        url = demo.make()
        print(f"Video: {url}" if url else f"Not uploaded. Video: {demo.video}")
    except (DemoError, OSError, sync_api.Error) as error:
        logging.error("%s", error)
        raise typer.Exit(1) from None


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


def test_readme_has_the_markers() -> None:
    linked = with_link((ROOT / "README.md").read_text(), "https://video")
    assert "-next-line MD034 -->\nhttps://video\n\n" + MARKER_END in linked


def test_link_replaces_the_one_before() -> None:
    readme = f"a\n{MARKER_BEGIN}\n\nold\n\n{MARKER_END}\nb\n"
    linked = with_link(readme, "new")
    assert "old" not in linked
    assert with_link(linked, "new") == linked


@pytest.mark.parametrize("readme", ["", MARKER_BEGIN, MARKER_END + MARKER_BEGIN])
def test_link_needs_both_markers(readme: str) -> None:
    with pytest.raises(DemoError, match="lacks"):
        with_link(readme, "new")


def a_film(directory: pathlib.Path, *times: float) -> Film:
    film = Film(directory)
    for at in times:
        film.add(
            {
                "data": b"jpeg",
                "timestamp": at * 1000,
                "viewportWidth": 1,
                "viewportHeight": 1,
            }
        )
    return film


def test_only_the_accounts_own_comment_counts() -> None:
    other = Comment(id=1, body="https://video", user=User(login="someone"))
    ours = Comment(id=2, body="https://video", user=User(login="Test-A"))
    assert not posted([other], "test-a", "https://video")
    assert posted([other, ours], "test-a", "https://video")


def test_api_response_of_another_shape(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setitem(globals(), "run", lambda *_, **__: '[[{"id": 1}]]')
    with pytest.raises(DemoError, match=r"comments.* isn't as expected"):
        GitHub("o/r").comments(1)


def test_film_shows_only_the_kept_spans(tmp_path: pathlib.Path) -> None:
    film = a_film(tmp_path, 1, 2, 4, 9, 12)
    film.keep(3, 6)
    film.keep(10, 11)
    shown = [(path.name, length) for path, length in film.shown()]
    # The frame already on screen opens each span.
    assert shown == [("000001.jpg", 1), ("000002.jpg", 2), ("000003.jpg", 1)]


def test_film_without_a_frame(tmp_path: pathlib.Path) -> None:
    film = a_film(tmp_path, 5)
    film.keep(1, 2)
    with pytest.raises(DemoError, match="no frame"):
        list(film.shown())


@pytest.mark.parametrize("size", [UPLOAD_LIMIT, UPLOAD_LIMIT + 1])
def test_video_has_to_fit_the_upload_limit(
    size: int, tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    video = tmp_path / "demo.mp4"

    def encode(_: list[str], **__: float) -> str:
        video.write_bytes(bytes(size))
        return ""

    monkeypatch.setattr(sys.modules[__name__], "run", encode)
    film = a_film(tmp_path, 1)
    film.keep(1, 2)
    if size > UPLOAD_LIMIT:
        with pytest.raises(DemoError, match="over GitHub's"):
            film.encode(video)
    else:
        film.encode(video)
    listing = (tmp_path / "frames.txt").read_text()
    assert listing == "file '000000.jpg'\nduration 1.000\nfile '000000.jpg'\n"


def test_poll_outlasts_a_failed_command() -> None:
    answers = iter([CommandError("HTTP 502"), None, 7])

    def ask() -> int | None:
        answer = next(answers)
        if isinstance(answer, CommandError):
            raise answer
        return answer

    assert poll(ask, "no answer", 60, lambda _: None) == 7


def test_command_gets_no_input() -> None:
    assert run(["cat"], timeout=5) == ""


def test_command_writes_no_colours(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("CLICOLOR_FORCE", "1")
    # Not all of env, as a failure would print it, tokens included.
    assert run(["sh", "-c", 'printf %s "${CLICOLOR_FORCE-}"']) == ""


def test_command_that_hangs() -> None:
    with pytest.raises(CommandError, match="didn't finish within"):
        run(["sleep", "60"], timeout=0.1)


def test_poll_gives_up_with_the_last_error() -> None:
    def ask() -> None:
        raise CommandError("HTTP 502")

    with pytest.raises(DemoError, match="no answer within 0s: HTTP 502"):
        poll(ask, "no answer", 0, lambda _: None)


def test_demo_has_what_the_video_shows() -> None:
    """Fails when demo/ changes in a way the script can't follow."""
    checks = DemoChecks.read(ROOT / "demo")
    assert len(checks.reported) > 1, "the video shows a check that passes"
    assert checks.job not in checks.reported
    ast.parse((ROOT / "demo" / CHANGED_FILE).read_text())


def test_demo_checks_follow_the_project(tmp_path: pathlib.Path) -> None:
    workflows = tmp_path / ".github/workflows"
    workflows.mkdir(parents=True)
    (workflows / "ci.yaml").write_text("name: CI/PR\njobs: {all: {}}\n")
    (tmp_path / "Taskfile.yml").write_text(
        "tasks:\n  validate:\n    cmds: [{task: types}, {task: lint}, {task: test}]\n"
        "  lint: ruff check\n"
    )
    checks = DemoChecks.read(tmp_path)
    assert checks.results == {"types": "success", "lint": "failure", "all": "failure"}
    listed = "CI/PR / lint (pull_request) failing after 5s"
    assert checks.label("lint", "failing").match(listed)
    assert not checks.label("lint", "failing").match(listed.replace("lint", "all"))


@pytest.mark.parametrize(
    ("taskfile", "message"),
    [
        ("tasks: {check: {cmds: [{task: lint}]}}", "change VALIDATE_TASK"),
        ("tasks: {validate: {cmds: [{task: lint}, echo]}}", "only `task:` commands"),
        ("tasks: {validate: {cmds: [{task: ruff}]}}", "change FAILING_CHECK"),
        ("tasks: [", "isn't as expected"),
    ],
)
def test_demo_the_script_cannot_follow(
    taskfile: str, message: str, tmp_path: pathlib.Path
) -> None:
    workflows = tmp_path / ".github/workflows"
    workflows.mkdir(parents=True)
    (workflows / "checks.yml").write_text("name: Checks\njobs: {validate: {}}\n")
    (tmp_path / "Taskfile.yml").write_text(taskfile)
    with pytest.raises(DemoError, match=message):
        DemoChecks.read(tmp_path)


@pytest.mark.parametrize(
    ("source", "expected"),
    [
        ('"""Doc."""\n\nx = 1\n', '"""Doc."""\n\nimport os\n\nx = 1\n'),
        ('"""Doc.\n\nMore.\n"""\n', '"""Doc.\n\nMore.\n"""\n\nimport os\n'),
        ("x = 1\n", "import os\n\nx = 1\n"),
        ("#!/bin/x\n# (c)\n\nx = 1\n", "#!/bin/x\n# (c)\n\nimport os\n\nx = 1\n"),
        (
            '"""Doc."""\n\nfrom __future__ import annotations\n',
            '"""Doc."""\n\nfrom __future__ import annotations\n\nimport os\n',
        ),
    ],
)
def test_unused_import(source: str, expected: str) -> None:
    assert with_unused_import(source) == expected


def test_branches(tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch) -> None:
    for role in ("AUTHOR", "COMMITTER"):
        monkeypatch.setenv(f"GIT_{role}_NAME", "Test")
        monkeypatch.setenv(f"GIT_{role}_EMAIL", "test@example.com")
    remote = tmp_path / "remote.git"
    run(["git", "init", "--quiet", "--bare", str(remote)])
    monkeypatch.setenv("GIT_DIR", str(tmp_path / "another.git"))
    config = tmp_path / "gitconfig"
    config.write_text(f'[url "{tmp_path}/elsewhere"]\n  insteadOf = {remote}\n')
    monkeypatch.setenv("GIT_CONFIG_GLOBAL", str(config))
    monkeypatch.setenv("GIT_CONFIG_COUNT", "1")
    monkeypatch.setenv("GIT_CONFIG_KEY_0", f"url.{tmp_path}/elsewhere.insteadOf")
    monkeypatch.setenv("GIT_CONFIG_VALUE_0", str(remote))

    replaced: list[str] = []

    def push(name: str) -> str:
        work = tmp_path / name
        work.mkdir()
        branches = Branches(work, str(remote))
        return branches.push(ROOT / "demo", demo_files(), replaced.append)

    def git(*args: str) -> str:
        return run(["git", *args], cwd=remote).strip()

    head = push("first")
    base = git("rev-parse", BASE_BRANCH)
    assert git("rev-parse", HEAD_BRANCH) == head
    assert git("rev-parse", f"{head}^") == base
    added = git("diff", base, head)
    assert "+import os" in added
    assert git("diff", "--name-only", base, head) == CHANGED_FILE
    assert git("ls-tree", head, "bin/ruff").startswith("100755")
    # Another run keeps the unchanged base, and the head is new again.
    monkeypatch.setenv("GIT_COMMITTER_DATE", "2030-01-01T00:00:00Z")
    again = push("second")
    assert again != head
    assert git("rev-parse", BASE_BRANCH) == base
    assert len(replaced) == 1  # Only when the base changed.
    assert replaced[0] not in (head, again)


@pytest.mark.parametrize("from_page", [False, True])
def test_page_failure(from_page: bool, tmp_path: pathlib.Path) -> None:
    error = sync_api.Error("timed out") if from_page else DemoError("checks failed")

    class Closed:
        url = "https://page"

        def screenshot(self, **_: object) -> None:
            raise sync_api.Error("closed")

    failure = str(page_failure(Closed(), tmp_path / "s.png", error))  # type: ignore[arg-type]
    assert ("pages may have changed" in failure) is from_page
    assert str(error) in failure
    assert "Screenshot" not in failure


def test_command_line_is_a_dry_run(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(Demo, "check", lambda _: None)
    monkeypatch.setattr(GitHub, "pull_request", lambda _: None)

    def make(_: Demo) -> str:
        raise AssertionError("made a video without --apply")

    monkeypatch.setattr(Demo, "make", make)
    result = typer.testing.CliRunner().invoke(cli, [])
    assert result.exit_code == 0, result.output
    assert "Would: Open a draft pull request" in result.output
    assert "in a comment on it" in result.output
    assert "Open a pull request into main" in result.output
    assert "with auto-merge." in result.output


def test_token_needs_the_workflow_scope() -> None:
    check_scopes("HTTP/2.0 200 OK\r\nX-Oauth-Scopes: repo, workflow\r\n\r\n{}")
    check_scopes("HTTP/2.0 200 OK\r\n\r\n{}")
    with pytest.raises(DemoError, match="workflow scope"):
        check_scopes("HTTP/2.0 200 OK\r\nX-Oauth-Scopes: repo, gist\r\n\r\n{}")


def test_signing_is_checked(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    for role in ("AUTHOR", "COMMITTER"):
        monkeypatch.setenv(f"GIT_{role}_NAME", "Test")
        monkeypatch.setenv(f"GIT_{role}_EMAIL", "test@example.com")
    options = ["-c", "gpg.program=false", "-c", "gpg.format=openpgp"]
    monkeypatch.setattr(sys.modules[__name__], "signing_options", lambda: options)
    with pytest.raises(DemoError, match="can't sign"):
        Branches(tmp_path, "").check_signing()


def test_video_has_to_be_an_mp4(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(shutil, "which", lambda tool: tool)  # CI has no ffmpeg.
    demo = Demo("o/r", ACCOUNT, tmp_path, tmp_path / "demo.webm")
    with pytest.raises(DemoError, match="has to end in"):
        demo.check()


def test_dry_run_reports_what_is_missing(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    def check(_: Demo) -> None:
        raise DemoError("ffmpeg isn't installed")

    monkeypatch.setattr(Demo, "check", check)
    # Not through CliRunner, which can't run what logs under pytest's log_cli.
    with pytest.raises(typer.Exit) as raised:
        cli_run()
    assert raised.value.exit_code == 1
    assert "Would:" not in capsys.readouterr().out


def test_timing_options(monkeypatch: pytest.MonkeyPatch) -> None:
    seen: list[Timing] = []

    def make(demo: Demo) -> str:
        seen.append(demo.timing)
        return "url"

    monkeypatch.setattr(Demo, "check", lambda _: None)
    monkeypatch.setattr(Demo, "make", make)
    runner = typer.testing.CliRunner()
    options = ["--lead=1", "--result=2", "--failure=3"]
    options += ["--finding=4", "--apply"]
    assert runner.invoke(cli, options).exit_code == 0
    assert runner.invoke(cli, ["--apply"]).exit_code == 0
    assert seen == [Timing(1, 2, 3, 4), Timing()]
    assert runner.invoke(cli, ["--lead=-1"]).exit_code == 2


def test_readme_of_this_repository_only() -> None:
    here = pathlib.Path()
    demo = Demo("o/r", ACCOUNT, here, here)
    assert not demo.links_readme
    assert "Leave README.md alone" in list(demo.plan(None))[-1]
    assert dataclasses.replace(demo, link_readme=True).links_readme


def test_link_is_pushed_from_main(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    for role in ("AUTHOR", "COMMITTER"):
        monkeypatch.setenv(f"GIT_{role}_NAME", "Test")
        monkeypatch.setenv(f"GIT_{role}_EMAIL", "test@example.com")
    remote = tmp_path / "remote.git"
    run(["git", "init", "--quiet", "--bare", str(remote)])
    key = tmp_path / "key"
    run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(key)])
    # Over whatever the maintainer's own config says.
    settings = {
        "gpg.format": "ssh",
        "gpg.ssh.program": "ssh-keygen",
        "user.signingkey": str(key),
    }
    monkeypatch.setenv("GIT_CONFIG_COUNT", str(len(settings)))
    for index, (name, value) in enumerate(settings.items()):
        monkeypatch.setenv(f"GIT_CONFIG_KEY_{index}", name)
        monkeypatch.setenv(f"GIT_CONFIG_VALUE_{index}", value)

    def branches(name: str) -> Branches:
        (tmp_path / name).mkdir()
        return Branches(tmp_path / name, str(remote))

    def git(*args: str) -> str:
        return run(["git", *args], cwd=remote)

    main = branches("main")
    main.git("init", "--quiet")
    (main.directory / "README.md").write_text(f"a\n{MARKER_BEGIN}\n{MARKER_END}\n")
    main.commit("first")
    main.git("push", "--quiet", str(remote), "HEAD:refs/heads/main")

    assert branches("one").push_link("https://one")
    assert branches("two").push_link("https://two")
    # One commit on main, whatever was on the branch before.
    assert git("rev-parse", f"{README_BRANCH}^") == git("rev-parse", "main")
    assert git("diff", "--name-only", "main", README_BRANCH) == "README.md\n"
    assert "https://two" in git("show", f"{README_BRANCH}:README.md")
    assert "BEGIN SSH SIGNATURE" in git("cat-file", "commit", README_BRANCH)

    git("update-ref", "refs/heads/main", README_BRANCH)
    assert not branches("three").push_link("https://two")


@pytest.mark.parametrize("found", [True, False])
def test_readme_pull_request_is_reused(
    found: bool, monkeypatch: pytest.MonkeyPatch
) -> None:
    pull = PullRequest(number=7, title="t", head=Head(sha="s")) if found else None
    monkeypatch.setattr(GitHub, "pull_request", lambda *_: pull)
    created: list[list[str]] = []

    def create(args: list[str], **_: object) -> str:
        created.append(args)
        return "https://github.com/o/r/pull/8\n"

    monkeypatch.setattr(sys.modules[__name__], "run", create)
    url = GitHub("o/r").open_readme_pull_request(3)
    assert url == f"https://github.com/o/r/pull/{7 if found else 8}"
    [args] = created
    assert args[2] == ("edit" if found else "create")
    assert args[-1] == "The video of https://github.com/o/r/pull/3."
    assert not any("--draft" in args for args in created)


@pytest.mark.parametrize("allowed", [True, False])
def test_readme_pull_request_auto_merges(
    allowed: bool,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    merged: list[str] = []
    monkeypatch.setattr(Branches, "push_link", lambda *_: True)
    monkeypatch.setattr(Branches, "__init__", lambda *_: None)
    monkeypatch.setattr(GitHub, "open_readme_pull_request", lambda *_: "pull")
    monkeypatch.setattr(GitHub, "allows_auto_merge", lambda _: allowed)
    unverified = Verification(verified=False, reason="unsigned")
    monkeypatch.setattr(GitHub, "verification", lambda *_: unverified)
    monkeypatch.setattr(GitHub, "auto_merge", lambda _, url: merged.append(url))
    here = pathlib.Path()
    demo = Demo(REPOSITORY, ACCOUNT, here, here)
    assert demo.open_readme_pull_request(GitHub(REPOSITORY), "url", 1) == "pull"
    assert merged == (["pull"] if allowed else [])
    assert "signature (unsigned)" in capsys.readouterr().out


def test_failed_pull_request_keeps_the_video_url(
    capsys: pytest.CaptureFixture[str],
) -> None:
    def link(_: str) -> str:
        raise CommandError("HTTP 502")

    here = pathlib.Path()
    demo = Demo(REPOSITORY, ACCOUNT, here, here, yes=True)
    with pytest.raises(DemoError, match=r"linking it in README\.md failed: HTTP 502"):
        demo.publish(lambda: "https://video", link)
    assert "Uploaded: https://video" in capsys.readouterr().out


@pytest.mark.parametrize(
    ("yes", "terminal", "answer", "uploaded"),
    [
        (False, True, True, True),
        (False, True, False, False),
        (False, False, True, False),
        (True, False, False, True),
    ],
)
def test_upload_needs_a_yes(
    yes: bool,
    terminal: bool,
    answer: bool,
    uploaded: bool,
    tmp_path: pathlib.Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    opened: list[list[str]] = []
    monkeypatch.setattr(sys.stdin, "isatty", lambda: terminal)
    monkeypatch.setattr(sys.stderr, "isatty", lambda: terminal)
    flushed: list[object] = []
    monkeypatch.setattr(termios, "tcflush", lambda stream, _: flushed.append(stream))
    monkeypatch.setattr(shutil, "which", lambda tool: tool)
    monkeypatch.setattr(subprocess, "Popen", lambda args, **_: opened.append(args))
    questions: list[str] = []

    def confirm(question: str, **_: object) -> bool:
        questions.append(question)
        return answer

    monkeypatch.setattr(typer, "confirm", confirm)
    linked: list[str] = []
    video = tmp_path / "demo.mp4"
    video.write_bytes(b"video")
    demo = Demo(REPOSITORY, ACCOUNT, tmp_path, video, yes=yes)
    url = demo.publish(lambda: "https://video", linked.append)
    assert url == ("https://video" if uploaded else None)
    assert linked == (["https://video"] if uploaded else [])
    assert video.exists()
    asked = terminal and not yes
    assert opened == ([["xdg-open", str(video)]] if asked else [])
    assert bool(flushed) is asked
    assert ["with auto-merge?" in question for question in questions] == [True] * asked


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
