package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

const apiCmd = "api"

// appVarValues are the app's variables, as I13 and I9 name them.
func appVarValues(app *ghapp.App, fingerprint string) [][2]string {
	return [][2]string{
		{varID, strconv.FormatInt(app.ID, 10)},
		{varClientID, app.ClientID},
		{varSlug, app.Slug},
		{varFingerprint, fingerprint},
	}
}

// missingIdentity lists the app's id, client id and slug variables, with
// their values, that vars lacks and the app knows; workflows need all three
// to use the app.
func missingIdentity(app *ghapp.App, vars map[string]string) [][2]string {
	known := map[string]bool{varID: app.ID != 0, varClientID: app.ClientID != "", varSlug: app.Slug != ""}

	var out [][2]string

	vals := appVarValues(app, "")
	for _, kv := range vals[:len(vals)-1] {
		if vars[kv[0]] == "" && known[kv[0]] {
			out = append(out, kv)
		}
	}

	return out
}

// shownVarValues is appVarValues, with a placeholder in a dry run for each
// value that isn't known until the app or key is made.
func (s *appSession) shownVarValues(app *ghapp.App, key *ghapp.Key) [][2]string {
	vals := appVarValues(app, s.fingerprintArg(key))
	if s.apply {
		return vals
	}

	for i, kv := range vals {
		switch {
		case kv[0] == varID && app.ID == 0:
			vals[i][1] = "<app-id>"
		case kv[0] == varClientID && kv[1] == "":
			vals[i][1] = "<client-id>"
		case kv[0] == varSlug && kv[1] == "":
			vals[i][1] = "<slug>"
		}
	}

	return vals
}

// fingerprintArg is key's fingerprint, or in a dry run a placeholder for a
// key not made yet.
func (s *appSession) fingerprintArg(key *ghapp.Key) string {
	if key.Fingerprint == "" && !s.apply {
		return "<new-key-fingerprint>"
	}

	return key.Fingerprint
}

// setRepoCreds gives a repository the app's variables and key. The
// fingerprint variable is set last, once the secret holds the key it names,
// so a failure never leaves it naming a key the secret doesn't hold.
func (s *appSession) setRepoCreds(repo string, app *ghapp.App, key *ghapp.Key) error {
	vals := s.shownVarValues(app, key)
	for _, kv := range vals[:len(vals)-1] {
		if err := s.ghChange(gh("variable", "set", kv[0], "--repo", repo, "--body", kv[1])); err != nil {
			return err
		}
	}

	if err := s.ghChange(gh("secret", "set", secretKey, "--repo", repo).withKey(key)); err != nil {
		return err
	}

	if err := s.ghChange(gh("variable", "set", varFingerprint, "--repo", repo, "--body", s.fingerprintArg(key))); err != nil {
		return fmt.Errorf("%s's secret holds the key %s, but setting its %s failed, so it may name another key; run this again: %w",
			repo, key.Fingerprint, varFingerprint, err)
	}

	return nil
}

// deleteRepoCreds takes the app's variables and secret away from a
// repository: the variables in vars, and the secret when it has one.
func (s *appSession) deleteRepoCreds(repo string, vars map[string]string, secret bool) error {
	if secret {
		if err := s.ghChange(gh("secret", "delete", secretKey, "--repo", repo)); err != nil {
			return err
		}
	}

	for _, name := range appVars {
		if _, ok := vars[name]; ok {
			if err := s.ghChange(gh("variable", "delete", name, "--repo", repo)); err != nil {
				return err
			}
		}
	}

	return nil
}

// setOrgCreds sets the organization's variables and secret with
// visibility, all or selected; selected with no repositories yet.
func (s *appSession) setOrgCreds(org string, app *ghapp.App, key *ghapp.Key, visibility string, existing map[string]string) error {
	if err := s.setOrgSecret(org, key, visibility); err != nil {
		return err
	}

	return s.setOrgVars(org, app, key, visibility, existing)
}

// setOrgSecret sets the organization's secret to key, as setOrgCreds does.
func (s *appSession) setOrgSecret(org string, key *ghapp.Key, visibility string) error {
	args := []string{"secret", "set", secretKey, "--org", org, "--visibility", visibility}
	if visibility == visibilitySelected {
		args = append(args, "--no-repos-selected")
	}

	return orgCallError(s.ghChange(gh(args...).withKey(key)), "setting "+org+"'s secret")
}

// setOrgVars sets the organization's variables, as setOrgCreds does.
func (s *appSession) setOrgVars(org string, app *ghapp.App, key *ghapp.Key, visibility string, existing map[string]string) error {
	for _, kv := range s.shownVarValues(app, key) {
		_, exists := existing[kv[0]]
		if err := s.setOrgVariable(org, kv[0], kv[1], visibility, exists); err != nil {
			return err
		}
	}

	return nil
}

// setOrgVariable sets an organization variable with gh api, since gh
// variable set can't make a selected one visible to no repository.
func (s *appSession) setOrgVariable(org, name, value, visibility string, exists bool) error {
	args := []string{apiCmd, methodFlag, "POST", "orgs/" + org + "/actions/variables", "-f", "name=" + name}
	if exists {
		args = []string{apiCmd, methodFlag, "PATCH", "orgs/" + org + "/actions/variables/" + name, "-f", "name=" + name}
	}

	args = append(args, "-f", "value="+value, "-f", "visibility="+visibility)
	if visibility == visibilitySelected {
		args = append(args, "-F", "selected_repository_ids[]")
	}

	args = append(args, "--silent")

	return orgCallError(s.ghChange(gh(args...)), "setting "+org+"'s variables")
}

// deleteOrgCreds deletes the organization's variables in vars, and its
// secret when it has one.
func (s *appSession) deleteOrgCreds(org string, vars map[string]string, secret bool) error {
	if secret {
		if err := s.ghChange(gh("secret", "delete", secretKey, "--org", org)); err != nil {
			return orgCallError(err, "deleting "+org+"'s secret")
		}
	}

	for _, name := range appVars {
		if _, ok := vars[name]; ok {
			if err := s.ghChange(gh("variable", "delete", name, "--org", org)); err != nil {
				return orgCallError(err, "deleting "+org+"'s variables")
			}
		}
	}

	return nil
}

// orgSelection changes whether a repository sees the organization's
// selected secret and variables: method PUT adds it, DELETE takes it off.
func (s *appSession) orgSelection(org, method string, repoID int64, vars map[string]string, secret bool) error {
	id := strconv.FormatInt(repoID, 10)

	if secret {
		if err := s.ghChange(gh(apiCmd, methodFlag, method, "orgs/"+org+"/actions/secrets/"+secretKey+"/repositories/"+id, "--silent")); err != nil {
			return orgCallError(err, "changing which repositories see "+org+"'s secret")
		}
	}

	for _, name := range appVars {
		if _, ok := vars[name]; ok {
			if err := s.ghChange(gh(apiCmd, methodFlag, method, "orgs/"+org+"/actions/variables/"+name+"/repositories/"+id, "--silent")); err != nil {
				return orgCallError(err, "changing which repositories see "+org+"'s variables")
			}
		}
	}

	return nil
}

// orgSetSelection sets the repositories the organization's secret is
// visible to, for one whose value isn't at hand.
func (s *appSession) orgSetSelection(org string, ids []int64) error {
	args := []string{apiCmd, methodFlag, "PUT", "orgs/" + org + "/actions/secrets/" + secretKey + "/repositories"}
	if len(ids) == 0 {
		args = append(args, "-F", "selected_repository_ids[]")
	}

	for _, id := range ids {
		args = append(args, "-F", "selected_repository_ids[]="+strconv.FormatInt(id, 10))
	}

	return orgCallError(s.ghChange(gh(append(args, "--silent")...)), "changing which repositories see "+org+"'s secret")
}

// orgVarVisibility reads each of the organization's app variables'
// visibility, by name.
func (s *appSession) orgVarVisibility(org string) (map[string]string, error) {
	client, err := s.client()
	if err != nil {
		return nil, err
	}

	out := map[string]string{}

	for _, name := range appVars {
		v, _, err := client.Actions.GetOrgVariable(s.ctx, org, name)
		if isNotFound(err) {
			continue
		}

		if err != nil {
			return nil, orgCallError(s.callError(err), "reading "+org+"'s variables")
		}

		out[name] = v.GetVisibility()
	}

	return out, nil
}

func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}

	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
