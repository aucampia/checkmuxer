package cli

import (
	"errors"
	"slices"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// GitHubAppUninstallCmd is `checkmuxer github app uninstall`.
type GitHubAppUninstallCmd struct {
	appFlags    `embed:""`
	targetFlags `embed:""`

	ForgetKey bool `help:"Drop a key the uninstall leaves orphaned from the App record at once, rather than tracking it."`
	NoBrowser bool `help:"Print the installation's and private keys' settings URLs, when needed, without opening a browser."`
	Apply     bool `help:"Do it, rather than only saying what it would do."`
}

// Validate implements kong's validation hook.
func (c *GitHubAppUninstallCmd) Validate() error { return c.validate() }

// Run implements the command.
func (c *GitHubAppUninstallCmd) Run(env *Env) error {
	return runApp(env, c.appFlags, c.Apply, c.NoBrowser, func(s *appSession) error {
		tgt, err := s.resolveTarget(c.targetFlags)
		if err != nil {
			return err
		}

		if tgt.org != "" {
			return s.uninstallOrg(tgt.org, c.ForgetKey)
		}

		return s.uninstallRepo(tgt.repo, c.ForgetKey)
	})
}

// findAppOrNone is findApp for commands that go on without an app.
func (s *appSession) findAppOrNone(rec *appRecord, o findOpts) (*ghapp.App, error) {
	o.partial = true

	found, err := s.findApp(rec, o)
	if err != nil {
		if _, ok := errors.AsType[*noAppError](err); ok {
			s.warnf("%v", err)

			return nil, nil
		}

		return nil, err
	}

	return found.app, nil
}

func (s *appSession) uninstallRepo(full string, forget bool) error {
	r, err := s.repo(full)
	if err != nil {
		return err
	}

	owner, isOrg := r.ownerName(), r.ownerIsOrg()

	rec, err := s.openRecord()
	if err != nil {
		return err
	}
	defer rec.Close()

	app, err := s.findAppOrNone(rec, findOpts{owner: owner, isOrg: isOrg, repo: full})
	if err != nil {
		return err
	}

	vars, err := s.variables(full)
	if err != nil {
		return err
	}

	repoVars := appOnly(vars)

	repoSecret, err := s.hasSecret(full)
	if err != nil {
		return err
	}

	repoFP := repoVars[varFingerprint]

	if !s.apply {
		s.sayf("Would uninstall the app %s from %s:", s.bold(appSlug(app)), s.bold(full))
	} else {
		s.plan("take "+full+"'s credentials away", "uninstall the app from "+full, "check whether its key is orphaned", "record that "+full+" holds no key")
	}

	if err := s.takeRepoCreds(r, repoVars, repoSecret); err != nil {
		return err
	}

	s.stepDone()

	if app != nil {
		if err := s.uninstallFromRepo(app, owner, full, isOrg); err != nil {
			return err
		}
	}

	s.stepDone()

	if repoSecret && repoFP == "" {
		s.warnf("%s's secret has no %s beside it, so its key can't be traced; check the app's private keys on its settings page", full, varFingerprint)
	}

	if app != nil {
		for _, fp := range heldKeys(app, full, repoFP) {
			if err := s.settleKey(app, fp, full, forget); err != nil {
				// Its credentials are gone, so the record says so.
				app.RemoveHolder(full)

				return s.saveRecordAfter(rec, err)
			}
		}
	}

	s.stepDone()

	if app != nil {
		app.RemoveHolder(full)
	}

	if err := s.saveRecord(rec); err != nil {
		return err
	}

	s.stepDone()

	if !s.apply {
		s.sayf("\nNothing was changed; run it again with --apply.")
	}

	return nil
}

// heldKeys is the keys holder held: the one its fingerprint variable names,
// and those the record says it holds, so a run after one that stopped once
// the secret was gone still settles them.
func heldKeys(app *ghapp.App, holder, varFP string) []string {
	var fps []string

	if varFP != "" {
		fps = append(fps, varFP)
	}

	for _, k := range app.Keys {
		if slices.ContainsFunc(k.Holders, func(h string) bool { return strings.EqualFold(h, holder) }) && !slices.Contains(fps, k.Fingerprint) {
			fps = append(fps, k.Fingerprint)
		}
	}

	return fps
}

func appSlug(app *ghapp.App) string {
	if app == nil {
		return "(none found)"
	}

	return orDash(app.Slug)
}

// takeRepoCreds deletes the repository's own credentials, and takes it off
// the organization's, which its own may have shadowed.
func (s *appSession) takeRepoCreds(r repoInfo, repoVars map[string]string, repoSecret bool) error {
	full, owner := r.FullName, r.ownerName()

	own := repoSecret || len(repoVars) > 0
	if own {
		if err := s.deleteRepoCreds(full, repoVars, repoSecret); err != nil {
			return err
		}
	}

	if !r.ownerIsOrg() || len(s.scopes) > 0 && !slices.Contains(s.scopes, "admin:org") {
		if !own {
			s.sayf("%s holds no credentials of the app.", full)
		}

		return nil
	}

	sec, err := s.orgSecret(owner)
	if err != nil {
		return err
	}

	vis, err := s.orgVarVisibility(owner)
	if err != nil {
		return err
	}

	secret := false
	broad := false

	sees := func(v string) bool {
		return v == visibilityAll || (v == visibilityPrivate && r.Visibility != visibilityPublic)
	}

	if sec != nil {
		switch {
		case sec.Visibility == visibilitySelected:
			ids, err := s.orgSelectedRepos(owner, kindSecrets, secretKey)
			if err != nil {
				return err
			}

			secret = slices.Contains(ids, r.ID)
		case sees(sec.Visibility):
			broad = true
		}
	}

	vars := map[string]string{}

	for name, v := range vis {
		switch {
		case v == visibilitySelected:
			ids, err := s.orgSelectedRepos(owner, kindVariables, name)
			if err != nil {
				return err
			}

			if slices.Contains(ids, r.ID) {
				vars[name] = v
			}
		case sees(v):
			broad = true
		}
	}

	if broad {
		s.warnf("%s's credentials are visible to all its repositories, or all private ones, so they stay visible to %s; "+
			"with the app uninstalled from it, they get it no token", owner, full)
	}

	if !secret && len(vars) == 0 {
		if !broad && !own {
			s.sayf("%s holds no credentials of the app.", full)
		}

		return nil
	}

	return s.orgSelection(owner, false, r.ID, vars, secret)
}

// uninstallFromRepo uninstalls the app from the repository: by API when the
// key is at hand and the repository is the installation's only one,
// otherwise on the installation's settings page.
func (s *appSession) uninstallFromRepo(app *ghapp.App, owner, full string, isOrg bool) error {
	_, name := splitRepo(full)

	key := s.keyAtHandIfStored(app)
	if key != nil {
		client, err := s.appClient(issuer(app), key)
		if err != nil {
			return err
		}

		inst, _, err := ghapp.GetInstallation(s.ctx, client, owner, name)
		if err != nil {
			return err
		}

		if inst == nil {
			s.sayf("The app %s isn't installed on %s.", app.Slug, full)

			return nil
		}

		if inst.RepositorySelection == visibilityAll {
			s.sayf("The app's installation is on all of %s's repositories; uninstalling it by API would remove it from every one.", owner)
			s.openPage("the installation's settings", "switch it there to \"Only select repositories\" without "+full, s.installationURL(app, inst.ID))

			return nil
		}

		repos, err := s.installationRepos(client, inst.ID)
		if err != nil {
			return err
		}

		if len(repos) == 1 && strings.EqualFold(repos[0], full) {
			return s.deleteInstallation(client, key, inst.ID)
		}

		s.openPage("the installation's settings", "remove "+full+" from it there", s.installationURL(app, inst.ID))

		return nil
	}

	if s.appGone {
		s.sayf("The app %s is already gone on GitHub.", app.Slug)

		return nil
	}

	var id int64

	if isOrg {
		oi, err := s.orgAppInstallation(owner, app)
		if err != nil {
			return err
		}

		if oi == nil {
			s.sayf("The app %s isn't installed in %s.", app.Slug, owner)

			return nil
		}

		id = oi.ID
	}

	s.openPage("the installation's settings", "remove "+full+" from it there", s.installationURL(app, id))

	return nil
}

// keyAtHandIfStored is the stored key, for stores file and keyring.
func (s *appSession) keyAtHandIfStored(app *ghapp.App) *ghapp.Key {
	if app.KeyStore != ghapp.StoreFile && app.KeyStore != ghapp.StoreKeyring {
		return nil
	}

	return s.keyAtHand(app)
}

// settleKey checks, once holder no longer holds fingerprint, whether
// anything else does, as B21 says, and when nothing does marks the key
// orphaned, or drops it with forget, and sends the operator to delete it,
// as B18 says.
func (s *appSession) settleKey(app *ghapp.App, fingerprint, holder string, forget bool) error {
	if app.Key(fingerprint) == nil {
		s.warnf("the key %s, which %s held, isn't in the App record", fingerprint, holder)
	}

	if k := app.Key(fingerprint); k != nil && k.Stored {
		s.sayf("The key %s stays in key store %s.", fingerprint, app.KeyStore)

		return nil
	}

	scan, err := s.scanHolders(app, app.Owner, app.OwnerType == ghapp.OwnerOrganization)
	if err != nil {
		return err
	}

	holders := slices.DeleteFunc(scan.holders(fingerprint), func(h string) bool { return strings.EqualFold(h, holder) })
	if len(holders) > 0 {
		s.sayf("The key %s is still held by %s.", fingerprint, joinNames(holders))

		return nil
	}

	unreadable := slices.DeleteFunc(slices.Clone(scan.unreadable), func(h string) bool { return strings.EqualFold(h, holder) })
	if len(unreadable) > 0 {
		s.warnf("can't read %s, which may hold the key %s, so it isn't called orphaned", scan.reasons(unreadable), fingerprint)

		return nil
	}

	if s.appGone {
		if app.Key(fingerprint) != nil {
			s.changeRecord("drop the key "+fingerprint+", which went with the app, from the App record", func() { app.DropKey(fingerprint) })
		}

		return nil
	}

	s.orphan(app, fingerprint, forget)

	return nil
}

// orphan says a key is held by nothing, sends the operator to delete it,
// and marks it orphaned in the record, or drops it with forget.
func (s *appSession) orphan(app *ghapp.App, fingerprint string, forget bool) {
	s.warnf("the key %s is now held by nothing, yet still signs as the app until it is deleted on GitHub", fingerprint)
	s.openPage("the app's private keys", "delete the key "+fingerprint+" there", s.appSettingsURL(app, "key_pairs"))

	if forget {
		s.changeRecord("drop the key "+fingerprint+" from the App record", func() { app.DropKey(fingerprint) })

		return
	}

	s.changeRecord("mark the key "+fingerprint+" orphaned in the App record", func() {
		k := app.EnsureKey(fingerprint)
		k.Orphaned, k.Holders = true, []string{}
	})

	s.sayf("Required user action: once it is deleted there, drop it from the App record with:\n\n  %s\n",
		s.notice(s.cmd("key forget --owner "+app.Owner+" --key "+fingerprint+" --apply")))
}

func (s *appSession) uninstallOrg(org string, forget bool) error {
	if _, err := s.requireOrg(org); err != nil {
		return err
	}

	if err := s.requireAdminOrg("--org"); err != nil {
		return err
	}

	rec, err := s.openRecord()
	if err != nil {
		return err
	}
	defer rec.Close()

	app, err := s.findAppOrNone(rec, findOpts{owner: org, isOrg: true})
	if err != nil {
		return err
	}

	vars, err := s.variables(org)
	if err != nil {
		return s.orgCallError(err, "reading "+org+"'s variables")
	}

	orgVars := appOnly(vars)

	sec, err := s.orgSecret(org)
	if err != nil {
		return err
	}

	if !s.apply {
		s.sayf("Would uninstall the app %s from %s as a whole:", s.bold(appSlug(app)), s.bold(org))
	} else {
		s.plan("delete "+org+"'s credentials", "uninstall the app from "+org, "check whether its key is orphaned", "record that "+org+" holds no key")
	}

	if sec != nil || len(orgVars) > 0 {
		if err := s.deleteOrgCreds(org, orgVars, sec != nil); err != nil {
			return err
		}
	} else {
		s.sayf("%s holds no credentials of the app.", org)
	}

	s.stepDone()

	if app != nil {
		if err := s.uninstallFromOrg(app, org); err != nil {
			return err
		}
	}

	s.stepDone()

	if app != nil {
		for _, fp := range heldKeys(app, org, orgVars[varFingerprint]) {
			if err := s.settleKey(app, fp, org, forget); err != nil {
				// Its credentials are gone, so the record says so.
				app.RemoveHolder(org)

				return s.saveRecordAfter(rec, err)
			}
		}
	}

	s.stepDone()

	var left *holderScan

	if app != nil {
		app.RemoveHolder(org)

		if app.KeyStore == ghapp.StoreOrg {
			s.sayf("The App record keeps key store org for %s; install --org sets the organization's secret again.", app.Slug)
		}

		switch scan, err := s.scanHolders(app, org, true); {
		case err == nil:
			left = scan
		case s.limits.Err() == nil:
			s.warnf("can't look for repositories that keep credentials of their own: %v", err)
		}
	}

	if err := s.saveRecord(rec); err != nil {
		return err
	}

	s.stepDone()

	// Only now, so that a failed run doesn't name these as what to run next.
	if left != nil {
		s.listOwnCreds(left, org, app)
	}

	if !s.apply {
		s.sayf("\nNothing was changed; run it again with --apply.")
	}

	return nil
}

// uninstallFromOrg uninstalls the app from the organization, by API with
// the key at hand, otherwise on the installation's settings page.
func (s *appSession) uninstallFromOrg(app *ghapp.App, org string) error {
	if key := s.keyAtHandIfStored(app); key != nil {
		client, err := s.appClient(issuer(app), key)
		if err != nil {
			return err
		}

		inst, _, err := ghapp.GetInstallation(s.ctx, client, org, "")
		if err != nil {
			return err
		}

		if inst == nil {
			s.sayf("The app %s isn't installed in %s.", app.Slug, org)

			return nil
		}

		return s.deleteInstallation(client, key, inst.ID)
	}

	if s.appGone {
		s.sayf("The app %s is already gone on GitHub.", app.Slug)

		return nil
	}

	oi, err := s.orgAppInstallation(org, app)
	if err != nil {
		return err
	}

	if oi == nil {
		s.sayf("The app %s isn't installed in %s.", app.Slug, org)

		return nil
	}

	s.openPage("the installation's settings", "uninstall it there", s.installationURL(app, oi.ID))

	return nil
}

// listOwnCreds lists the repositories that keep credentials of their own,
// with the command that takes them away.
func (s *appSession) listOwnCreds(scan *holderScan, org string, app *ghapp.App) {
	if len(scan.unreadable) > 0 {
		s.warnf("can't read %s, which may keep credentials of the app", scan.reasons(scan.unreadable))
	}

	var own []string

	for holder, vars := range scan.vars {
		if holder != org && (vars[varClientID] == app.ClientID || vars[varSlug] == app.Slug) {
			own = append(own, holder)
		}
	}

	if len(own) == 0 {
		return
	}

	slices.Sort(own)
	s.sayf("These repositories keep credentials of their own; take them away with uninstall --repo:\n")

	for _, r := range own {
		s.sayf("  %s", s.notice(s.cmd("uninstall --repo "+r+" --apply")))
	}
}
