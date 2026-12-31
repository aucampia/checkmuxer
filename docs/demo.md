# Demo branches

Maintaining the branches behind the demo PRs, which stay open for good. None of
the demo PRs is ever merged, marked ready for review or reviewed. The video
script's [README PR](#the-video), from `demo/video-link`, isn't one of them: it
opens ready for review and set to auto-merge, without the `demo` label.

- **`demo/pass`**: one commit on `main` that adds an empty `.demo`, so every
  check passes and its report shows.
- **`demo/fail`**: one commit on `main` that adds an empty `.demo` and breaks
  every check on purpose, one breakage per check, so every check fails.
- **`demo/video-base`**: only the demo project, [`demo/`](../demo/) copied to
  the root.
- **`demo/video`**: one commit on `demo/video-base` with an unused import. Its
  PR is what the demo video shows.

Every demo PR carries the `demo` label, which
[Terraform](../infra/tf/README.md) creates. Add it to a new one, such as one the
video script opens:

```sh
gh pr edit NUMBER --repo aucampia/checkmuxer --add-label demo
```

## The video

[`scripts/demo-video.py`](../scripts/demo-video.py) makes `demo/video-base` and
`demo/video` from `demo/`: it commits what changed onto the first and
force-pushes the second. Never edit them by hand: change `demo/` instead. It
opens the draft PR when there is none, records it while its checks run and, once
you say so, uploads the video in a comment on it and opens a PR, set to
auto-merge, that puts the link in the [README](../README.md).

### When to record again

- `demo/` changes, including the version of task it pins, but not for a new
  version of mise alone.
- What checkmuxer shows on a PR changes: check names, titles, summaries or
  annotations.
- GitHub's pages have changed enough that the video looks dated.

### Changing the demo project

The script reads the names of the workflow, its job and the checks, and their
order, from `demo/`, so it needs no change when these are renamed, added or
reordered, except for `lint`. That check fails on the unused import and so ends
the job, and the video shows the checks up to it, so at least one has to come
before it. What the script does fix is in constants at its top: the
task the job runs, the check that fails and the file that gets the import. Its
tests, which `task test` runs, fail when `demo/` no longer has these, or has
more than one workflow or job.

The [README](../README.md) shows the project too. `task check` fails when its
copy of `demo/Taskfile.yml` is stale, but what it says about that file, its
workflow and its `.mise.toml` are written by hand, so change those there as
well.

### Recording

It needs Linux with a desktop, `ffmpeg` with libx264, `gh` signed in as someone
who may push to the repository, and `uv`. `gh`'s token needs the `workflow`
scope, as the branches hold a workflow: `gh auth refresh --scopes workflow` adds
it. git has to sign your commits with a key GitHub knows, as `main` takes no
unsigned commit, the README PR's included. It signs a throwaway commit to check
that, in a dry run too, so it may ask for your passphrase or key. The script
installs the Chromium it drives.

```console
task demo:video                # says what it would do
task demo:video -- --apply
```

How long the video lingers on each page is an option, such as `--failure 6` for
six seconds on the failed check: `task demo:video -- --help` lists them.

After recording, it opens `.cache/demo-video/demo.mp4` with `xdg-open` and asks
whether to upload it. Watch it first. On a no, it uploads nothing, leaves the
README alone and keeps the file; the demo branches stay pushed. Without a
terminal on stdin and stderr, as with `2>&1 | tee`, it doesn't ask or upload.
`--yes` uploads without asking.
There is no way to upload a kept file: run it again.

After an upload, the PR the script printed merges by itself once it meets
`main`'s rules. It commits the link onto the repository's `main`, on
`demo/video-link`, and leaves your checkout as it was. While that PR is open, a
new video updates it.

To try a change to the script, run it on a repository of your own, with
`--repository OWNER/NAME`, which leaves the README alone. It has to be public,
or one that `--account` can comment on. Add `--link-readme` to try the README's
PR there too; that repository's `README.md` on `main` needs the two markers:

```markdown
<!-- demo-video:begin -->
<!-- demo-video:end -->
```

A repository that doesn't allow auto-merge gets the PR without it; one that
does, but whose `main` has no rules, gets it merged at once.

### Signing in

The browser views, uploads and comments as `aucampia-test-a`, or `--account`,
never a personal account. When its saved session has expired, a window opens:
sign in there, with the 2FA code, within 15 minutes.

The session is a credential. It is in the browser profile at
`~/.local/state/checkmuxer/demo-video/profile`, under `XDG_STATE_HOME` when
set, which only its owner can read. Delete that directory to sign out.

### When GitHub's pages have changed

The script stops, says what it didn't find and saves a screenshot of the page to
`.cache/demo-video/demo.failed.png`. Fix what it looks for in its `Recording`
class, or in `upload` when the comment fails. The overview page is a preview, so
it is the likeliest to move.

A run that says the first check started before the page was ready only needs
running again.

## The passing and failing demo PRs

Rebase both onto `main` when needed; they needn't be rebased each time `main`
moves:

```sh
git fetch origin
git switch -C demo/pass origin/demo/pass &&
  git rebase origin/main &&
  git push --force-with-lease=demo/pass:OLD_SHA origin HEAD
git switch -C demo/fail origin/demo/fail &&
  git rebase origin/main &&
  git push --force-with-lease=demo/fail:OLD_SHA origin HEAD
git switch --detach origin/main
```

`switch -C` resets each local demo branch to the one on `origin`, discarding any
unpushed commits on it. OLD_SHA is what `git rev-parse origin/demo/<x>` prints
right after the fetch, so the push fails rather than overwriting a change made
meanwhile. The last line frees `demo/fail` for other worktrees; it detaches
because `git switch main` fails where another worktree has `main` checked out.
A conflict is usually in `go.sum`, where both sides add lines: keep both, and
check with `go mod verify`. After `git rebase --continue`, run that branch's
`git push` line by itself: its `switch -C` would discard the rebase. Then run
the rest of the block.

### A new check

When a new check is added to `task check` or `task validate`, add a breakage
for it to the commit on `demo/fail`, amending it. If `demo/fail` predates the
check, rebase it onto `main` first, as above.

```sh
git fetch origin &&
  git switch -C demo/fail origin/demo/fail
```

If that fails, stop. Read OLD_SHA again after this fetch, make the breakage and
`git add` it, then:

```sh
[ "$(git branch --show-current)" = demo/fail ] &&
  git commit --amend --no-edit --no-verify &&
  git push --force-with-lease=demo/fail:OLD_SHA origin HEAD &&
  git switch --detach origin/main
```

`--no-verify` is needed because the pre-commit hooks run the checks on the
staged files, and so refuse a breakage. It skips every pre-commit hook, and
also the commit-msg hook that refuses a message naming a coding agent. The
pre-push hook still refuses such a commit, provided the hooks are installed
(`task configure`).

After either recipe's push, wait for CI: every check passes on the passing PR
and fails on the failing one. In the main checkout, run `git switch main` too.
