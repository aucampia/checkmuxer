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
   disabled" and a 403. It passes when retried a moment later.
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
   nothing is left to change. The release App isn't installed yet, and GitHub
   refuses it as a bypass actor until it is, so first comment out its
   `bypass_actors` block, the `"Integration"` one, in [`github.tf`](github.tf).
   Step 4 restores it:

   ```console
   GITHUB_TOKEN="$(gh auth token)" task tf:migrate-state
   ```

4. Make the settings Terraform can't, listed below, then restore the
   `bypass_actors` block and run `task tf -- apply` again.

This was tried with Terraform 1.17.3 and terraform-backend-git 0.1.12,
against a local bare repository standing in for GitHub and `terraform_data`
resources standing in for the repository.

For a repository that already exists, an `import` block for it takes the
place of `task tf:bootstrap`, and the first `task tf -- apply` imports it.
Register and install the release App, as below, before that apply, which makes
it a bypass actor; set its variable and secret after it, since the apply
creates their environment.

## Settings made by hand

The provider can't manage these, so they're set in the repository's
settings after the first full apply:

- Install a checkmuxer GitHub App on the repository and give it the app's
  variables and `CHECKMUXER_APP_PRIVATE_KEY` secret, from a checkout of it,
  with `setup` when the owner has no app yet, and `install` when it has:

  ```console
  checkmuxer github app setup --current-repo --apply
  checkmuxer github app install --current-repo --apply
  ```

  The key stays out of Terraform, so it stays out of the state.

- Register a GitHub App for making releases, with write access to contents,
  issues and pull requests, generate a private key for it and install it on the
  repository. Then give the `release` environment its client ID and private key,
  and delete the key file. Terraform manages the environment, but not its
  variables or secrets:

  ```console
  gh variable set RELEASE_APP_CLIENT_ID --env release --body CLIENT_ID
  gh secret set RELEASE_APP_PRIVATE_KEY --env release < PRIVATE_KEY.pem
  rm PRIVATE_KEY.pem
  ```

  The `release tags` ruleset lets the App bypass it, by the App ID in
  [`github.tf`](github.tf), to create release tags; bypassing covers moving and
  deleting them too. For a newly registered App, set `actor_id` there to its App
  ID. GitHub takes the App as a bypass actor only once it is installed on the
  repository, so install it before applying.

- Turn on private vulnerability reporting, which `SECURITY.md` points
  reporters at
  ([integrations/terraform-provider-github#2399](https://github.com/integrations/terraform-provider-github/issues/2399)).

- Under Actions, require approval for fork pull request workflows from all
  outside contributors.

Some settings aren't available on GitHub Free, so they're left out:

- Secret scanning's non-provider patterns and AI detection need GitHub
  Secret Protection.
- Rulesets' commit metadata rules, such as author and committer email
  patterns, need an organization on GitHub Enterprise. Commits use the
  noreply address through each committer's own git config instead.

## Secrets

Keep secrets out of the state, so the branch can be as public as the rest of
the repository. Use write-only arguments, such as `secret_data_wo`, or set
the values by hand.

## Things to know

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
  it is, and its commits carry the local user and host name.
- A run that is killed can leave its lock behind as a branch. Its
  `force-unlock` fails in 0.1.12, so delete the lock branch by hand once
  nothing else is running.
- Record provider hashes for every platform the project is run on, as in
  `terraform providers lock -platform=linux_amd64 -platform=linux_arm64
  -platform=darwin_amd64 -platform=darwin_arm64`.
