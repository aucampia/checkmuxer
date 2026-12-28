package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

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

// unnamedKeyError is a failure to set a secret after the variable naming its key
// was deleted, so the secret there, if any, may still hold that key.
type unnamedKeyError struct {
	holder, was string
	err         error
}

func (e *unnamedKeyError) Error() string {
	return fmt.Sprintf("setting %s's secret failed after deleting its %s: a secret there may still hold the key %s, "+
		"which no variable names now; run this again: %v", e.holder, varFingerprint, e.was, e.err)
}

func (e *unnamedKeyError) Unwrap() error { return e.err }

// setRepoCreds gives a repository the app's variables and key, and says
// whether its secret got the key. The fingerprint variable is set last, once
// the secret holds the key it names, and one there that names another key,
// was, goes before the secret is set, so a failure never leaves it naming a
// key the secret doesn't hold.
func (s *appSession) setRepoCreds(repo string, app *ghapp.App, key *ghapp.Key, was string) (held bool, err error) {
	vals := s.shownVarValues(app, key)
	for _, kv := range vals[:len(vals)-1] {
		if err := s.apiChange(setRepoVariable(repo, kv[0], kv[1])); err != nil {
			return false, err
		}
	}

	stale := was != "" && was != key.Fingerprint
	if stale {
		if err := s.apiChange(deleteVariable(repo, varFingerprint)); err != nil {
			return false, err
		}
	}

	if err := s.apiChange(setRepoSecret(repo, key)); err != nil {
		if stale {
			err = &unnamedKeyError{holder: repo, was: was, err: err}
		}

		return false, err
	}

	if err := s.apiChange(setRepoVariable(repo, varFingerprint, s.fingerprintArg(key))); err != nil {
		return true, fmt.Errorf("%s's secret holds the key %s, but setting its %s failed, so nothing says which key it holds; run this again: %w",
			repo, key.Fingerprint, varFingerprint, err)
	}

	return true, nil
}

// deleteRepoCreds takes the app's variables and secret away from a
// repository: the variables in vars, and the secret when it has one.
func (s *appSession) deleteRepoCreds(repo string, vars map[string]string, secret bool) error {
	if secret {
		if err := s.apiChange(deleteSecret(repo)); err != nil {
			return err
		}
	}

	for _, name := range appVars {
		if _, ok := vars[name]; ok {
			if err := s.apiChange(deleteVariable(repo, name)); err != nil {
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
	if err := s.apiChange(setOrgSecret(org, key, visibility, nil)); err != nil {
		return s.orgCallError(err, "setting "+org+"'s secret")
	}

	return nil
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

// setOrgVariable sets an organization variable with visibility; a
// selected one is visible to no repository yet.
func (s *appSession) setOrgVariable(org, name, value, visibility string, exists bool) error {
	return s.orgCallError(s.apiChange(writeOrgVariable(org, name, value, visibility, exists)), "setting "+org+"'s variables")
}

// deleteOrgCreds deletes the organization's variables in vars, and its
// secret when it has one.
func (s *appSession) deleteOrgCreds(org string, vars map[string]string, secret bool) error {
	if secret {
		if err := s.apiChange(deleteSecret(org)); err != nil {
			return s.orgCallError(err, "deleting "+org+"'s secret")
		}
	}

	for _, name := range appVars {
		if _, ok := vars[name]; ok {
			if err := s.apiChange(deleteVariable(org, name)); err != nil {
				return s.orgCallError(err, "deleting "+org+"'s variables")
			}
		}
	}

	return nil
}

// orgSelection changes whether a repository sees the organization's
// selected secret and variables: add puts it there, and otherwise it is
// taken off.
func (s *appSession) orgSelection(org string, add bool, repoID int64, vars map[string]string, secret bool) error {
	if secret {
		if err := s.apiChange(selectRepo(org, kindSecrets, secretKey, repoID, add)); err != nil {
			return s.orgCallError(err, "changing which repositories see "+org+"'s secret")
		}
	}

	for _, name := range appVars {
		if _, ok := vars[name]; ok {
			if err := s.apiChange(selectRepo(org, kindVariables, name, repoID, add)); err != nil {
				return s.orgCallError(err, "changing which repositories see "+org+"'s variables")
			}
		}
	}

	return nil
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
		switch read := readingOf(v, err); read.state {
		case absent:
		case unknown:
			return nil, s.orgCallError(s.callError(read.why), "reading "+org+"'s variables")
		case present:
			out[name] = v.GetVisibility()
		}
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
