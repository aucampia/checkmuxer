# GitHub settings Terraform can't make

The settings of [aucampia/checkmuxer](https://github.com/aucampia/checkmuxer)
that are made by hand. Terraform manages the rest: see
[`infra/tf/README.md`](../infra/tf/README.md), which also says when in a new
repository's setup to make these.

The commands need `gh` logged in as a repository admin, in a checkout of the
repository. The checks only read, and none shows a secret's value.

## GitHub Apps

Terraform can't register an app, generate its key or install it on an account.
The provider can add a repository to an existing installation, with
`github_app_installation_repository`, but GitHub's API for that takes only a
classic personal access token, which the `tf` task isn't run with.

The private keys stay out of Terraform because the provider would keep them in
the state, which is on a public branch. The variables beside each key belong to
it, so they're set with it, although Terraform could set variables.

An app's installations, and the repositories each is on, are at
<https://github.com/settings/installations>. `gh`'s token can't list them, so
that page is where to check an installation. This lists the Apps that had access
to checks when the head of `main` was pushed, so it misses a later install or
uninstall:

```console
gh api repos/aucampia/checkmuxer/commits/main/check-suites --jq '.check_suites[].app.slug'
```

### checkmuxer App

- **What**: a checkmuxer GitHub App installed on the repository, with the
  variables `CHECKMUXER_APP_ID`, `CHECKMUXER_APP_CLIENT_ID`,
  `CHECKMUXER_APP_SLUG` and `CHECKMUXER_APP_KEY_FINGERPRINT`, and the secret
  `CHECKMUXER_APP_PRIVATE_KEY`.

- **Why**: the [`validate` workflow](../.github/workflows/validate.yml) reports
  checkmuxer's checks as this App on pull requests from branches of this
  repository, except Dependabot's, which get no Actions secrets.

- **Set**: with `setup` when the owner has no App yet, and `install` when it
  has (see [`cli.md`](cli.md#github-app)):

  ```console
  checkmuxer github app setup --current-repo --apply
  checkmuxer github app install --current-repo --apply
  ```

- **Check**: the installation [as above](#github-apps), and:

  ```console
  gh variable list
  gh secret list
  ```

### Release App

- **What**: the App `aucampia-release-please`, registered under `aucampia` with
  write access to contents, issues and pull requests, and installed on this
  repository only. The `release` environment holds its secret
  `RELEASE_APP_PRIVATE_KEY` and variables `RELEASE_APP_CLIENT_ID`,
  `RELEASE_APP_ID`, `RELEASE_APP_SLUG` and `RELEASE_APP_KEY_FINGERPRINT`.

- **Why**: to make releases: to open the release PR, to merge it each week,
  since a merge made with `GITHUB_TOKEN` starts no release workflow, and to tag.
  The `release tags` ruleset lets the App bypass it, by its App ID in
  [`github.tf`](../infra/tf/github.tf), to create release tags; bypassing covers
  moving and deleting them too.

- **Set**:
  1. [Register an App](https://github.com/settings/apps/new), with its webhook
     inactive, the repository permissions **Contents**, **Issues** and
     **Pull requests** set to **Read and write**, and installable only on this
     account.

  2. On the App's settings page, generate a private key, which downloads it.

  3. Under **Install App**, install it on **Only select repositories**, with
     only `checkmuxer`.

  4. For a newly registered App, set the `actor_id` of the `"Integration"`
     bypass of the `release tags` ruleset in
     [`github.tf`](../infra/tf/github.tf) to its App ID. GitHub takes
     the App as a bypass actor only once it is installed on the repository.
     Restore that block first if the bootstrap commented it out. Then run
     `task tf -- apply`, as [`infra/tf/README.md`](../infra/tf/README.md) shows,
     and merge the change, or the next apply from `main` reverts it.

  5. Once the `release` environment exists, which Terraform creates, set the
     secret and variables, and delete the key file. The settings page shows the
     App ID, the client ID and the key's fingerprint, and the slug ends the
     App's public URL. The first command prints the key's fingerprint:

     ```console
     echo "SHA256:$(openssl rsa -in PRIVATE_KEY.pem -pubout -outform DER | openssl sha256 -binary | openssl base64)"
     gh secret set RELEASE_APP_PRIVATE_KEY --env release < PRIVATE_KEY.pem
     gh variable set RELEASE_APP_CLIENT_ID --env release --body CLIENT_ID
     gh variable set RELEASE_APP_ID --env release --body APP_ID
     gh variable set RELEASE_APP_SLUG --env release --body SLUG
     gh variable set RELEASE_APP_KEY_FINGERPRINT --env release --body SHA256:...
     rm PRIVATE_KEY.pem
     ```

  The [release workflow](../.github/workflows/release.yml) and the
  [`Merge release PR` workflow](../.github/workflows/merge-release-pr.yml) make
  a token of the App with the client ID and the private key; the other three
  variables only record which App and key these are.

- **Check**:

  ```console
  gh variable list --env release
  gh secret list --env release
  ```

  That the App is installed, which the `release tags` bypass needs, is at
  <https://github.com/settings/installations>: it has no access to checks, so
  the `check-suites` command [above](#github-apps) doesn't list it.

### Repo admin App

- **What**: the App `aucampia-repo-admin`, registered under `aucampia` and
  installed on this repository, with these repository permissions:
  - **Administration**, write: the repository's settings, collaborators,
    rulesets, environments, Actions permissions, vulnerability alerts and
    Dependabot security updates.
  - **Contents**, write: the Terraform state and its lock branches, and the
    merge settings, which GitHub shows only with this permission.
  - **Issues**, write: the `demo` label.
  - **Actions**, read: environments and their deployment branch policies.
  - **Metadata**, read: required of every App.

  The `shared` environment holds its secret `REPO_ADMIN_APP_PRIVATE_KEY` and
  variables `REPO_ADMIN_APP_CLIENT_ID`, `REPO_ADMIN_APP_ID`,
  `REPO_ADMIN_APP_SLUG` and `REPO_ADMIN_APP_KEY_FINGERPRINT`.

- **Why**: to apply [`infra/tf/`](../infra/tf/README.md#applying-from-ci) and
  [refresh its state](../infra/tf/README.md#refreshing-the-state) from CI, since
  a workflow's `GITHUB_TOKEN` can't have the Administration permission. It is
  named for what it can do, as Terraform is only its first user. The
  `terraform state` ruleset lets the App bypass it, by its App ID in
  [`github.tf`](../infra/tf/github.tf). Its key gives admin access to every
  repository the App is installed on.

- **Set**:
  1. [Register an App](https://github.com/settings/apps/new), with its webhook
     inactive, the repository permissions above, and installable only on this
     account.

  2. On the App's settings page, generate a private key, which downloads it.

  3. Under **Install App**, install it on **Only select repositories**, with
     only `checkmuxer`.

  4. For a newly registered App, set the `actor_id` of the `"Integration"`
     bypass of the `terraform state` ruleset in
     [`github.tf`](../infra/tf/github.tf) to its App ID. Restore that block
     first if the bootstrap commented it out. Then run `task tf -- apply`, as
     [`infra/tf/README.md`](../infra/tf/README.md) shows, and merge the change,
     or the next apply from `main` reverts it.

  5. Once the `shared` environment exists, which Terraform creates, set the
     secret and variables, and delete the key file. The values are found as for
     the [release App](#release-app):

     ```console
     gh secret set REPO_ADMIN_APP_PRIVATE_KEY --env shared < PRIVATE_KEY.pem
     gh variable set REPO_ADMIN_APP_CLIENT_ID --env shared --body CLIENT_ID
     gh variable set REPO_ADMIN_APP_ID --env shared --body APP_ID
     gh variable set REPO_ADMIN_APP_SLUG --env shared --body SLUG
     gh variable set REPO_ADMIN_APP_KEY_FINGERPRINT --env shared --body SHA256:...
     rm PRIVATE_KEY.pem
     ```

  The [`Terraform`](../.github/workflows/terraform.yml) and
  [`Terraform refresh`](../.github/workflows/terraform-refresh.yml) workflows
  make a token of the App with the client ID and the private key, for this
  repository only.

- **Check**:

  ```console
  gh variable list --env shared
  gh secret list --env shared
  ```

  That the App is installed is at <https://github.com/settings/installations>.

### Renovate App

- **What**: the App `aucampia-renovate`, installed on the repository. The
  `renovate` environment holds its secret `RENOVATE_APP_PRIVATE_KEY` and
  variables `RENOVATE_APP_CLIENT_ID`, `RENOVATE_APP_ID`, `RENOVATE_APP_SLUG`
  and `RENOVATE_APP_KEY_FINGERPRINT`.

- **Why**: the [`Renovate` workflow](../.github/workflows/renovate.yml) runs
  with a token of this App, which can write contents and workflows. Only jobs
  running on `main` can use the environment, so the workflow can only be run
  from `main`, and a change to it or to
  [`renovate-global.json5`](../renovate-global.json5) can't be tried by running
  the workflow on its branch. `task renovate:dry-run` tries the latter locally.

- **Set**:
  1. [Register an App](https://github.com/settings/apps/new), with its webhook
     inactive and these repository permissions: **Checks**, **Commit
     statuses**, **Contents**, **Issues**, **Pull requests** and **Workflows**
     set to **Read and write**, and **Dependabot alerts** to **Read-only**.

  2. On the App's settings page, generate a private key, which downloads it.

  3. Under **Install App**, install it on the repository.

  4. Once Terraform has created the `renovate` environment and limited it to
     `main`, which [the check below](#renovate-app) shows, set the secret and
     variables, and delete the key file. A workflow that names a missing
     environment creates it without the limit. The values are found as for
     the [release App](#release-app):

     ```console
     gh secret set RENOVATE_APP_PRIVATE_KEY --env renovate < PRIVATE_KEY.pem
     gh variable set RENOVATE_APP_CLIENT_ID --env renovate --body CLIENT_ID
     gh variable set RENOVATE_APP_ID --env renovate --body APP_ID
     gh variable set RENOVATE_APP_SLUG --env renovate --body SLUG
     gh variable set RENOVATE_APP_KEY_FINGERPRINT --env renovate --body SHA256:...
     rm PRIVATE_KEY.pem
     ```

  The workflow uses only the client ID and the private key.

  Without an App, the workflow takes a `RENOVATE_TOKEN` secret instead, which
  isn't set here: a personal access token with
  [the permissions Renovate lists](https://docs.renovatebot.com/modules/platform/github/#authentication),
  set with `gh secret set RENOVATE_TOKEN --env renovate`.

- **Check**: the installation [as above](#github-apps), and:

  ```console
  gh api repos/aucampia/checkmuxer/environments/renovate/deployment-branch-policies \
    --jq '.branch_policies[].name' # only main
  gh variable list --env renovate
  gh secret list --env renovate
  gh run list --workflow renovate.yml --limit 1
  ```

  Any branch can use a secret kept at the repository level, and the workflow
  falls back to one, so these must list no `RENOVATE_` names:

  ```console
  gh variable list
  gh secret list
  ```

### Claude App

- **What**: [Claude's GitHub App](https://github.com/apps/claude), installed on
  the repository.
- **Why**: it gives Claude access to the repository.
- **Set**: <https://github.com/apps/claude/installations/new>.
- **Check**: the installation [as above](#github-apps).

## Private vulnerability reporting

- **What and why**: on, since [`SECURITY.md`](../SECURITY.md) points reporters
  at it.

- **Set**:

  ```console
  gh api -X PUT repos/aucampia/checkmuxer/private-vulnerability-reporting
  ```

- **Check**:

  ```console
  gh api repos/aucampia/checkmuxer/private-vulnerability-reporting
  ```

- **Not Terraform**: the provider has no support
  ([integrations/terraform-provider-github#2399](https://github.com/integrations/terraform-provider-github/issues/2399)).

## Approval of fork pull request workflows

- **What**: workflows from fork pull requests of all outside contributors wait
  for approval.

- **Why**: so a stranger's code doesn't run in Actions before someone has
  looked at it.

- **Set**:

  ```console
  gh api -X PUT repos/aucampia/checkmuxer/actions/permissions/fork-pr-contributor-approval \
    -f approval_policy=all_external_contributors
  ```

- **Check**:

  ```console
  gh api repos/aucampia/checkmuxer/actions/permissions/fork-pr-contributor-approval
  ```

- **Not Terraform**: the provider, as of 6.13.0, has no resource for it.

## Immutable releases

- **What**: on. The assets and tag of a release published while it is on can't
  be changed afterwards.

- **Why**: so what people download as a version stays what was released.

- **Set**:

  ```console
  gh api -X PUT repos/aucampia/checkmuxer/immutable-releases
  ```

- **Check**:

  ```console
  gh api repos/aucampia/checkmuxer/immutable-releases
  ```

- **Not Terraform**: the provider has no support as of 6.13.0
  ([integrations/terraform-provider-github#2746](https://github.com/integrations/terraform-provider-github/issues/2746)).

## Left out on GitHub Free

- Secret scanning's non-provider patterns, AI detection and validity checks
  need GitHub Secret Protection.
- Rulesets' commit metadata rules, such as author and committer email
  patterns, need an organization on GitHub Enterprise. Commits use the noreply
  address through each committer's own git config instead.
