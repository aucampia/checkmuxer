# Terraform

The Terraform here keeps its state in this repository's git, as
`infra/tf/terraform.tfstate` on the orphaned `tfstate` branch, through
[terraform-backend-git](https://github.com/plumber-cd/terraform-backend-git).
Run it through the `tf` task, which needs a GitHub token:

```console
GITHUB_TOKEN="$(gh auth token)" task tf -- plan
GITHUB_TOKEN="$(gh auth token)" task tf -- apply
```

`task check` runs `terraform fmt -check` and `terraform validate` without a
backend, in a data directory of their own, so they never touch the state.

CI plans a pull request, applies `main` once it is merged, and weekly
[records what changed outside Terraform and fails if `main` and GitHub
differ](#refreshing-the-state), so there is usually nothing to run by hand.

## Plans on pull requests

The [`Terraform` workflow](../../.github/workflows/terraform.yml) plans each
pull request to `main` that changes this directory, the `tf` task's file or the
workflow, and [tfcmt](https://suzuki-shunsuke.github.io/tfcmt/) keeps the plan,
or the error that stopped it, in one comment on the pull request. On pull
requests from forks and Dependabot, whose token can't comment, it is in the
run's job summary instead.

The plan compares the pull request with the recorded state, not with GitHub, so
it doesn't show settings changed outside Terraform, but does show changes merged
to `main` and not yet applied. A change made outside Terraform shows once a
[refresh](#refreshing-the-state) or an apply has recorded it. Only data sources
and the resources that `import` blocks name are read from GitHub, and CI's token
can't read every setting of the latter.

The job uses only the workflow's own token, takes no lock and writes no state,
and `init` fails on a provider that `.terraform.lock.hcl` doesn't have.

Some pull requests get no new plan, and any comment they have stays as it was:

- **No change left**: a push that drops the last change to those files starts no
  run.
- **New base**: a pull request retargeted to `main` is planned on its next push.
- **Tools and `Taskfile.yml`**: a change to only `.mise.toml` and `mise.lock`,
  such as a new Terraform version, or to the root `Taskfile.yml` isn't planned.
- **Merge conflict**: GitHub starts no run until a push resolves it.
- **Early failure**: a run that fails before it gets to Terraform shows only as
  a failed check.

The same plan by hand:

```console
GITHUB_TOKEN="$(gh auth token)" task tf:plan
```

CI runs `task tf:plan:post-comment`, which also posts the comment. It runs by
hand too, with `PR=123`, or with `COMMENT_FILE=/tmp/plan.md` to append the
comment to a file instead. Both tasks plan the code that is checked out. For the
plan CI makes, that is the pull request rebased onto `main`, since CI plans the
two merged. Read the pull request's changes first: they run with your token.

A failed plan doesn't block merging: a check that is skipped on other pull
requests can't be a required one.

## Applying from CI

The [`Terraform` workflow](../../.github/workflows/terraform.yml) applies the
current `main` on each push to `main` that changes this directory, the `tf`
task's file or the workflow. That includes merges, such as Renovate's updates of
the workflow's actions. It also applies when run by hand, where a dry run,
the default, only plans:

```console
gh workflow run terraform.yml
gh workflow run terraform.yml --field dry-run=false
```

The apply job runs in the `shared` environment, so only a run on `main` gets the
credentials of [the App it runs as](../../docs/github.md#repo-admin-app). It
checks out `main` as it is when the job starts, plans against GitHub while
holding the state lock, and applies that saved plan, which Terraform refuses if
the state changed in between. It takes the lock anew for each of the two. The
plan and the result are in the run's log and job summary, which are public.

The apply plans anew, so it can differ from the plan on the pull request: it
refreshes from GitHub, so it also reverts settings changed outside Terraform,
and it includes whatever else reached `main` since. Nothing waits for anyone to
read it.

Some merges apply nothing:

- **Other files**: a merge that changes none of those three, such as one of only
  `.mise.toml` and `mise.lock` with a new Terraform version, or of the root
  `Taskfile.yml`. The next apply uses it.
- **Skipped CI**: GitHub starts no run for a push whose commit message has
  [`[skip ci]` or the like](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/skip-workflow-runs).

A dry run plans as the apply does, so it also shows settings changed outside
Terraform. It changes no setting, but writes to the lock branch.

Applies and [refreshes](#refreshing-the-state) run one at a time and in turn,
and none is cancelled by a later one.

### When an apply fails

A failed plan or apply fails the run, and `main` stays ahead of GitHub until an
apply succeeds. GitHub notifies only whoever triggered the run, so after a merge
made by an App, such as Renovate's, nobody hears of it. Only if `main` and
GitHub are left differing does the weekly [refresh](#refreshing-the-state) fail
too. To see how recent runs ended:

```console
gh run list --workflow terraform.yml --branch main
```

A run that hit the job's time limit shows as `cancelled`, not `failure`.

The run's job summary and log have the error. An apply that fails partway keeps
the changes it made. Then:

- **A fault in the Terraform or the workflow**: fix it in a pull request, whose
  merge applies again. One that changes only other files, such as `.mise.toml`
  and `mise.lock`, starts no run, so then run the workflow with `dry-run=false`.
- **Anything else**, such as an outage or a missing permission of the App: put
  it right, then run the workflow with `dry-run=false`. Re-running the failed
  run also applies `main` as it is by then, unless it was a dry run, but with
  the workflow file of its own commit.
- **A lock left behind**: delete its branch first, as
  [Things to know](#things-to-know) says. A plan, apply, `task tf:refresh` or
  `task tf:plan:check` by hand takes the same lock, except `task tf:plan` and
  `task tf:plan:post-comment`, so one running during a merge can fail the
  merge's apply.

### Applying by hand

The same two steps by hand start with a plan of the code that is checked out:

```console
GITHUB_TOKEN="$(gh auth token)" task tf:plan:save
```

Read it, then apply it, which asks for no confirmation. It applies the plan as
saved, even if the checked-out code has changed since:

```console
GITHUB_TOKEN="$(gh auth token)" task tf:apply:saved
```

Merge whatever you apply by hand, with these tasks or `task tf -- apply`, since
the next apply from `main` reverts what `main` doesn't have.

## Refreshing the state

The
[`Terraform refresh` workflow](../../.github/workflows/terraform-refresh.yml)
records in the state what changed on GitHub outside Terraform in what it
manages, such as a setting changed in the UI. It runs every Monday, and by hand:

```console
gh workflow run terraform-refresh.yml
```

It runs `apply -refresh-only` on the current `main` while holding the state
lock, as [the App the apply runs as](../../docs/github.md#repo-admin-app) and in
the same `shared` environment. It changes the state only, no setting on GitHub.
The run's log and job summary, which are public, say what changed, or that
nothing did. The summary leaves out resources where only the `etag` differs, as
the rulesets' does on every read. It can list what nobody changed, such as an
attribute the state didn't have yet, after a first apply or a provider update.
Resources that aren't in the state, such as a ruleset added in the UI, aren't
read.

A recorded change that the Terraform disagrees with then shows in the next plan
of a pull request that changes the Terraform, as one the apply would revert, and
the next apply does revert it. To keep the change, make the Terraform match it
in a pull request. Merge that before anything else that applies. That covers the
settings the Terraform sets, and some it leaves unset, such as the repository's
homepage. Others it leaves unset, such as whether commits made on the web need a
sign-off, are the provider's to fill in, so a change to one is kept. The plan
shows which is which.

After recording, the workflow plans `main` against GitHub and fails if the plan
has any change. It applies nothing. That catches a recorded change that the
Terraform disagrees with, and a merge that was never applied, such as one whose
apply failed. GitHub
[notifies whoever last changed the schedule](https://docs.github.com/en/actions/concepts/workflows-and-actions/notifications-for-workflow-runs)
of a failed scheduled run. The job summary tells the outcomes apart:

- **No difference**: the run succeeds.
- **`main` and GitHub differ**: the run fails, and the summary has the plan.
  Change the Terraform to match GitHub, as above, or
  [apply `main`](#applying-from-ci). A run that was queued ahead of the apply
  of a new merge also ends this way. It needs nothing done if the plan has only
  what that merge changed and its apply succeeds.
- **The refresh or the plan failed**: the run fails, and the summary has the
  error. Neither changes a setting. Run it again once the cause is put right,
  after [deleting a lock left behind](#things-to-know).

The same by hand, with your own token, refreshes with the code that is checked
out:

```console
GITHUB_TOKEN="$(gh auth token)" task tf:refresh
GITHUB_TOKEN="$(gh auth token)" task tf:plan:check
```

`task tf:refresh` only records, and succeeds whatever it finds.
`task tf:plan:check` is the comparison, which exits with an error on a
difference; with `task --exit-code`, a difference is 2 and a failed plan isn't.

Run them only from an up-to-date `main`: another provider version can write
state that CI can't read, and `task tf:plan:check` compares the checked-out
code with GitHub, though its outcome says `main`.

## Bootstrapping a new repository

The state lives in the repository Terraform creates, so the first apply runs
with local state, and the state moves into git once the repository and its
`tfstate` branch exist. Two tasks do this, run by hand with a GitHub token:

1. Create the repository with local state. `task tf:bootstrap` uses a data
   directory of its own, `.terraform/bootstrap`, so an earlier `task tf`'s
   backend settings don't apply, refuses to run if `infra/tf` already has
   local state, and targets only `github_repository.checkmuxer`, since the
   rest needs `main` pushed first:

   ```console
   GITHUB_TOKEN="$(gh auth token)" task tf:bootstrap
   ```

2. Push `main` first, then an empty orphaned `tfstate` branch. GitHub takes the
   first branch pushed to a new repository as its default, and the ruleset that
   the next step creates blocks direct pushes to `main`. A push in the first
   seconds after the repository is created can fail with "Repository ... is
   disabled" and a 403. It passes when retried a moment later. In
   `aucampia/checkmuxer`, pushing `main` also starts an apply, which fails for
   lack of the App's credentials.
   `PREK_ALLOW_NO_CONFIG=1` lets prek's pre-commit hook pass on the empty
   branch, which has no hook config.

   ```console
   git push --set-upstream origin main
   git switch --orphan tfstate
   PREK_ALLOW_NO_CONFIG=1 git commit --allow-empty --message "chore: start the Terraform state"
   git push --set-upstream origin tfstate
   git switch main
   ```

3. Move the local state into git and apply the rest. `task tf:migrate-state`
   drops `task tf`'s record of its last backend, so
   `init -migrate-state -force-copy` takes the local state as the one to move
   rather than a stale `tfstate` branch, runs a full `apply`, then
   `plan -detailed-exitcode`, and deletes the local state files only when
   nothing is left to change. The release App and the App `aucampia-repo-admin`
   aren't installed yet, and GitHub refuses an App as a bypass actor until it
   is, so first comment out their `bypass_actors` blocks, the two
   `"Integration"` ones, in [`github.tf`](github.tf). Step 4 restores them:

   ```console
   GITHUB_TOKEN="$(gh auth token)" task tf:migrate-state
   ```

   If its `apply` fails, fix the cause and run the task again.

4. Make [the settings Terraform can't](../../docs/github.md) and install
   `aucampia-repo-admin` on the repository, then restore each App's
   `bypass_actors` block once it is installed, and run `task tf -- apply`
   again. For a newly registered App, set the block's `actor_id` to its App ID.

This was tried with Terraform 1.17.3 and terraform-backend-git 0.1.12,
against a local bare repository standing in for GitHub and `terraform_data`
resources standing in for the repository.

For a repository that already exists, an `import` block for it takes the place
of `task tf:bootstrap`, and the first `task tf -- apply` imports it. That apply
also removes every collaborator and invitation that has no `user` block in
[`github.tf`](github.tf), and its plan doesn't list them, so first add a block
for each to keep. Register
and install [the release App](../../docs/github.md#release-app) and
[the repo admin App](../../docs/github.md#repo-admin-app) before that apply,
which makes them bypass actors. For a newly registered App, first set the
`actor_id` of its `bypass_actors` block to its App ID. Set the release App's
secret and variables after the apply, which creates their environment, and make
the rest of [those settings](../../docs/github.md) then too.

## Secrets

Keep secrets out of the state, so the branch can be as public as the rest of
the repository. Use write-only arguments, such as `secret_data_wo`, or set
the values by hand.

Collaborators and pending invitations aren't kept secret, not even those of
people invited outside Terraform. An apply or a refresh records their usernames
in the state, and the branch's history keeps them. Plans, which are in public
run logs, job summaries and pull request comments, can show them too.

## Things to know

- Only repository admins and the App `aucampia-repo-admin` can write the
  `tfstate` branch and the lock branches, so `task tf -- apply` and
  `task tf -- plan` need the token of one. With another token, only
  `task tf -- plan -refresh=false -lock=false` works, which plans from the state
  alone: GitHub shows a ruleset's bypass actors only to those who can change it.
- The backend settings are flags in the `tf` task, because
  terraform-backend-git 0.1.12 ignores its own `.hcl` config file, since
  viper dropped HCL in 1.20.
- terraform-backend-git 0.1.12 authors every commit it pushes, state
  updates and locks alike, as the local user at the local host name,
  [from `user.Current()` and `os.Hostname()`](https://github.com/plumber-cd/terraform-backend-git/blob/v0.1.12/storages/git/git.go#L445-L455),
  and nothing overrides that. So on Linux the `tf` task runs it under
  `unshare --user --map-root-user --uts` with the host name
  `terraform-backend-git`, and its commits are authored
  `Super User <root@terraform-backend-git>`. On other systems it runs as
  it is, and its commits carry the local user and host name. So it does on
  GitHub's Ubuntu runners, where AppArmor blocks `unshare --user` and the user
  is only `runner`, so the apply job first sets the runner's host name to
  `terraform-backend-git`, and its commits are authored
  `runner <runner@terraform-backend-git>`.
- A run that is killed can leave its lock behind as a branch. Its
  `force-unlock` fails in 0.1.12, so delete the lock branch by hand once
  nothing else is running.
- Record provider hashes for every platform the project is run on, as in
  `terraform providers lock -platform=linux_amd64 -platform=linux_arm64
  -platform=darwin_amd64 -platform=darwin_arm64`.
