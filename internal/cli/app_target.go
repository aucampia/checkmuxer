package cli

import (
	"errors"
	"fmt"
	"regexp"
)

var repoPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// targetFlags are the flags that name a repository or an organization.
type targetFlags struct {
	Repo        string `help:"The repository, OWNER/NAME."                                                placeholder:"OWNER/NAME" xor:"target"`
	CurrentRepo bool   `help:"The working directory's repository, as gh repo view finds it."              xor:"target"`
	Org         string `help:"The organization ORG as a whole."                                           placeholder:"ORG"        xor:"target"`
	CurrentOrg  bool   `help:"The organization that owns the working directory's repository, as a whole." xor:"target"`
}

func (t targetFlags) validate() error {
	n := 0
	for _, set := range []bool{t.Repo != "", t.CurrentRepo, t.Org != "", t.CurrentOrg} {
		if set {
			n++
		}
	}

	if n == 0 {
		return errors.New("give one of --repo, --current-repo, --org or --current-org")
	}

	if t.Repo != "" && !repoPattern.MatchString(t.Repo) {
		return fmt.Errorf("--repo %q isn't OWNER/NAME", t.Repo)
	}

	return nil
}

// target is a repository, OWNER/NAME, or an organization.
type target struct {
	repo string
	org  string
}

// resolveTarget resolves the host and the target, from the working
// directory's repository for --current-repo and --current-org.
func (s *appSession) resolveTarget(t targetFlags) (target, error) {
	if !t.CurrentRepo && !t.CurrentOrg {
		if err := s.resolveHost(""); err != nil {
			return target{}, err
		}

		return target{repo: t.Repo, org: t.Org}, nil
	}

	repo, host, err := s.currentRepo()
	if err != nil {
		return target{}, err
	}

	if err := s.resolveHost(host); err != nil {
		return target{}, err
	}

	if t.CurrentRepo {
		return target{repo: repo}, nil
	}

	owner, _ := splitRepo(repo)

	acct, err := s.account(owner)
	if err != nil {
		return target{}, err
	}

	if acct.Type != ghTypeOrganization {
		return target{}, fmt.Errorf("--current-org: %s, the owner of %s, is a personal account, not an organization", owner, repo)
	}

	return target{org: owner}, nil
}

// requireOrg refuses an organization target that is a personal account,
// and returns the organization's id.
func (s *appSession) requireOrg(org string) (int64, error) {
	acct, err := s.account(org)
	if err != nil {
		return 0, err
	}

	if acct.Type != ghTypeOrganization {
		return 0, fmt.Errorf("--org %s is a personal account, which has no account-wide secrets or installation; use --repo", org)
	}

	return acct.ID, nil
}
