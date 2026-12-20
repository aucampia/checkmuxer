package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// GitHubAppKeyCmd is `checkmuxer github app key`.
type GitHubAppKeyCmd struct {
	List   GitHubAppKeyListCmd   `cmd:"" help:"List the app's keys, by fingerprint, with where each is stored and what holds it."`
	Rotate GitHubAppKeyRotateCmd `cmd:"" help:"Replace a key with a new one wherever it is held."`
	Forget GitHubAppKeyForgetCmd `cmd:"" help:"Drop an orphaned key from the App record, once it is deleted on GitHub."`
}

// GitHubAppKeyListCmd is `checkmuxer github app key list`.
type GitHubAppKeyListCmd struct {
	appFlags `embed:""`

	Owner string `help:"The app's owner. Can be left out when only one app is recorded." placeholder:"OWNER"`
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

		return
	}

	s.sayf("Keys of the app %s, key store %s:\n", s.bold(app.Slug), app.KeyStore)

	var orphans []string

	for _, fp := range fps {
		k := app.Key(fp)
		gh := scan.holders(fp)

		if k == nil {
			s.warnf("the key %s is held by %s but isn't in the App record; adding it", fp, joinNames(gh))
			k = app.EnsureKey(fp)
		}

		var unknown []string

		for _, h := range k.Holders {
			switch {
			case slices.Contains(scan.unreadable, h):
				unknown = append(unknown, h)
			case !slices.ContainsFunc(gh, func(g string) bool { return strings.EqualFold(g, h) }):
				s.warnf("the App record says %s holds the key %s, but its %s says otherwise; dropping it as a holder", h, fp, varFingerprint)
			}
		}

		k.Holders = append(append([]string{}, gh...), unknown...)

		where := ""
		if k.Stored {
			where = ", stored in key store " + app.KeyStore
		}

		held := "held by nothing"
		if len(k.Holders) > 0 {
			held = "held by " + joinNames(gh)
			if len(unknown) > 0 {
				held += ", maybe by " + joinNames(unknown) + " (can't be read)"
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

	s.sayf("\nGitHub lists the app's keys by the same fingerprint on %s; one listed there and not here is held by nothing checkmuxer knows of.", s.notice(settings))

	for _, fp := range orphans {
		s.warnf("the key %s is orphaned: held by nothing, it still signs as the app until it is deleted on %s; "+
			"then drop it with `%s`", fp, settings, s.cmd("key forget --owner "+app.Owner+" --key "+fp+" --apply"))
	}
}

// GitHubAppKeyForgetCmd is `checkmuxer github app key forget`.
type GitHubAppKeyForgetCmd struct {
	appFlags `embed:""`

	Owner string `help:"The app's owner. Can be left out when only one app is recorded." placeholder:"OWNER"`
	Key   string `help:"The orphaned key to forget."                                     placeholder:"FINGERPRINT" required:""`
	Apply bool   `help:"Do it, rather than only saying what it would do."`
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

		k := app.Key(c.Key)
		if k == nil {
			return fmt.Errorf("the App record has no key %s for the app %s", c.Key, app.Slug)
		}

		if k.Stored {
			return fmt.Errorf("the key %s is the one in key store %s; rotate it first with `%s`", c.Key, app.KeyStore, s.cmd("key rotate"))
		}

		scan, err := s.scanHolders(app, app.Owner, app.OwnerType == ghapp.OwnerOrganization)
		if err != nil {
			return err
		}

		if holders := scan.holders(c.Key); len(holders) > 0 {
			return fmt.Errorf("the key %s is still held by %s", c.Key, joinNames(holders))
		}

		if len(scan.unreadable) > 0 {
			return fmt.Errorf("can't read %s, which may hold the key %s", joinNames(scan.unreadable), c.Key)
		}

		if err := s.local("drop the key "+c.Key+" from the App record, taking your word that it is deleted on GitHub", func() error {
			app.DropKey(c.Key)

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
	appFlags `embed:""`

	Owner     string `help:"The app's owner. Can be left out when only one app is recorded."                           placeholder:"OWNER"`
	Key       string `help:"The key to replace. Defaults to the stored key, or the organization's with key store org." placeholder:"FINGERPRINT"`
	KeyFile   string `help:"The new key, already generated; deleted from disk after unless it goes to a file store."   placeholder:"PATH"        type:"path"`
	ForgetKey bool   `help:"Drop the old key from the App record at once, rather than tracking it as orphaned."`
	NoBrowser bool   `help:"Print the settings URL, without opening a browser."`
	Apply     bool   `help:"Do it, rather than only saying what it would do."`
}

// Run implements the command.
func (c *GitHubAppKeyRotateCmd) Run(env *Env) error {
	return runApp(env, c.appFlags, c.Apply, c.NoBrowser, func(s *appSession) error {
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

		return "", fmt.Errorf("the App record has no stored key for %s; give --key", app.Slug)
	case ghapp.StoreOrg:
		vars, err := s.variables(app.Owner)
		if err != nil {
			return "", s.orgCallError(err, "reading "+app.Owner+"'s variables")
		}

		if fp := vars[varFingerprint]; fp != "" {
			return fp, nil
		}

		return "", fmt.Errorf("%s has no %s; give --key", app.Owner, varFingerprint)
	}

	return "", fmt.Errorf("the app %s keeps no key (key store none), so there is no stored key to rotate; give --key", app.Slug)
}

func (s *appSession) rotate(rec *appRecord, app *ghapp.App, c *GitHubAppKeyRotateCmd) error {
	old, err := s.oldKey(app, c.Key)
	if err != nil {
		return err
	}

	entry := app.Key(old)

	storeHolds := entry != nil && entry.Stored && (app.KeyStore == ghapp.StoreFile || app.KeyStore == ghapp.StoreKeyring)

	scan, err := s.scanHolders(app, app.Owner, app.OwnerType == ghapp.OwnerOrganization)
	if err != nil {
		return err
	}

	// The scan, not the record's orphaned flag, says whether anything holds
	// it, since another computer may have given it to a holder since.
	holders := scan.holders(old)
	if len(holders) == 0 && !storeHolds {
		if entry != nil && entry.Orphaned {
			return fmt.Errorf("the key %s is orphaned, so nothing holds it to give a new key to; drop it with `%s`", old, s.cmd("key forget --key "+old))
		}

		return fmt.Errorf("nothing holds the key %s, so there is nothing to give a new key to", old)
	}

	var key *ghapp.Key

	if c.KeyFile != "" {
		if key, err = ghapp.ReadKeyFile(c.KeyFile); err != nil {
			return err
		}
	}

	if storeHolds {
		may := []string{old}
		if key != nil {
			may = append(may, key.Fingerprint)
		}

		if err := s.checkStoreSlot(app, old, may...); err != nil {
			return err
		}
	}

	if !s.apply {
		s.sayf("Would replace the key %s of the app %s:", s.bold(old), s.bold(app.Slug))
	} else {
		s.plan("get the new key", "give it to every holder of "+old, "put it in the key store", "delete the new key's file", "record the new key, and the old one as orphaned")
	}

	if key == nil {
		if key, err = s.generateKey(app); err != nil {
			return err
		}
	}

	if key.Fingerprint == old {
		return fmt.Errorf("the new key %s is the old one", old)
	}

	if key.Fingerprint != "" {
		if err := s.verifyKey(app, key); err != nil {
			return err
		}
	}

	s.stepDone()

	var given, failed, staleFP []string

	for _, h := range holders {
		if err := s.giveHolderKey(h, key); err != nil {
			if stale, ok := errors.AsType[*staleFingerprintError](err); ok {
				s.warnf("%s's secret holds the new key %s, but setting its %s failed, so it still names the old key; set it to %s: %v",
					h, key.Fingerprint, varFingerprint, key.Fingerprint, stale.err)

				given = append(given, h)
				staleFP = append(staleFP, h)

				continue
			}

			s.warnf("%s keeps the old key %s, since giving it the new one failed: %v", h, old, err)
			failed = append(failed, h)

			continue
		}

		given = append(given, h)
	}

	for _, h := range scan.unreadable {
		s.warnf("can't read %s, which may hold the key %s; it keeps it", h, old)
		failed = append(failed, h)
	}

	if len(given) == 0 && len(holders) > 0 && !storeHolds {
		kept := ""
		if key.Path != "" {
			kept = "; the new key is kept in " + string(key.Path)
		}

		return fmt.Errorf("no holder took the new key %s, so the old key %s stays in use%s", key.Fingerprint, old, kept)
	}

	s.stepDone()

	if storeHolds {
		if err := s.replaceStored(app, key, old); err != nil {
			return err
		}
	}

	s.stepDone()

	switch {
	case key.Path != "" && !key.Path.SameFile(app.KeyFile) && len(staleFP) > 0:
		s.warnf("the new key's file %s is kept, since %s's %s still names the old key; delete it once that is set to %s",
			key.Path, joinNames(staleFP), varFingerprint, key.Fingerprint)
	case key.Path != "" && !key.Path.SameFile(app.KeyFile):
		if err := s.deleteKeyFile(key); err != nil {
			return err
		}
	case !s.apply:
		s.describe("delete the new key's download")
	}

	s.stepDone()

	if key.Fingerprint != "" {
		nk := app.EnsureKey(key.Fingerprint)
		nk.Holders = given
		// The new key may be the stored one already.
		nk.Stored = nk.Stored || storeHolds
	}

	if entry == nil {
		entry = app.EnsureKey(old)
	}

	entry.Stored = false
	entry.Holders = failed

	if len(failed) == 0 {
		s.orphan(app, old, c.ForgetKey)
	} else {
		s.warnf("the old key %s is still held by %s, so it isn't orphaned", old, joinNames(failed))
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

// giveHolderKey puts key in a holder's secret and fingerprint variable,
// keeping an organization secret's visibility.
func (s *appSession) giveHolderKey(holder string, key *ghapp.Key) error {
	if strings.Contains(holder, "/") {
		if err := s.ghChange(gh("secret", "set", secretKey, "--repo", holder).withKey(key)); err != nil {
			return err
		}

		if err := s.ghChange(gh("variable", "set", varFingerprint, "--repo", holder, "--body", s.fingerprintArg(key))); err != nil {
			return &staleFingerprintError{err: err}
		}

		return nil
	}

	sec, err := s.orgSecret(holder)
	if err != nil {
		return err
	}

	if sec == nil {
		return fmt.Errorf("%s has no %s", holder, secretKey)
	}

	args := []string{"secret", "set", secretKey, "--org", holder, "--visibility", sec.Visibility}

	if sec.Visibility == visibilitySelected {
		names, err := s.selectedRepoNames(holder)
		if err != nil {
			return err
		}

		if len(names) == 0 {
			args = append(args, "--no-repos-selected")
		} else {
			args = append(args, "--repos", strings.Join(names, ","))
		}
	}

	if err := s.ghChange(gh(args...).withKey(key)); err != nil {
		return s.orgCallError(err, "setting "+holder+"'s secret")
	}

	if err := s.ghChange(gh("api", methodFlag, "PATCH", "orgs/"+holder+"/actions/variables/"+varFingerprint,
		"-f", "name="+varFingerprint, "-f", "value="+s.fingerprintArg(key), "--silent")); err != nil {
		return &staleFingerprintError{err: err}
	}

	return nil
}

// staleFingerprintError is a holder whose secret got the new key, but whose
// fingerprint variable still names the old one.
type staleFingerprintError struct{ err error }

func (e *staleFingerprintError) Error() string { return e.err.Error() }
func (e *staleFingerprintError) Unwrap() error { return e.err }

// selectedRepoNames names the repositories the organization's secret is
// visible to.
func (s *appSession) selectedRepoNames(org string) ([]string, error) {
	ids, err := s.orgSelectedRepos(org, kindSecrets, secretKey)
	if err != nil || len(ids) == 0 {
		return nil, err
	}

	repos, err := s.ownerRepos(org, true)
	if err != nil {
		return nil, err
	}

	var names []string

	for _, r := range repos {
		if slices.Contains(ids, r.ID) {
			_, name := splitRepo(r.FullName)
			names = append(names, name)
		}
	}

	// gh sets the secret's repositories by name, so one the listing leaves
	// out would lose the secret.
	if len(names) < len(ids) {
		return nil, fmt.Errorf("%s's secret is visible to %d repositories, of which the listing of %s's repositories names only %d, "+
			"so it isn't changed, since that would take it away from the others", org, len(ids), org, len(names))
	}

	return names, nil
}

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
		err = ghapp.Keyring{}.CheckSlot(s.keyringAccount(app), may...)
	}

	if _, ok := errors.AsType[*ghapp.SlotTakenError](err); ok {
		return fmt.Errorf("%w, where the App record says the stored key %s is, and replacing it would lose it: "+
			"move it elsewhere, or delete it if no one needs it, then run this again", err, old)
	}

	return err
}
