package cli

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/values"
)

// GitHubAppKeyCmd is `checkmuxer github app key`.
type GitHubAppKeyCmd struct {
	List   GitHubAppKeyListCmd   `cmd:"" help:"List the app's keys, by fingerprint, with where each is stored and what holds it."`
	Rotate GitHubAppKeyRotateCmd `cmd:"" help:"Replace a key with a new one wherever it is held."`
	Forget GitHubAppKeyForgetCmd `cmd:"" help:"Drop an orphaned key from the App record, once it is deleted on GitHub."`
}

// GitHubAppKeyListCmd is `checkmuxer github app key list`.
type GitHubAppKeyListCmd struct {
	appFlags  `embed:""`
	ownerFlag `embed:"" kong:"set='ownerHelp=The app\\'s owner. Can be left out when only one app is recorded.',set='ownerPlaceholder=OWNER'"`
}

// Run implements the command.
func (c *GitHubAppKeyListCmd) Run(env *Env) error {
	return runApp(env, c.appFlags, true, true, func(s *appSession) error {
		if err := s.resolveHost(""); err != nil {
			return err
		}

		rec, err := s.lockRecord()
		if err != nil {
			return err
		}
		defer rec.Close()

		app, err := s.pickApp(rec, c.Owner)
		if err != nil {
			return err
		}

		scan, err := s.scanHolders(app, app.Owner, app.OwnerType == ghapp.OwnerOrganization)
		if err != nil {
			return err
		}

		s.listKeys(app, scan)

		return s.saveRecord(rec)
	})
}

// listKeys lists each key GitHub's variables or the record know, and
// brings the record's holders up to date.
func (s *appSession) listKeys(app *ghapp.App, scan *holderScan) {
	fps := scan.fingerprints()
	for _, k := range app.Keys {
		if !slices.Contains(fps, k.Fingerprint) {
			fps = append(fps, k.Fingerprint)
		}
	}

	settings := s.appSettingsURL(app, "key_pairs")

	if len(fps) == 0 {
		s.sayf("The app %s has no keys checkmuxer knows of. GitHub lists them on %s", s.bold(app.Slug), s.notice(settings))
		s.warnUnreadable(scan)

		return
	}

	s.sayf("Keys of the app %s, key store %s:\n", s.bold(app.Slug), app.KeyStore)

	var orphans []string

	for _, fp := range fps {
		k := app.Key(fp)
		who := scan.holdersOf(app, fp)
		gh := who.named

		if k == nil {
			s.warnf("the key %s is held by %s but isn't in the App record; adding it", fp, joinNames(gh))
			k = app.EnsureKey(fp)
		}

		var unknown []string

		unnamed := who.unnamed

		for _, h := range k.Holders {
			switch {
			case slices.Contains(unnamed, h):
			case slices.ContainsFunc(scan.unreadable, func(u string) bool { return strings.EqualFold(u, h) }):
				unknown = append(unknown, h)
			case !slices.ContainsFunc(gh, func(g string) bool { return strings.EqualFold(g, h) }):
				s.warnf("the App record says %s holds the key %s, but its %s says otherwise; dropping it as a holder", h, fp, varFingerprint)
			}
		}

		k.Holders = slices.Concat([]string{}, gh, unknown, unnamed)

		where := ""
		if k.Stored {
			where = ", stored in key store " + app.KeyStore
		}

		// A repository that can't be read may hold it, recorded or not.
		var held string

		switch {
		case len(scan.unreadable) == 0 && len(gh) == 0:
			held = "held by nothing"
		case len(scan.unreadable) == 0:
			held = "held by " + joinNames(gh)
		case len(gh) == 0:
			held = "maybe held by " + joinNames(scan.unreadable) + " (can't be read)"
		default:
			held = "held by " + joinNames(gh) + ", maybe by " + joinNames(scan.unreadable) + " (can't be read)"
		}

		if len(unnamed) > 0 {
			if len(gh) == 0 && len(scan.unreadable) == 0 {
				held = "maybe held by " + joinNames(unnamed) + " (no " + varFingerprint + " there)"
			} else {
				held += ", maybe by " + joinNames(unnamed) + " (no " + varFingerprint + " there)"
			}
		}

		// Recomputed from this scan, so a key GitHub shows held again is no
		// longer orphaned, and one an unreadable holder may hold isn't
		// called orphaned.
		k.Orphaned = len(k.Holders) == 0 && !k.Stored && len(scan.unreadable) == 0

		if k.Orphaned {
			orphans = append(orphans, fp)
			held += ", orphaned"
		}

		s.sayf("  %s%s, %s", s.bold(fp), where, held)
	}

	s.warnUnreadable(scan)

	s.sayf("\nGitHub lists the app's keys by the same fingerprint on %s; one listed there and not here is held by nothing checkmuxer knows of.", s.notice(settings))

	for _, fp := range orphans {
		s.warnf("the key %s is orphaned: held by nothing, it still signs as the app until it is deleted on %s; "+
			"then drop it with `%s`", fp, settings, s.cmd("key forget --owner "+app.Owner+" --fingerprint "+fp+" --apply"))
	}
}

func (s *appSession) warnUnreadable(scan *holderScan) {
	if len(scan.unreadable) > 0 {
		s.warnf("can't read %s, which may hold a key of the app", scan.reasons(scan.unreadable))
	}
}

// GitHubAppKeyForgetCmd is `checkmuxer github app key forget`.
type GitHubAppKeyForgetCmd struct {
	appFlags    `embed:""`
	ownerFlag   `embed:"" kong:"set='ownerHelp=The app\\'s owner. Can be left out when only one app is recorded.',set='ownerPlaceholder=OWNER'"`
	Fingerprint values.SHA256 `help:"The orphaned key to forget." placeholder:"FINGERPRINT" required:""`
	applyFlag   `embed:"" set:"applyHelp=Do it, rather than only saying what it would do."`
}

// Run implements the command.
func (c *GitHubAppKeyForgetCmd) Run(env *Env) error {
	return runApp(env, c.appFlags, c.Apply, true, func(s *appSession) error {
		if err := s.resolveHost(""); err != nil {
			return err
		}

		rec, err := s.openRecord()
		if err != nil {
			return err
		}
		defer rec.Close()

		app, err := s.pickApp(rec, c.Owner)
		if err != nil {
			return err
		}

		fp := string(c.Fingerprint)

		k := app.Key(fp)
		if k == nil {
			return fmt.Errorf("the App record has no key %s for the app %s", fp, app.Slug)
		}

		if k.Stored {
			return fmt.Errorf("the key %s is the one in key store %s; rotate it first with `%s`", fp, app.KeyStore, s.cmd("key rotate --owner "+app.Owner))
		}

		scan, err := s.scanHolders(app, app.Owner, app.OwnerType == ghapp.OwnerOrganization)
		if err != nil {
			return err
		}

		who := scan.holdersOf(app, fp)
		if len(who.named) > 0 {
			return fmt.Errorf("the key %s is still held by %s", fp, joinNames(who.named))
		}

		if len(who.unnamed) > 0 {
			return fmt.Errorf("the App record says %s holds the key %s, and no %s there says otherwise; give it a key there first, with install --force and --import-key-file or --key-source",
				joinNames(who.unnamed), fp, varFingerprint)
		}

		if len(scan.unreadable) > 0 {
			return fmt.Errorf("can't read %s, which may hold the key %s", scan.reasons(scan.unreadable), fp)
		}

		if err := s.local("drop the key "+fp+" from the App record, taking your word that it is deleted on GitHub", func() error {
			app.DropKey(fp)

			return s.saveRecord(rec)
		}); err != nil {
			return err
		}

		if !s.apply {
			s.sayf("\nNothing was changed; run it again with --apply.")
		}

		return nil
	})
}

// GitHubAppKeyRotateCmd is `checkmuxer github app key rotate`.
type GitHubAppKeyRotateCmd struct {
	appFlags        `embed:""`
	ownerFlag       `embed:"" kong:"set='ownerHelp=The app\\'s owner. Can be left out when only one app is recorded.',set='ownerPlaceholder=OWNER'"`
	Fingerprint     values.SHA256 `help:"The key to replace. Defaults to the stored key, or the organization's with key store org." placeholder:"FINGERPRINT"`
	importKeyFlag   `embed:"" set:"keyFileHelp=The new key, already generated; deleted from disk after unless it goes to a file store."`
	forgetKeyFlag   `embed:"" set:"forgetKeyHelp=Drop the old key from the App record at once, rather than tracking it as orphaned."`
	noBrowserFlag   `embed:"" set:"noBrowserHelp=Print the settings URL, without opening a browser."`
	applyFlag       `embed:"" set:"applyHelp=Do it, rather than only saying what it would do."`
	downloadDirFlag `embed:""`
}

// Run implements the command.
func (c *GitHubAppKeyRotateCmd) Run(env *Env) error {
	return runApp(env, c.appFlags, c.Apply, c.NoBrowser, func(s *appSession) error {
		s.downloadDir = c.DownloadDir

		if err := s.resolveHost(""); err != nil {
			return err
		}

		rec, err := s.openRecord()
		if err != nil {
			return err
		}
		defer rec.Close()

		app, err := s.pickApp(rec, c.Owner)
		if err != nil {
			return err
		}

		return s.rotate(rec, app, c)
	})
}

func (s *appSession) oldKey(app *ghapp.App, flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}

	switch app.KeyStore {
	case ghapp.StoreFile, ghapp.StoreKeyring:
		if k := app.StoredKey(); k != nil {
			return k.Fingerprint, nil
		}

		return "", fmt.Errorf("the App record has no stored key for %s; give --fingerprint", app.Slug)
	case ghapp.StoreOrg:
		vars := s.variables(app.Owner)
		switch vars.state {
		case unknown, absent:
			return "", s.orgCallError(vars.why, "reading "+app.Owner+"'s variables")
		case present:
		}

		if fp := namedKey(vars.value); fp != "" {
			return fp, nil
		}

		return "", fmt.Errorf("%s has no %s; give --fingerprint", app.Owner, varFingerprint)
	}

	return "", fmt.Errorf("the app %s keeps no key (key store none), so there is no stored key to rotate; give --fingerprint", app.Slug)
}

// rotation is what key rotate read, and what it changes.
type rotation struct {
	rec *appRecord
	app *ghapp.App
	old string
	key *ghapp.Key
	// entry is the old key's in the App record, when it has one, and
	// storeHolds says it is the one in the key store, to replace.
	entry      *ghapp.KeyEntry
	storeHolds bool
	scan       *holderScan
	// holders are those of the old key, to give the new one; done are those
	// that have the new one already, after a run that stopped.
	holders, done []string
	// orgSecrets are the organization's secret, when it is one of them.
	orgSecrets map[string]orgSecretVisibility
	// given got the new key, and keep still hold the old one.
	given, keep []string
	// usable says the new key was got and is the app's, or couldn't be
	// checked, and recorded that the App record has the rotation.
	usable, recorded bool
}

// orgSecretVisibility is what an organization secret is visible to, which
// giving it a new key keeps.
type orgSecretVisibility struct {
	visibility string
	ids        []int64
	// unselected are, for each selected variable naming the app, those of
	// ids it isn't selected for, as after adding one that stopped part way.
	unselected map[string][]int64
}

func (s *appSession) rotate(rec *appRecord, app *ghapp.App, c *GitHubAppKeyRotateCmd) error {
	r, err := s.readRotation(rec, app, c)
	if err != nil {
		return err
	}

	if !s.apply {
		s.sayf("Would replace the key %s of the app %s:", s.bold(r.old), s.bold(app.Slug))
	}

	return s.applyPlan(changePlan{
		key:  &step{"get the new key", func() error { return s.newRotationKey(r) }},
		give: &step{"give it to every holder of " + r.old, func() error { return s.giveRotationKey(r) }},
		store: &step{"put it in the key store", func() error {
			if !r.storeHolds {
				return nil
			}

			return s.replaceStored(app, r.key, r.old)
		}},
		record: &step{"record the new key, and the old one as orphaned", func() error {
			s.recordRotation(r, r.storeHolds)

			app.EnsureKey(r.old).Stored = false

			if len(r.keep) == 0 {
				s.orphan(app, r.old, c.ForgetKey)
			} else {
				s.warnf("the old key %s is still held by %s, so it isn't orphaned", r.old, joinNames(r.keep))
			}

			if err := s.saveRecord(rec); err != nil {
				return err
			}

			r.recorded = true

			return nil
		}},
		// Last, since running it again needs the file until all else is done.
		cleanup: &step{"delete the new key's file", func() error {
			switch {
			case r.key.Path != "" && !r.key.Path.SameFile(app.KeyFile):
				return s.deleteKeyFile(r.key)
			case !s.apply:
				s.describe("delete the new key's download")
			}

			return nil
		}},
		failed: func(err error) error {
			// With the rotation recorded, the command to finish it is
			// refused when no holder has the new key, or the record dropped
			// the old one and it can't tell.
			if r.recorded && (len(r.done)+len(r.given) == 0 || c.ForgetKey && !r.forgotten()) {
				s.warnf("the rotation is done but for the new key's file, %s: delete it", r.key.Path)

				return err
			}

			// A key got in the browser is left on disk even with nothing
			// changed, and a plain run again would ask for another.
			if s.apply && r.key != nil && r.key.Path != "" && (s.changes > 0 || r.usable && c.ImportKeyFile == "") {
				args := "key rotate --owner " + app.Owner + " --fingerprint " + r.old + " --import-key-file " + shellWord(string(r.key.Path))
				if c.ForgetKey {
					args += " --forget-key"
				}

				how := "Finish rotating the key with"
				if c.ImportKeyFile == "" {
					how += " the command below, also where another message here says to run this again, which would ask for another key"
				}

				fmt.Fprintf(s.env.Stderr, "%s:\n\n  %s\n\n", how, s.cmd(args+" --apply"))
			}

			return err
		},
	})
}

// readRotation reads what key rotate needs, and refuses before anything
// changes.
func (s *appSession) readRotation(rec *appRecord, app *ghapp.App, c *GitHubAppKeyRotateCmd) (*rotation, error) {
	old, err := s.oldKey(app, string(c.Fingerprint))
	if err != nil {
		return nil, err
	}

	r := &rotation{rec: rec, app: app, old: old, entry: app.Key(old), orgSecrets: map[string]orgSecretVisibility{}}
	r.storeHolds = r.entry != nil && r.entry.Stored && (app.KeyStore == ghapp.StoreFile || app.KeyStore == ghapp.StoreKeyring)

	if r.scan, err = s.scanHolders(app, app.Owner, app.OwnerType == ghapp.OwnerOrganization); err != nil {
		return nil, err
	}

	if c.ImportKeyFile != "" {
		if r.key, err = ghapp.ReadKeyFile(c.ImportKeyFile); err != nil {
			return nil, err
		}

		if r.key.Fingerprint != old {
			r.done = r.scan.holdersOf(app, r.key.Fingerprint).named
		}
	}

	// The scan, not the record's orphaned flag, says whether anything holds
	// it, since another computer may have given it to a holder since.
	who := r.scan.holdersOf(app, old)
	r.holders = who.named

	// Every holder may have the new key already, after a run that stopped.
	finishing := len(r.done) > 0 && (r.entry != nil || c.ForgetKey && r.forgotten())

	if len(r.holders) == 0 && !r.storeHolds && !finishing {
		if len(r.scan.unreadable) > 0 {
			return nil, fmt.Errorf("can't read %s, which may be all that holds the key %s", r.scan.reasons(r.scan.unreadable), old)
		}

		if r.entry != nil && r.entry.Orphaned {
			return nil, fmt.Errorf("the key %s is orphaned, so nothing holds it to give a new key to; drop it with `%s`", old, s.cmd("key forget --owner "+app.Owner+" --fingerprint "+old))
		}

		if len(who.unnamed) > 0 {
			return nil, fmt.Errorf("the App record says %s holds the key %s, but no %s there names it, so there is nothing to give a new key to; "+
				"give it the new key there, with install --import-key-file and --force", joinNames(who.unnamed), old, varFingerprint)
		}

		return nil, fmt.Errorf("nothing holds the key %s, so there is nothing to give a new key to", old)
	}

	if r.storeHolds {
		may := []string{old}
		if r.key != nil {
			may = append(may, r.key.Fingerprint)
		}

		if err := s.checkStoreSlot(app, old, may...); err != nil {
			return nil, err
		}
	}

	return r, s.readOrgSecrets(r)
}

// forgotten says an old key with no entry can be the one a rotation with
// --forget-key dropped: the key store has the new one, or no other key is
// held, as one would be if --fingerprint were mistyped.
func (r *rotation) forgotten() bool {
	if k := r.app.StoredKey(); k != nil {
		return k.Fingerprint == r.key.Fingerprint
	}

	return !slices.ContainsFunc(r.scan.fingerprints(), func(fp string) bool { return fp != r.old && fp != r.key.Fingerprint })
}

// readOrgSecrets reads the visibility of the secret of each organization
// among the holders, which setting it has to give again.
func (s *appSession) readOrgSecrets(r *rotation) error {
	for _, h := range slices.Concat(r.holders, r.done) {
		if strings.Contains(h, "/") {
			continue
		}

		var vis orgSecretVisibility

		switch sec := s.orgSecret(h); sec.state {
		case unknown:
			return sec.why
		case absent:
			// Giving it the key says it has none.
			continue
		case present:
			vis.visibility = sec.value.Visibility
		}

		// GitHub takes a selected secret set without its repositories as
		// visible to none, so they are set again, as GitHub lists them for
		// the secret.
		if vis.visibility == visibilitySelected {
			ids := s.orgSelectedRepos(h, kindSecrets, secretKey)
			switch ids.state {
			case unknown, absent:
				return ids.why
			case present:
				vis.ids = ids.value
			}

			var err error
			if vis.unselected, err = s.unselectedIdentity(h, vis.ids); err != nil {
				return err
			}
		}

		r.orgSecrets[h] = vis
	}

	return nil
}

// unselectedIdentity is, for each of the organization's selected variables
// naming the app, those of ids it isn't selected for.
func (s *appSession) unselectedIdentity(org string, ids []int64) (map[string][]int64, error) {
	vis, err := s.orgVarVisibility(org)
	if err != nil {
		return nil, err
	}

	out := map[string][]int64{}

	for name, v := range vis {
		if name == varFingerprint || v != visibilitySelected {
			continue
		}

		selected := s.orgSelectedRepos(org, kindVariables, name)
		switch selected.state {
		case unknown, absent:
			return nil, selected.why
		case present:
		}

		for _, id := range ids {
			if !slices.Contains(selected.value, id) {
				out[name] = append(out[name], id)
			}
		}
	}

	return out, nil
}

// newRotationKey gets the new key, from the browser unless --import-key-file gave
// it, and refuses the old one and another app's.
func (s *appSession) newRotationKey(r *rotation) error {
	if r.key == nil {
		key, err := s.generateKey(r.app)
		if err != nil {
			return err
		}

		r.key = key
	}

	if r.key.Fingerprint == r.old {
		return fmt.Errorf("the new key %s is the old one", r.old)
	}

	if r.key.Fingerprint != "" {
		if err := s.verifyKey(r.app, r.key); err != nil {
			// One GitHub didn't get to check may still be the app's.
			r.usable = errors.Is(err, errKeyUnchecked)

			return err
		}
	}

	r.usable = true

	return nil
}

// giveRotationKey gives every holder of the old key the new one, and stops,
// once each has been tried, when one that can be read didn't take it.
func (s *appSession) giveRotationKey(r *rotation) error {
	var failed, staleFP, unrestored []string

	// Read again: getting the key may have taken an hour, and setting a
	// secret writes its selection back.
	clear(r.orgSecrets)

	if err := s.readOrgSecrets(r); err != nil {
		return err
	}

	for _, h := range r.holders {
		if err := s.giveHolderKey(r, h); err != nil {
			if stale, ok := errors.AsType[*staleFingerprintError](err); ok {
				s.warnf("%s's secret holds the new key %s, but setting its %s failed, so it still names the old key; set it to %s: %v",
					h, r.key.Fingerprint, varFingerprint, r.key.Fingerprint, stale.err)

				r.given = append(r.given, h)
				staleFP = append(staleFP, h)

				continue
			}

			s.warnf("%s keeps the old key %s, since giving it the new one failed: %v", h, r.old, err)
			failed = append(failed, h)

			continue
		}

		r.given = append(r.given, h)
	}

	for _, h := range r.done {
		if err := s.restoreIdentity(r, h); err != nil {
			s.warnf("%s holds the new key %s, but adding a variable that names the app failed: %v", h, r.key.Fingerprint, err)
			unrestored = append(unrestored, h)
		}
	}

	r.keep = slices.Clone(failed)

	for _, h := range r.scan.holdersOf(r.app, r.old).unnamed {
		s.warnf("the App record says %s holds the key %s, but it has no %s, so it isn't given the new key; check it before deleting the old one",
			h, r.old, varFingerprint)
		r.keep = append(r.keep, h)
	}

	for _, h := range r.scan.unreadable {
		s.warnf("can't read %s, which may hold the key %s; it keeps it", r.scan.reasons([]string{h}), r.old)
		r.keep = append(r.keep, h)
	}

	if len(failed) == 0 && len(staleFP) == 0 && len(unrestored) == 0 {
		return nil
	}

	if len(staleFP) > 0 && r.key.Path != "" {
		s.warnf("keep the new key's file %s: finishing the rotation reads it, and sets %s's %s",
			r.key.Path, joinNames(staleFP), varFingerprint)
	}

	// One that can never be written would otherwise stop every run.
	if len(failed) > 0 && s.limits.Err() == nil && (len(r.given)+len(r.done) > 0 || r.storeHolds) {
		s.warnf("if %s can't be written at all, delete %s there to leave it out, and run this again; "+
			"the old key in its secret stops working once it is deleted on GitHub", joinNames(failed), varFingerprint)
	}

	// A dry run gives no key, and goes on to the rest of the plan.
	if !s.apply {
		return nil
	}

	if len(r.given) == 0 && len(r.done) == 0 {
		kept := ""
		if r.key.Path != "" {
			kept = "; the new key is kept in " + string(r.key.Path)
		}

		err := fmt.Errorf("no holder took the new key %s, so the old key %s stays in use%s", r.key.Fingerprint, r.old, kept)

		// A holder only the scan found would otherwise be lost, once its
		// variable is deleted as advised. Nothing is recorded after a rate
		// limit.
		if len(failed) == 0 || s.limits.Err() != nil {
			return err
		}

		for _, h := range failed {
			r.app.AddHolder(r.old, h)
		}

		return errors.Join(err, s.saveRecord(r.rec))
	}

	err := fmt.Errorf("not every holder of the key %s has the new key %s, so the old key stays in use", r.old, r.key.Fingerprint)
	switch {
	case len(failed) > 0:
	case len(staleFP) > 0:
		err = fmt.Errorf("%s's %s still names the old key %s, so the rotation isn't finished", joinNames(staleFP), varFingerprint, r.old)
	default:
		err = fmt.Errorf("%s still lacks a variable naming the app, so the rotation isn't finished", joinNames(unrestored))
	}

	// A rate limit leaves the record as it was.
	if s.limits.Err() != nil {
		return err
	}

	s.recordRotation(r, false)

	return errors.Join(err, s.saveRecord(r.rec))
}

// recordRotation records who holds the new key, and who the old; stored
// says the key store has the new one now.
func (s *appSession) recordRotation(r *rotation, stored bool) {
	app := r.app

	holders := slices.Concat(r.done, r.given)
	slices.SortFunc(holders, holderOrder)

	if r.key.Fingerprint != "" {
		nk := app.EnsureKey(r.key.Fingerprint)

		// One that can't be read now keeps the new key the record gave it.
		for _, h := range r.scan.unreadable {
			if holds(app, r.key.Fingerprint, h) {
				holders = append(holders, h)
				r.keep = slices.DeleteFunc(r.keep, func(k string) bool { return strings.EqualFold(k, h) })
			}
		}

		// So does one that has the secret but no variable naming its key.
		for _, h := range r.scan.holdersOf(app, r.key.Fingerprint).unnamed {
			if !slices.ContainsFunc(holders, func(k string) bool { return strings.EqualFold(k, h) }) {
				holders = append(holders, h)
			}
		}

		slices.SortFunc(holders, holderOrder)
		nk.Holders = holders
		// The new key may be the stored one already.
		nk.Stored = nk.Stored || stored
	}

	app.EnsureKey(r.old).Holders = r.keep
}

// restoreIdentity gives a holder the variables naming the app that it
// lacks, which workflows need to use the key.
func (s *appSession) restoreIdentity(r *rotation, holder string) error {
	missingVars := missingIdentity(r.app, r.scan.vars[holder])

	if strings.Contains(holder, "/") {
		for _, kv := range missingVars {
			if err := s.apiChange(setRepoVariable(holder, kv[0], kv[1])); err != nil {
				return err
			}
		}

		return nil
	}

	sec, ok := r.orgSecrets[holder]
	if !ok {
		return nil
	}

	for _, kv := range missingVars {
		if err := s.setOrgVariable(holder, kv[0], kv[1], sec.visibility, false); err != nil {
			return err
		}

		for _, id := range sec.ids {
			if err := s.orgSelection(holder, true, id, map[string]string{kv[0]: visibilitySelected}, false); err != nil {
				return err
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(sec.unselected)) {
		for _, id := range sec.unselected[name] {
			if err := s.orgSelection(holder, true, id, map[string]string{name: visibilitySelected}, false); err != nil {
				return err
			}
		}
	}

	return nil
}

// giveHolderKey puts the new key in a holder's secret and fingerprint
// variable, keeping an organization secret's visibility.
func (s *appSession) giveHolderKey(r *rotation, holder string) error {
	key := r.key

	if strings.Contains(holder, "/") {
		if err := s.restoreIdentity(r, holder); err != nil {
			return err
		}

		if err := s.apiChange(setRepoSecret(holder, key)); err != nil {
			return err
		}

		if err := s.apiChange(setRepoVariable(holder, varFingerprint, s.fingerprintArg(key))); err != nil {
			return &staleFingerprintError{err: err}
		}

		return nil
	}

	sec, ok := r.orgSecrets[holder]
	if !ok {
		return fmt.Errorf("%s has no %s", holder, secretKey)
	}

	if err := s.restoreIdentity(r, holder); err != nil {
		return err
	}

	if err := s.apiChange(setOrgSecret(holder, key, sec.visibility, sec.ids)); err != nil {
		return s.orgCallError(err, "setting "+holder+"'s secret")
	}

	if err := s.apiChange(setOrgVariableValue(holder, varFingerprint, s.fingerprintArg(key))); err != nil {
		return &staleFingerprintError{err: err}
	}

	return nil
}

// staleFingerprintError is a holder whose secret got the new key, but whose
// fingerprint variable still names the old one.
type staleFingerprintError struct{ err error }

func (e *staleFingerprintError) Error() string { return e.err.Error() }
func (e *staleFingerprintError) Unwrap() error { return e.err }

// replaceStored puts key in the app's file or keyring store, in place of
// the key old.
func (s *appSession) replaceStored(app *ghapp.App, key *ghapp.Key, old string) error {
	switch app.KeyStore {
	case ghapp.StoreFile:
		return s.replaceKeyFile("replace the stored key "+old+" in "+string(app.KeyFile)+" with "+key.Describe()+", mode 0600",
			string(app.KeyFile), key, old)
	case ghapp.StoreKeyring:
		account := s.keyringAccount(app)

		return s.keyringPut("replace the stored key "+old+" in the system keyring, "+ghapp.KeyringService+" "+account+", with "+key.Describe(),
			account, key, old)
	}

	return errors.New("no key store to replace the key in")
}

// checkStoreSlot refuses, before any change, a key store that holds
// anything but one of the keys may, which replacing it would lose; old is
// the key the App record says is there.
func (s *appSession) checkStoreSlot(app *ghapp.App, old string, may ...string) error {
	var err error

	switch app.KeyStore {
	case ghapp.StoreFile:
		err = ghapp.CheckKeyFile(string(app.KeyFile), may...)
	case ghapp.StoreKeyring:
		account := s.keyringAccount(app)
		err = s.keyring(func(kr ghapp.Keyring) error { return kr.CheckSlot(account, may...) })
	}

	if _, ok := errors.AsType[*ghapp.SlotTakenError](err); ok {
		return fmt.Errorf("%w, where the App record says the stored key %s is, and replacing it would lose it: "+
			"move it elsewhere, or delete it if no one needs it, then run this again", err, old)
	}

	return err
}
