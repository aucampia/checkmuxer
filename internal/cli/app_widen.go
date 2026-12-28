package cli

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	gogh "github.com/google/go-github/v93/github"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// The one change of visibility, from selected repositories to all of them,
// which is the one place repositories are added to an organization secret's
// selection by setting the whole list.

// widenOrgCreds makes the organization's variables visible to all its
// repositories, and its secret, whose value isn't at hand, to each of its
// repositories now.
func (s *appSession) widenOrgCreds(org string, app *ghapp.App, orgVars map[string]string) error {
	for _, name := range appVars {
		if v, ok := orgVars[name]; ok {
			if err := s.setOrgVariable(org, name, v, visibilityAll, true); err != nil {
				return err
			}
		}
	}

	// Workflows need every variable that names the app.
	for _, kv := range missingIdentity(app, orgVars) {
		if err := s.setOrgVariable(org, kv[0], kv[1], visibilityAll, false); err != nil {
			return err
		}
	}

	sec := s.orgSecret(org)
	switch sec.state {
	case unknown:
		return sec.why
	case absent:
		return fmt.Errorf("%s's %s was deleted while waiting for the install; run this again", org, secretKey)
	case present:
	}

	if sec.value.Visibility == visibilityAll {
		return nil
	}

	repos, err := s.ownerRepos(org, true)
	if err != nil {
		return err
	}

	// A repository the secret is visible to already keeps it, even when the
	// listing leaves it out.
	selected := s.orgSelectedRepos(org, kindSecrets, secretKey)
	switch selected.state {
	case unknown, absent:
		return selected.why
	case present:
	}

	ids := selected.value

	for _, r := range repos {
		if !slices.Contains(ids, r.ID) {
			ids = append(ids, r.ID)
		}
	}

	if err := s.apiChange(selectOrgSecretRepos(org, ids)); err != nil {
		return s.orgCallError(err, "changing which repositories see "+org+"'s secret")
	}

	s.warnf("%s's secret is now visible to each of its %d repositories, but not to ones made later, since it can't be made visible to all without its value; "+
		"run this again, or `install --repo`, for those", org, len(ids))

	return nil
}

// selectOrgSecretRepos sets the whole list of repositories the
// organization's secret is visible to. A list read from a listing that
// left some out would take the secret from those, so only a change of
// visibility, which makes the list from what GitHub lists, does it.
func selectOrgSecretRepos(org string, ids []int64) *apiChange {
	selected := append([]int64{}, ids...)

	return &apiChange{
		method: http.MethodPut, path: "orgs/" + org + "/actions/secrets/" + secretKey + "/repositories",
		fields: idFields("selected_repository_ids", selected),
		call: func(ctx context.Context, client *gogh.Client) error {
			_, err := client.Actions.SetSelectedReposForOrgSecret(ctx, org, secretKey, selected)

			return err
		},
	}
}
