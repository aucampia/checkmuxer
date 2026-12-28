package cli

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	gogh "github.com/google/go-github/v94/github"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/github"
)

// apiField is a field of a gh api command line: flag -f for a string, -F
// for a number or an array's item, or with empty set, -F name[] alone for an
// empty array.
type apiField struct {
	flag, name, value string
	empty             bool
}

func stringField(name, value string) apiField { return apiField{flag: "-f", name: name, value: value} }

// idFields are an array of repository ids, empty when ids is.
func idFields(name string, ids []int64) []apiField {
	if len(ids) == 0 {
		return []apiField{{flag: "-F", name: name + "[]", empty: true}}
	}

	out := make([]apiField, 0, len(ids))
	for _, id := range ids {
		out = append(out, apiField{flag: "-F", name: name + "[]", value: strconv.FormatInt(id, 10)})
	}

	return out
}

// apiChange is one change to GitHub, made through the GitHub client and
// echoed as the gh api command that makes it.
type apiChange struct {
	method, path string
	fields       []apiField
	// secret is the key sent sealed to the holder's public key, as
	// encrypted_value and key_id, shown by fingerprint.
	secret *ghapp.Key
	call   func(ctx context.Context, client *gogh.Client) error
	// onConflict, when set, is made in its place when GitHub answers 409,
	// as for a variable that is there already.
	onConflict *apiChange
}

// String is the change as a gh api command line, with the key named by
// fingerprint, never by value.
func (c *apiChange) String(host string) string {
	words := make([]string, 0, len(c.fields)+6)
	if host != defaultHost {
		words = append(words, "GH_HOST="+shellWord(host))
	}

	words = append(words, "gh", "api", "--method", c.method, shellWord(c.path))

	for _, f := range c.fields {
		arg := f.name
		if !f.empty {
			arg += "=" + f.value
		}

		words = append(words, f.flag, shellWord(arg))
	}

	s := strings.Join(words, " ")
	if c.secret != nil {
		s += " -f encrypted_value=" + c.secret.Encrypted() + " -f key_id=<public-key-id>"
	}

	return s
}

// apiChange makes c as a change.
func (s *appSession) apiChange(c *apiChange) error {
	return s.change(c.String(s.host), func() error {
		s.varCache = nil

		client, err := s.client()
		if err != nil {
			return err
		}

		err = c.call(s.ctx, client)
		if github.Status(err) == http.StatusConflict && c.onConflict != nil {
			s.echo.line(c.onConflict.String(s.host))

			err = c.onConflict.call(s.ctx, client)
		}

		return s.callError(err)
	})
}

// sealedSecret is key sealed to the public key publicKey reads, and that
// key's id.
func sealedSecret(ctx context.Context, key *ghapp.Key, publicKey func() (*gogh.PublicKey, *gogh.Response, error)) (string, string, error) {
	pk, _, err := publicKey()
	if err != nil {
		return "", "", github.CallError(ctx, err)
	}

	sealed, err := github.EncryptSecret(pk, key.PEM)

	return sealed, pk.GetKeyID(), err
}

// setRepoSecret sets a repository's app secret to key.
func setRepoSecret(repo string, key *ghapp.Key) *apiChange {
	owner, name := splitRepo(repo)

	return &apiChange{
		method: http.MethodPut, path: "repos/" + repo + "/actions/secrets/" + secretKey, secret: key,
		call: func(ctx context.Context, client *gogh.Client) error {
			sealed, id, err := sealedSecret(ctx, key, func() (*gogh.PublicKey, *gogh.Response, error) {
				return client.Actions.GetRepoPublicKey(ctx, owner, name)
			})
			if err != nil {
				return err
			}

			_, err = client.Actions.CreateOrUpdateRepoSecret(ctx, owner, name, secretKey, gogh.SecretRequest{KeyID: id, EncryptedValue: sealed})

			return err
		},
	}
}

// setOrgSecret sets an organization's app secret to key, with visibility;
// a selected one is visible to the repositories ids, none when it is
// empty.
func setOrgSecret(org string, key *ghapp.Key, visibility string, ids []int64) *apiChange {
	fields := []apiField{stringField("visibility", visibility)}

	var selected []int64
	if visibility == visibilitySelected {
		selected = append([]int64{}, ids...)
		fields = append(fields, idFields("selected_repository_ids", selected)...)
	}

	return &apiChange{
		method: http.MethodPut, path: "orgs/" + org + "/actions/secrets/" + secretKey, fields: fields, secret: key,
		call: func(ctx context.Context, client *gogh.Client) error {
			sealed, id, err := sealedSecret(ctx, key, func() (*gogh.PublicKey, *gogh.Response, error) {
				return client.Actions.GetOrgPublicKey(ctx, org)
			})
			if err != nil {
				return err
			}

			_, err = client.Actions.CreateOrUpdateOrgSecret(ctx, org, secretKey, gogh.SecretOrgRequest{
				KeyID: id, EncryptedValue: sealed, Visibility: visibility, SelectedRepositoryIDs: selected,
			})

			return err
		},
	}
}

// setRepoVariable sets a repository's variable: creates it, or updates it
// when it is there.
func setRepoVariable(repo, name, value string) *apiChange {
	owner, rname := splitRepo(repo)
	fields := []apiField{stringField("name", name), stringField("value", value)}

	return &apiChange{
		method: http.MethodPost, path: "repos/" + repo + "/actions/variables", fields: fields,
		call: func(ctx context.Context, client *gogh.Client) error {
			_, err := client.Actions.CreateRepoVariable(ctx, owner, rname, gogh.ActionsCreateVariableRequest{Name: name, Value: value})

			return err
		},
		onConflict: &apiChange{
			method: http.MethodPatch, path: "repos/" + repo + "/actions/variables/" + name, fields: fields,
			call: func(ctx context.Context, client *gogh.Client) error {
				_, err := client.Actions.UpdateRepoVariable(ctx, owner, rname, name, gogh.ActionsUpdateVariableRequest{Name: &name, Value: &value})

				return err
			},
		},
	}
}

// writeOrgVariable creates an organization variable, or with exists
// updates it, with visibility; a selected one is visible to no repository.
func writeOrgVariable(org, name, value, visibility string, exists bool) *apiChange {
	fields := []apiField{stringField("name", name), stringField("value", value), stringField("visibility", visibility)}

	var selected []int64
	if visibility == visibilitySelected {
		selected = []int64{}
		fields = append(fields, idFields("selected_repository_ids", selected)...)
	}

	if exists {
		return &apiChange{
			method: http.MethodPatch, path: "orgs/" + org + "/actions/variables/" + name, fields: fields,
			call: func(ctx context.Context, client *gogh.Client) error {
				_, err := client.Actions.UpdateOrgVariable(ctx, org, name, gogh.ActionsUpdateOrgVariableRequest{
					Name: &name, Value: &value, Visibility: &visibility, SelectedRepositoryIDs: selected,
				})

				return err
			},
		}
	}

	return &apiChange{
		method: http.MethodPost, path: "orgs/" + org + "/actions/variables", fields: fields,
		call: func(ctx context.Context, client *gogh.Client) error {
			_, err := client.Actions.CreateOrgVariable(ctx, org, gogh.ActionsCreateOrgVariableRequest{
				Name: name, Value: value, Visibility: visibility, SelectedRepositoryIDs: selected,
			})

			return err
		},
	}
}

// setOrgVariableValue changes an organization variable's value alone,
// keeping its visibility and the repositories it is visible to.
func setOrgVariableValue(org, name, value string) *apiChange {
	return &apiChange{
		method: http.MethodPatch, path: "orgs/" + org + "/actions/variables/" + name,
		fields: []apiField{stringField("name", name), stringField("value", value)},
		call: func(ctx context.Context, client *gogh.Client) error {
			_, err := client.Actions.UpdateOrgVariable(ctx, org, name, gogh.ActionsUpdateOrgVariableRequest{Name: &name, Value: &value})

			return err
		},
	}
}

// deleteSecret deletes the app secret of a repository, OWNER/NAME, or an
// organization.
func deleteSecret(target string) *apiChange {
	owner, name, isRepo := strings.Cut(target, "/")

	c := &apiChange{method: http.MethodDelete, path: "orgs/" + target + "/actions/secrets/" + secretKey}
	if isRepo {
		c.path = "repos/" + target + "/actions/secrets/" + secretKey
	}

	c.call = func(ctx context.Context, client *gogh.Client) error {
		var err error
		if isRepo {
			_, err = client.Actions.DeleteRepoSecret(ctx, owner, name, secretKey)
		} else {
			_, err = client.Actions.DeleteOrgSecret(ctx, owner, secretKey)
		}

		return err
	}

	return c
}

// deleteVariable deletes a variable of a repository, OWNER/NAME, or an
// organization.
func deleteVariable(target, variable string) *apiChange {
	owner, name, isRepo := strings.Cut(target, "/")

	c := &apiChange{method: http.MethodDelete, path: "orgs/" + target + "/actions/variables/" + variable}
	if isRepo {
		c.path = "repos/" + target + "/actions/variables/" + variable
	}

	c.call = func(ctx context.Context, client *gogh.Client) error {
		var err error
		if isRepo {
			_, err = client.Actions.DeleteRepoVariable(ctx, owner, name, variable)
		} else {
			_, err = client.Actions.DeleteOrgVariable(ctx, owner, variable)
		}

		return err
	}

	return c
}

// selectRepo adds a repository to those an organization secret, or with
// kind variables a variable, is visible to, or with add false takes it off.
func selectRepo(org, kind, name string, repoID int64, add bool) *apiChange {
	c := &apiChange{method: http.MethodDelete, path: "orgs/" + org + "/actions/" + kind + "/" + name + "/repositories/" + strconv.FormatInt(repoID, 10)}
	if add {
		c.method = http.MethodPut
	}

	repo := &gogh.Repository{ID: &repoID}

	c.call = func(ctx context.Context, client *gogh.Client) error {
		var err error

		switch {
		case kind == kindSecrets && add:
			_, err = client.Actions.AddSelectedRepoToOrgSecret(ctx, org, name, repoID)
		case kind == kindSecrets:
			_, err = client.Actions.RemoveSelectedRepoFromOrgSecret(ctx, org, name, repoID)
		case add:
			_, err = client.Actions.AddSelectedRepoToOrgVariable(ctx, org, name, repo)
		default:
			_, err = client.Actions.RemoveSelectedRepoFromOrgVariable(ctx, org, name, repo)
		}

		return err
	}

	return c
}

// appClient is the GitHub client for calls signed as the app with key, as
// issuer, with the `github app` commands' policy: each call is made once,
// and a rate limit stops the session.
func (s *appSession) appClient(issuer string, key *ghapp.Key) (*gogh.Client, error) {
	return s.clientWith(ghapp.AppJWT{Issuer: issuer, Key: key}, " (signed as the app with "+key.Fingerprint+")", false)
}

// getAppAs is ghapp.GetApp, signed as the app with key, as issuer.
func (s *appSession) getAppAs(ctx context.Context, issuer string, key *ghapp.Key) (ghapp.AppInfo, error) {
	client, err := s.appClient(issuer, key)
	if err != nil {
		return ghapp.AppInfo{}, err
	}

	return ghapp.GetApp(ctx, client)
}

// installationAsApp is ghapp.GetInstallation, signed as the app with key,
// as issuer.
func (s *appSession) installationAsApp(ctx context.Context, issuer string, key *ghapp.Key, owner, repo string) (*ghapp.Installation, *gogh.Response, error) {
	client, err := s.appClient(issuer, key)
	if err != nil {
		return nil, nil, err
	}

	return ghapp.GetInstallation(ctx, client, owner, repo)
}

// deleteInstallation uninstalls the app from the installation id's
// account, signed as the app with key, as a change.
func (s *appSession) deleteInstallation(client *gogh.Client, key *ghapp.Key, id int64) error {
	return s.change("DELETE /app/installations/"+strconv.FormatInt(id, 10)+" (signed as the app with "+key.Fingerprint+")", func() error {
		_, err := client.Apps.DeleteInstallation(s.ctx, id)

		return s.callError(err)
	})
}

// installationRepos lists the full names of the repositories of
// installation id, with an installation token that client, signed as the
// app, makes.
func (s *appSession) installationRepos(client *gogh.Client, id int64) ([]string, error) {
	tok, _, err := client.Apps.CreateInstallationToken(s.ctx, id, gogh.CreateInstallationTokenRequest{})
	if err != nil {
		return nil, s.callError(err)
	}

	inst, err := s.clientWith(staticToken(tok.GetToken()), fmt.Sprintf(" (as the installation %d)", id), false)
	if err != nil {
		return nil, err
	}

	var names []string

	for r, err := range inst.Apps.ListReposIter(s.ctx, &gogh.ListOptions{PerPage: 100}) {
		if err != nil {
			return nil, s.callError(err)
		}

		names = append(names, r.GetFullName())
	}

	return names, nil
}

// staticToken is an installation's token.
type staticToken string

func (t staticToken) Token(context.Context) (string, error) { return string(t), nil }
