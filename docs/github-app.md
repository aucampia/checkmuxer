# GitHub App

What the `github app` commands rely on GitHub for, and why they behave as
they do, for whoever changes them next. [`cli.md`](cli.md#github-app) says
what each command does.

## The model

- **One app per owner.** A private app can only be installed on the account
  that owns it, so each user or organization that wants checkmuxer's checks
  has an app of its own, and the commands find the app by the repository's
  owner and server.
- **Keys named by fingerprint.** A key is never shown, logged or passed on a
  command line. It is named by the `SHA256:` fingerprint of its DER public
  key, the name the app's settings page gives it, and goes to GitHub
  encrypted with the holder's public key.
- **Key stores.** The key GitHub makes when the app is registered goes to one
  place: nowhere (`none`), the organization's secret (`org`), a file
  (`file`), or the system keyring (`keyring`). With `file` and `keyring` the
  key is at hand to sign calls as the app, which saves browser steps.
- **Credentials.** A repository, or an organization, given the app holds its
  id, client id, slug and key fingerprint as variables, and the key as the
  secret `CHECKMUXER_APP_PRIVATE_KEY`. The variables let anyone with access
  find the app and see which key a holder has, without the key.
- **GitHub is the truth about holders.** What holds a key is read from the
  fingerprint variables on GitHub. The App record, `apps.yaml` in the data
  directory, is a cache of it, and of the app's ids, so it can be lost, or be on
  another computer, without harm.
- **Orphaned keys.** A key nothing holds any more still signs as the app
  until it is deleted on GitHub. The commands warn about it, open the page
  to delete it, and track it as orphaned until `key forget` drops it.

## What GitHub offers and refuses

Tried in the test accounts between 2026-12-16 and 2026-12-18 with gh 2.108.0,
except where another version is named.

Apps and keys:

- No API registers, deletes or lists an app's registration, or creates,
  lists or deletes its keys. Registering is the manifest flow, and the rest
  is done on the app's settings pages, so these are browser steps.
- `GET /app`, signed with a JWT from the app's key, with the client id or
  the numeric id as `iss`, gives the app's id, slug, client id and owner. A
  key and either id identify the app and check that the key is its.
- A deleted key is refused at once: `GET /app` signed with it is 401. A
  deleted app gives 404, "Integration not found", within seconds, although
  the page says the deletion is queued. `delete` waits for that 404.
- `GET /apps/SLUG` is 404 for a private app, with gh's token, without one,
  and with the app's JWT, so a slug alone can't be turned into the ids.
- The private keys are on the app's "Credentials" page,
  `SERVER/settings/apps/SLUG/key_pairs`, or
  `SERVER/organizations/ORG/settings/apps/SLUG/key_pairs`. "New key"
  downloads `SLUG.YYYY-MM-DD.private-key.pem`, dated in UTC, to the browser's
  download directory with mode `0644`, which is why the commands move it at
  once. The last key can't be deleted until another is made, and an app can
  have up to 25.
- The manifest flow may send the browser back to `http://127.0.0.1`, as the
  first run of `setup` showed.

Installations:

- A first installation is made in the browser only, at
  `SERVER/apps/SLUG/installations/new`. For an organization's private app it
  goes straight to the organization's install page, with "All repositories"
  picked by default. `SERVER/apps/SLUG/installations/new/permissions` takes
  `suggested_target_id`, the owner's id, and `repository_ids[]`, up to 100
  repository ids, and opens the page with the owner and "Only select
  repositories" with those repositories picked, or "All repositories" without
  them
  ([GitHub's docs](https://docs.github.com/en/apps/creating-github-apps/about-creating-github-apps/migrating-oauth-apps-to-github-apps)).
  Tried on 2026-12-19 with private apps of a user and of an organization:
  `install` opens it this way, and names the choice it picked.
- gh's own token (`gho_`) is refused on `/user/installations`, which adds
  and removes repositories of an installation (tried with gh 2.107.0), so
  that is a browser step too.
- Signed as the app, `GET /repos/OWNER/NAME/installation` and
  `GET /orgs/ORG/installation` give the installation and its
  `repository_selection` at once, without an `x-poll-interval` header;
  `install` polls them every 5 seconds. An installation token lists its
  repositories with `GET /installation/repositories`, which tells whether a
  repository is its last. `DELETE /app/installations/ID` uninstalls, and
  needs the app's JWT.
- `GET /orgs/ORG/installations` with gh's token and `admin:org` lists an
  organization's installations with `app_id`, `app_slug` and `client_id`,
  which is how an app is found with no record and no variables.

Secrets and variables:

- A secret's value goes to GitHub as `encrypted_value`, a libsodium sealed
  box to the holder's public key, from
  `GET /repos/OWNER/NAME/actions/secrets/public-key` or
  `GET /orgs/ORG/actions/secrets/public-key`, with that key's `key_id`.
- An organization secret or variable can be visible to no repository yet:
  `PUT /orgs/ORG/actions/secrets/NAME` and
  `POST /orgs/ORG/actions/variables` take `"selected_repository_ids": []`.
  `PUT` and
  `DELETE /orgs/ORG/actions/{secrets,variables}/NAME/repositories/ID` then add
  and remove a repository, without the secret's value.
- `PUT /orgs/ORG/actions/secrets/NAME` with `visibility` `selected` and no
  `selected_repository_ids` leaves the secret visible to no repository,
  whatever it was visible to before, so setting it again names them again.
  `PATCH /orgs/ORG/actions/variables/NAME` with only `name` and `value` keeps
  the variable's repositories. Both tried with gh 2.108.0.
- `POST /repos/OWNER/NAME/actions/variables` is 409 for a variable that is
  there; `PATCH /repos/OWNER/NAME/actions/variables/NAME` then updates it, as
  `gh variable set` does.
- Personal accounts have no account-wide Actions secrets, so `--org` refuses
  a user.
- On GitHub Free, a private repository gets neither the organization's
  secret nor its variable in a workflow run, even when selected for both. A
  repository secret and variable of the same names win over the
  organization's, which is why `install` won't let a repository's own
  secret shadow the organization's without `--force`.
- `GET /repos/OWNER/NAME/actions/variables/NAME` is 404 when the variable
  isn't set. Listing a repository's variables is one call, so reading the
  holders is one call to list the owner's repositories and one per
  repository.
- `GET /orgs/ORG/actions/...` and `GET /orgs/ORG/installations` need
  `admin:org` on gh's token.

Accounts and repositories:

- `GET /users/NAME` gives `type` `User` or `Organization`.
- `GET /repos/OWNER/NAME` gives `permissions.admin` for gh's user and
  `archived`, and is 404 when gh's user can't see it, as are its Actions
  variables. A classic token's 404 lists its scopes in `X-OAuth-Scopes`.
- `GET /user/memberships/orgs/ORG` gives `role`, `admin` for an owner, who
  sees every repository of the organization, and `state`.
- `gh repo view` in a checkout with two remotes, no `gh repo set-default` and
  no terminal picks one without asking, so `--current-repo` stops instead.
  `GH_REPO` wins over both.
- `gh auth status --json hosts` lists the hosts gh is logged in to, with
  each one's user and scopes, and exits 0 when it is logged in to none.
- `gh auth token --hostname HOST` prints the token `gh api` calls the host
  with: both take it from gh's `ActiveToken` for the host
  ([`token.go`](https://github.com/cli/cli/blob/v2.108.0/pkg/cmd/auth/token/token.go),
  [`http_client.go`](https://github.com/cli/cli/blob/v2.108.0/api/http_client.go)),
  so `GH_TOKEN` or `GITHUB_TOKEN` for `github.com` and `*.ghe.com`, and
  `GH_ENTERPRISE_TOKEN` or `GITHUB_ENTERPRISE_TOKEN` for other hosts, win
  over the stored one, as for `gh` itself. It exits 1, "no oauth token found
  for HOST", for a host it has none for. gh 2.108.0 may refresh a token it
  stores, revoking the old one, so checkmuxer reads it again after a 401.

## Browser steps

What has no API is done in the browser, on the page the command opens or
prints:

- **Registering** the app: the manifest form, posted from a local page.
- **Installing** the app, or changing which repositories it is on: the install
  page, or the installation's settings page. With the key at hand, `install`
  polls as the app and goes on by itself; without it, it waits for Enter, and
  without a terminal it stops, printing the URL. `--installed` takes the app to
  be installed instead, where there is no key to check with, unless the
  organization's installations don't have the app.
- **Uninstalling** when the repository isn't the installation's only one,
  or no key is at hand: the installation's settings page. With the key and
  the last repository, `DELETE /app/installations/ID` does it.
- **Generating a key**: the private keys page; the command waits for the
  download.
- **Deleting a key**: the private keys page.
- **Deleting the app**: the app's Advanced settings page, which uninstalls it
  everywhere.

## Rate limits

checkmuxer calls GitHub one call at a time, through one client,
`internal/github`'s, with `gh`'s token or signed as the app, changes
included. On a rate limit it stops at once,
without retrying, saying which call hit it and, when GitHub says, when it
resets. No call to GitHub, and no change, follows the one that hit it, but
for keeping a new key and recording an app GitHub registered, as
[`cli.md`](cli.md#github-app) says. Reading
the holders costs one call per repository of the owner, so `key list`,
`key rotate`, `uninstall` and `delete` cost more on an owner with many
repositories. Pacing runs of many commands, as the integration tests do, is
the caller's job.

## Checking a fact again

- **What needs no browser**: `task test:integration` runs the commands
  against the test accounts, as [`CONTRIBUTING.md`](../CONTRIBUTING.md)
  says, among them whether the organization's secret reaches a private
  repository on GitHub Free.
- **What needs a browser**: register a throwaway app with
  `checkmuxer github app create --key-store file --apply` as a test user,
  and check by hand: the install page's defaults, a key's download name and
  mode on "New key", `GET /app` signed with a deleted key (401) and after
  deleting the app (404). Delete the app and its key files afterwards.
