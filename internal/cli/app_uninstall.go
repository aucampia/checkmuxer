package cli

import (
	"errors"
	"maps"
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

	take, err := s.readRepoRemoval(r)
	if err != nil {
		return err
	}

	repoFP := take.vars[varFingerprint]

	uninstall := func() error { return nil }

	var (
		keys []string
		scan *holderScan
	)

	if app != nil {
		if uninstall, err = s.planUninstallFromRepo(app, owner, full, isOrg); err != nil {
			return err
		}

		keys = heldKeys(app, full, repoFP)
		if needsScan(app, keys) {
			if scan, err = s.scanHolders(app, app.Owner, app.OwnerType == ghapp.OwnerOrganization); err != nil {
				return err
			}
		}
	}

	holdsNone := "record that " + full + " holds no key"
	if take.unchecked {
		holdsNone += " of its own"
	}

	if !s.apply {
		s.sayf("Would uninstall the app %s from %s:", s.bold(appSlug(app)), s.bold(full))
	}

	return s.applyPlan(changePlan{
		take:      &step{"take " + full + "'s credentials away", func() error { return s.takeRepoCreds(r, take) }},
		uninstall: &step{"uninstall the app from " + full, uninstall},
		settle: &step{"check whether its key is orphaned", func() error {
			if take.secret && repoFP == "" {
				s.warnf("%s's secret has no %s beside it, so its key can't be traced; check the app's private keys on its settings page", full, varFingerprint)
			}

			for _, fp := range keys {
				s.settleKey(app, fp, full, forget, scan)
			}

			return nil
		}},
		record: &step{holdsNone, func() error {
			if app != nil {
				app.RemoveHolder(full)
			}

			return s.saveRecord(rec)
		}},
	})
}

// needsScan says whether settling keys needs to know who else holds them,
// which a key that stays in the key store doesn't.
func needsScan(app *ghapp.App, keys []string) bool {
	return slices.ContainsFunc(keys, func(fp string) bool {
		k := app.Key(fp)

		return k == nil || !k.Stored
	})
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

// repoRemoval is what uninstall --repo takes away from a repository.
type repoRemoval struct {
	// vars and secret are the repository's own credentials.
	vars   map[string]string
	secret bool
	// orgVars and orgSecret are those of the organization's that the
	// repository is selected for.
	orgVars   map[string]string
	orgSecret bool
	// broad says the organization's reach it without being selected for it.
	broad bool
	// unchecked says the organization's weren't read, for want of admin:org.
	unchecked bool
}

func (r repoRemoval) own() bool { return r.secret || len(r.vars) > 0 }

// readRepoRemoval reads the repository's own credentials, and which of the
// organization's it is selected for.
func (s *appSession) readRepoRemoval(r repoInfo) (repoRemoval, error) {
	var out repoRemoval

	full, owner := r.FullName, r.ownerName()

	vars := s.variables(full)
	switch vars.state {
	case unknown, absent:
		return out, vars.why
	case present:
	}

	out.vars = appOnly(vars.value)

	switch has := s.hasSecret(full); has.state {
	case unknown:
		return out, has.why
	case present:
		out.secret = true
	case absent:
	}

	if !r.ownerIsOrg() {
		return out, nil
	}

	// Not stopping: a spec test has a deleted app's uninstall need no admin:org.
	if len(s.scopes) > 0 && !slices.Contains(s.scopes, "admin:org") {
		out.unchecked = true

		return out, nil
	}

	sec := s.orgSecret(owner)
	if sec.state == unknown {
		return out, sec.why
	}

	vis, err := s.orgVarVisibility(owner)
	if err != nil {
		return out, err
	}

	sees := func(v string) bool {
		return v == visibilityAll || (v == visibilityPrivate && r.Visibility != visibilityPublic)
	}

	// selected says whether the repository is one of those v is selected for.
	selected := func(kind, name string) (bool, error) {
		ids := s.orgSelectedRepos(owner, kind, name)
		switch ids.state {
		case unknown, absent:
			return false, ids.why
		case present:
		}

		return slices.Contains(ids.value, r.ID), nil
	}

	switch sec.state {
	case present:
		switch {
		case sec.value.Visibility == visibilitySelected:
			if out.orgSecret, err = selected(kindSecrets, secretKey); err != nil {
				return out, err
			}
		case sees(sec.value.Visibility):
			out.broad = true
		}
	case absent, unknown:
	}

	out.orgVars = map[string]string{}

	for name, v := range vis {
		switch {
		case v == visibilitySelected:
			has, err := selected(kindVariables, name)
			if err != nil {
				return out, err
			}

			if has {
				out.orgVars[name] = v
			}
		case sees(v):
			out.broad = true
		}
	}

	return out, nil
}

// takeRepoCreds deletes the repository's own credentials, and takes it off
// the organization's, which its own may have shadowed.
func (s *appSession) takeRepoCreds(r repoInfo, take repoRemoval) error {
	full, owner := r.FullName, r.ownerName()

	if take.own() {
		if err := s.deleteRepoCreds(full, take.vars, take.secret); err != nil {
			return err
		}
	}

	if take.broad {
		s.warnf("%s's credentials are visible to all its repositories, or all private ones, so they stay visible to %s; "+
			"with the app uninstalled from it, they get it no token", owner, full)
	}

	if take.unchecked {
		s.warnf("didn't check whether %s's secret or variables reach %s; for that, run: "+
			"gh auth refresh --hostname %s -s admin:org, then this command again", owner, full, s.host)
	}

	if !take.orgSecret && len(take.orgVars) == 0 {
		if !take.broad && !take.own() && !take.unchecked {
			s.sayf("%s holds no credentials of the app.", full)
		}

		return nil
	}

	return s.orgSelection(owner, false, r.ID, take.orgVars, take.orgSecret)
}

// planUninstallFromRepo works out how to uninstall the app from the
// repository: by API when the key is at hand and the repository is the
// installation's only one, otherwise on the installation's settings page.
func (s *appSession) planUninstallFromRepo(app *ghapp.App, owner, full string, isOrg bool) (func() error, error) {
	_, name := splitRepo(full)

	say := func(format string, args ...any) func() error {
		return func() error {
			s.sayf(format, args...)

			return nil
		}
	}

	page := func(action string, id int64) func() error {
		return func() error {
			s.openPage("the installation's settings", action, s.installationURL(app, id))

			return nil
		}
	}

	switch key := s.keyAtHandIfStored(app); key.state {
	case present:
		client, err := s.appClient(issuer(app), key.value)
		if err != nil {
			return nil, err
		}

		inst, _, err := ghapp.GetInstallation(s.ctx, client, owner, name)
		if err != nil {
			return nil, err
		}

		if inst == nil {
			return say("The app %s isn't installed on %s.", app.Slug, full), nil
		}

		if inst.RepositorySelection == visibilityAll {
			return func() error {
				s.sayf("The app's installation is on all of %s's repositories; uninstalling it by API would remove it from every one.", owner)

				return page("switch it there to \"Only select repositories\" without "+full, inst.ID)()
			}, nil
		}

		repos, err := s.installationRepos(client, inst.ID)
		if err != nil {
			return nil, err
		}

		if len(repos) == 1 && strings.EqualFold(repos[0], full) {
			return func() error { return s.deleteInstallation(client, key.value, inst.ID) }, nil
		}

		return page("remove "+full+" from it there", inst.ID), nil
	case absent, unknown:
	}

	if s.appGone {
		return say("The app %s is already gone on GitHub.", app.Slug), nil
	}

	var id int64

	if isOrg {
		switch inst := s.orgAppInstallation(owner, app); inst.state {
		case unknown:
			return nil, inst.why
		case absent:
			return say("The app %s isn't installed in %s.", app.Slug, owner), nil
		case present:
			id = inst.value.ID
		}
	}

	return page("remove "+full+" from it there", id), nil
}

// keyAtHandIfStored is the stored key, for stores file and keyring.
func (s *appSession) keyAtHandIfStored(app *ghapp.App) reading[*ghapp.Key] {
	if app.KeyStore != ghapp.StoreFile && app.KeyStore != ghapp.StoreKeyring {
		return missing[*ghapp.Key]()
	}

	return s.keyAtHand(app)
}

// settleKey checks, once holder no longer holds fingerprint, whether
// anything else does, as scan shows and B21 says, and when nothing does
// marks the key orphaned, or drops it with forget, and sends the operator to
// delete it, as B18 says.
func (s *appSession) settleKey(app *ghapp.App, fingerprint, holder string, forget bool, scan *holderScan) {
	if app.Key(fingerprint) == nil {
		s.warnf("the key %s, which %s held, isn't in the App record", fingerprint, holder)
	}

	if k := app.Key(fingerprint); k != nil && k.Stored {
		s.sayf("The key %s stays in key store %s.", fingerprint, app.KeyStore)

		return
	}

	holders := slices.DeleteFunc(scan.holders(fingerprint), func(h string) bool { return strings.EqualFold(h, holder) })
	if len(holders) > 0 {
		s.sayf("The key %s is still held by %s.", fingerprint, joinNames(holders))

		return
	}

	if unnamed := slices.DeleteFunc(scan.unnamed(app, fingerprint), func(h string) bool { return strings.EqualFold(h, holder) }); len(unnamed) > 0 {
		s.warnf("the App record says %s holds the key %s, and no %s there says otherwise, so it isn't called orphaned",
			joinNames(unnamed), fingerprint, varFingerprint)

		return
	}

	unreadable := slices.DeleteFunc(slices.Clone(scan.unreadable), func(h string) bool { return strings.EqualFold(h, holder) })
	if len(unreadable) > 0 {
		s.warnf("can't read %s, which may hold the key %s, so it isn't called orphaned", scan.reasons(unreadable), fingerprint)

		return
	}

	if s.appGone {
		if app.Key(fingerprint) != nil {
			s.changeRecord("drop the key "+fingerprint+", which went with the app, from the App record", func() { app.DropKey(fingerprint) })
		}

		return
	}

	s.orphan(app, fingerprint, forget)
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

	vars := s.variables(org)
	switch vars.state {
	case unknown, absent:
		return s.orgCallError(vars.why, "reading "+org+"'s variables")
	case present:
	}

	orgVars := appOnly(vars.value)

	sec := s.orgSecret(org)
	if sec.state == unknown {
		return sec.why
	}

	hasSecret := sec.state == present
	uninstall := func() error { return nil }

	var (
		keys []string
		scan *holderScan
	)

	if app != nil {
		if uninstall, err = s.planUninstallFromOrg(app, org); err != nil {
			return err
		}

		keys = heldKeys(app, org, orgVars[varFingerprint])

		switch read, err := s.scanHolders(app, org, true); {
		case err == nil:
			scan = read
		case needsScan(app, keys) || s.limits.Err() != nil:
			return err
		default:
			s.warnf("can't look for repositories that keep credentials of their own: %v", err)
		}
	}

	if !s.apply {
		s.sayf("Would uninstall the app %s from %s as a whole:", s.bold(appSlug(app)), s.bold(org))
	}

	err = s.applyPlan(changePlan{
		take: &step{"delete " + org + "'s credentials", func() error {
			if !hasSecret && len(orgVars) == 0 {
				s.sayf("%s holds no credentials of the app.", org)

				return nil
			}

			return s.deleteOrgCreds(org, orgVars, hasSecret)
		}},
		uninstall: &step{"uninstall the app from " + org, uninstall},
		settle: &step{"check whether its key is orphaned", func() error {
			for _, fp := range keys {
				s.settleKey(app, fp, org, forget, scan)
			}

			return nil
		}},
		record: &step{"record that " + org + " holds no key", func() error {
			if app != nil {
				app.RemoveHolder(org)

				if app.KeyStore == ghapp.StoreOrg {
					s.sayf("The App record keeps key store org for %s; install --org sets the organization's secret again.", app.Slug)
				}
			}

			return s.saveRecord(rec)
		}},
	})
	if err != nil {
		return err
	}

	// Only now, so that a failed run doesn't name these as what to run next.
	if scan != nil {
		s.listOwnCreds(scan, org, app, keys)
	}

	return nil
}

// planUninstallFromOrg works out how to uninstall the app from the
// organization: by API with the key at hand, otherwise on the
// installation's settings page.
func (s *appSession) planUninstallFromOrg(app *ghapp.App, org string) (func() error, error) {
	say := func(format string, args ...any) func() error {
		return func() error {
			s.sayf(format, args...)

			return nil
		}
	}

	switch key := s.keyAtHandIfStored(app); key.state {
	case present:
		client, err := s.appClient(issuer(app), key.value)
		if err != nil {
			return nil, err
		}

		inst, _, err := ghapp.GetInstallation(s.ctx, client, org, "")
		if err != nil {
			return nil, err
		}

		if inst == nil {
			return say("The app %s isn't installed in %s.", app.Slug, org), nil
		}

		return func() error { return s.deleteInstallation(client, key.value, inst.ID) }, nil
	case absent, unknown:
	}

	if s.appGone {
		return say("The app %s is already gone on GitHub.", app.Slug), nil
	}

	switch inst := s.orgAppInstallation(org, app); inst.state {
	case unknown:
		return nil, inst.why
	case absent:
		return say("The app %s isn't installed in %s.", app.Slug, org), nil
	case present:
		return func() error {
			s.openPage("the installation's settings", "uninstall it there", s.installationURL(app, inst.value.ID))

			return nil
		}, nil
	}

	return nil, nil
}

// listOwnCreds lists the repositories that keep credentials of their own,
// with the command that takes them away, and apart from them those the scan
// kept only because their variables can't be tied to the app or another.
func (s *appSession) listOwnCreds(scan *holderScan, org string, app *ghapp.App, keys []string) {
	if len(scan.unreadable) > 0 {
		s.warnf("can't read %s, which may keep credentials of the app", scan.reasons(scan.unreadable))
	}

	// keys has the one the organization's variable named, which the record
	// may lack.
	fps := slices.Clone(keys)
	for _, k := range app.Keys {
		fps = append(fps, k.Fingerprint)
	}

	isOrg := func(h string) bool { return strings.EqualFold(h, org) }

	own := append(scan.appHolders(app, fps), scan.recordedSecretOnly(app)...)
	slices.SortFunc(own, holderOrder)
	own = slices.DeleteFunc(slices.Compact(own), isOrg)

	untied := slices.DeleteFunc(slices.SortedFunc(maps.Keys(scan.vars), holderOrder), func(h string) bool {
		return isOrg(h) || slices.Contains(own, h)
	})

	s.suggestUninstall("These repositories keep credentials of their own; take them away with uninstall --repo:", own)
	s.suggestUninstall("Check these first: their variables can't be tied to the app, and may be another's:", untied)
}

// suggestUninstall prints, under heading, the command that takes each of
// repos' credentials away.
func (s *appSession) suggestUninstall(heading string, repos []string) {
	if len(repos) == 0 {
		return
	}

	s.sayf("%s\n", heading)

	for _, r := range repos {
		s.sayf("  %s", s.notice(s.cmd("uninstall --repo "+r+" --apply")))
	}
}
