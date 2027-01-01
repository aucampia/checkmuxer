resource "github_repository" "checkmuxer" {
  name        = "checkmuxer"
  description = "Splits one monolithic CI job into fine-grained GitHub checks."
  visibility  = "public"

  topics = [
    "ci",
    "ci-cd",
    "cli",
    "code-quality",
    "continuous-integration",
    "developer-tools",
    "github-actions",
    "github-checks",
    "go-task",
    "sarif",
  ]

  has_issues      = true
  has_discussions = false
  has_projects    = false
  has_wiki        = false

  allow_merge_commit = false
  allow_squash_merge = true
  # "Pull request title and description" in the settings UI.
  squash_merge_commit_title   = "PR_TITLE"
  squash_merge_commit_message = "PR_BODY"
  allow_rebase_merge          = false
  allow_auto_merge            = true
  delete_branch_on_merge      = true
  # "Always suggest updating pull request branches" in the settings UI.
  allow_update_branch = true

  # Free on public repositories. Non-provider patterns and AI detection need
  # GitHub Secret Protection, so they stay off (see docs/github.md).
  security_and_analysis {
    secret_scanning {
      status = "enabled"
    }
    secret_scanning_push_protection {
      status = "enabled"
    }
  }

  lifecycle {
    prevent_destroy = true
  }
}

# github_issue_label manages this label alone: the others, some made by
# Renovate and release-please, stay unmanaged.
resource "github_issue_label" "demo" {
  repository  = github_repository.checkmuxer.name
  name        = "demo"
  description = "Demonstrates checkmuxer; never merged"
  color       = "5319e7"
}

# The complete list of collaborators besides the owner: with no user blocks,
# none. An apply removes any others and cancels their invitations. Apps have
# access of their own (see docs/github.md).
resource "github_repository_collaborators" "checkmuxer" {
  repository = github_repository.checkmuxer.name
}

resource "github_repository_vulnerability_alerts" "checkmuxer" {
  repository = github_repository.checkmuxer.name
  enabled    = true
}

# The tfstate branch can be pushed before main, which makes GitHub take it
# as the default. Needs main pushed, so the bootstrap's first apply leaves it
# out (see README.md).
resource "github_branch_default" "checkmuxer" {
  repository = github_repository.checkmuxer.name
  branch     = "main"
}

resource "github_repository_dependabot_security_updates" "checkmuxer" {
  repository = github_repository.checkmuxer.name
  enabled    = true

  depends_on = [github_repository_vulnerability_alerts.checkmuxer]
}

resource "github_workflow_repository_permissions" "checkmuxer" {
  repository                       = github_repository.checkmuxer.name
  default_workflow_permissions     = "read"
  can_approve_pull_request_reviews = false
}

resource "github_actions_repository_permissions" "checkmuxer" {
  repository           = github_repository.checkmuxer.name
  enabled              = true
  allowed_actions      = "all"
  sha_pinning_required = true
}

# The base repository roles' IDs, which rulesets take as bypass actors. The
# provider's role data sources only work for organizations.
locals {
  repository_role_ids = {
    maintain = 2
    write    = 4
    admin    = 5
  }
}

data "github_app" "github_actions" {
  slug = "github-actions"
}

moved {
  from = github_repository_ruleset.main
  to   = github_repository_ruleset.default_branch
}

# Needs main pushed, since a push to main has to come first (see README.md).
resource "github_repository_ruleset" "default_branch" {
  name        = "default branch"
  repository  = github_repository.checkmuxer.name
  target      = "branch"
  enforcement = "active"

  conditions {
    ref_name {
      include = ["~DEFAULT_BRANCH"]
      exclude = []
    }
  }

  # The repository admin role, so the operator can still push directly.
  bypass_actors {
    actor_type  = "RepositoryRole"
    actor_id    = local.repository_role_ids.admin
    bypass_mode = "always"
  }

  rules {
    deletion                = true
    non_fast_forward        = true
    required_linear_history = true
    required_signatures     = true

    # No approvals: the only maintainer can't approve their own PRs.
    pull_request {
      required_approving_review_count   = 0
      required_review_thread_resolution = true
      allowed_merge_methods             = ["squash"]
    }

    # The validate job's own check, which covers every check of the code a PR
    # runs but the action jobs', left out as they depend on GitHub's releases,
    # and pr-title's, which checks the title releases are made from.
    # Both pinned to GitHub Actions, so checkmuxer's App can't satisfy them.
    required_status_checks {
      strict_required_status_checks_policy = false
      required_check {
        context        = "validate"
        integration_id = data.github_app.github_actions.id
      }
      required_check {
        context        = "pr-title"
        integration_id = data.github_app.github_actions.id
      }
    }
  }

  depends_on = [github_branch_default.checkmuxer]
}

# Only admins and the release App can create, move or delete release tags,
# since the Go module proxy keeps each version as it first saw it.
resource "github_repository_ruleset" "release_tags" {
  name        = "release tags"
  repository  = github_repository.checkmuxer.name
  target      = "tag"
  enforcement = "active"

  conditions {
    ref_name {
      include = ["refs/tags/v*"]
      exclude = []
    }
  }

  bypass_actors {
    actor_type  = "RepositoryRole"
    actor_id    = local.repository_role_ids.admin
    bypass_mode = "always"
  }

  # The release App, by its App ID. GitHub only takes it once it is installed
  # on the repository (see docs/github.md).
  bypass_actors {
    actor_type  = "Integration"
    actor_id    = 6448153
    bypass_mode = "always"
  }

  rules {
    creation = true
    update   = true
    deletion = true
  }
}

# Only admins and the repo admin App can write the Terraform state and its
# locks, since an apply destroys whatever a tampered state adds.
resource "github_repository_ruleset" "terraform_state" {
  name        = "terraform state"
  repository  = github_repository.checkmuxer.name
  target      = "branch"
  enforcement = "active"

  conditions {
    ref_name {
      # A lock's branch is locks/infra/tf/terraform.tfstate, which locks/** would
      # miss: ** only matches across slashes when a slash follows it. A branch
      # named locks would keep git from creating any lock.
      include = ["refs/heads/tfstate", "refs/heads/locks", "refs/heads/locks/**/*"]
      exclude = []
    }
  }

  bypass_actors {
    actor_type  = "RepositoryRole"
    actor_id    = local.repository_role_ids.admin
    bypass_mode = "always"
  }

  # The App aucampia-repo-admin, by its App ID. GitHub only takes it once it is
  # installed on the repository.
  bypass_actors {
    actor_type  = "Integration"
    actor_id    = 6473687
    bypass_mode = "always"
  }

  # Restricting updates covers force pushes too.
  rules {
    creation = true
    update   = true
    deletion = true
  }
}

# Holds the credentials of the GitHub App that makes releases, set by hand so
# the key stays out of the state (see docs/github.md). Only jobs running on main
# can use them. No reviewers: merging the release PR, by hand or weekly, is the
# approval.
resource "github_repository_environment" "release" {
  repository        = github_repository.checkmuxer.name
  environment       = "release"
  can_admins_bypass = false

  deployment_branch_policy {
    protected_branches     = false
    custom_branch_policies = true
  }

  # Destroying it would delete the secrets and variables set by hand.
  lifecycle {
    prevent_destroy = true
  }
}

resource "github_repository_environment_deployment_policy" "release_main" {
  repository     = github_repository.checkmuxer.name
  environment    = github_repository_environment.release.environment
  branch_pattern = "main"
}

# For the credentials of a GitHub App to apply the infrastructure shared between
# environments, which is this repository's GitHub settings. The credentials are
# set by hand so the key stays out of the state, and only jobs running on main
# can use them. The name says what its jobs change, so other environments can
# come beside it.
resource "github_repository_environment" "shared" {
  repository        = github_repository.checkmuxer.name
  environment       = "shared"
  can_admins_bypass = false

  deployment_branch_policy {
    protected_branches     = false
    custom_branch_policies = true
  }

  # Destroying it would delete the key set by hand.
  lifecycle {
    prevent_destroy = true
  }
}

resource "github_repository_environment_deployment_policy" "shared_main" {
  repository     = github_repository.checkmuxer.name
  environment    = github_repository_environment.shared.environment
  branch_pattern = "main"
}

# Holds the credentials of the GitHub App that Renovate runs as, set by hand so
# the key stays out of the state (see docs/github.md). Only jobs running on main
# can use them. No reviewers, so no run waits for anyone.
resource "github_repository_environment" "renovate" {
  repository        = github_repository.checkmuxer.name
  environment       = "renovate"
  can_admins_bypass = false

  deployment_branch_policy {
    protected_branches     = false
    custom_branch_policies = true
  }

  # Destroying it would delete the secrets and variables set by hand.
  lifecycle {
    prevent_destroy = true
  }
}

resource "github_repository_environment_deployment_policy" "renovate_main" {
  repository     = github_repository.checkmuxer.name
  environment    = github_repository_environment.renovate.environment
  branch_pattern = "main"
}
