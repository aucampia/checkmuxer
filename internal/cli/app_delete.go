package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// GitHubAppDeleteCmd is `checkmuxer github app delete`.
type GitHubAppDeleteCmd struct {
	appFlags          `embed:""`
	ownerFlag         `embed:"" kong:"set='ownerHelp=The app\\'s owner. Can be left out when only one app is recorded.',set='ownerPlaceholder=OWNER'"`
	RemoveCredentials bool `help:"First take the app's variables and secret away from every repository, or the organization, that still holds them."`
	noBrowserFlag     `embed:"" set:"noBrowserHelp=Print the settings URL, without opening a browser."`
	applyFlag         `embed:"" set:"applyHelp=Do it, rather than only saying what it would do."`
}

// Run implements the command.
func (c *GitHubAppDeleteCmd) Run(env *Env) error {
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

		return s.deleteApp(rec, app, c.RemoveCredentials)
	})
}

func (s *appSession) deleteApp(rec *appRecord, app *ghapp.App, removeCreds bool) error {
	isOrg := app.OwnerType == ghapp.OwnerOrganization

	key, keyErr := s.storedKey(app)
	if keyErr != nil {
		s.warnf("can't read the stored key, so the steps that need it are done in the browser: %v", keyErr)
	}

	// A stored key that is there but can't be read, or that GitHub refuses,
	// may be the only copy, and can't tell when the app is gone.
	unusable := keyErr != nil && !ghapp.IsKeyMissing(keyErr)

	gone := false

	if key != nil {
		_, err := s.getAppAs(s.ctx, issuer(app), key)

		switch {
		case errors.Is(err, ghapp.ErrAppGone):
			gone = true
		case errors.Is(err, ghapp.ErrKeyRefused):
			s.warnf("GitHub refuses the stored key %s, so the steps that need it are done in the browser", key.Fingerprint)

			key, unusable = nil, true
		}
	}

	scan, err := s.scanHolders(app, app.Owner, isOrg)
	if err != nil {
		return err
	}

	fps := make([]string, 0, len(app.Keys))
	for _, k := range app.Keys {
		fps = append(fps, k.Fingerprint)
	}

	holders := scan.appHolders(app, fps)

	// One with the secret and only some of the variables is in both.
	for _, h := range scan.recordedSecretOnly(app) {
		if !slices.ContainsFunc(holders, func(o string) bool { return strings.EqualFold(o, h) }) {
			holders = append(holders, h)
		}
	}

	slices.SortFunc(holders, holderOrder)

	if !s.apply {
		s.sayf("Would delete the app %s of %s:", s.bold(app.Slug), app.Owner)
	} else {
		s.plan("take the app's credentials away", "delete the app on GitHub", "delete the stored key and the app's record")
	}

	if len(holders) > 0 {
		s.warnf("these still hold the app's credentials: %s", joinNames(holders))
	}

	if len(scan.unreadable) > 0 {
		s.warnf("these can't be read, and may hold the app's credentials: %s", scan.reasons(scan.unreadable))
	}

	if removeCreds {
		for _, h := range holders {
			if err := s.removeHolderCreds(h, scan.vars[h]); err != nil {
				return err
			}
		}

		if len(scan.unreadable) > 0 {
			s.warnf("not done: taking the credentials away from %s, which can't be read", joinNames(scan.unreadable))
		}
	}

	s.stepDone()

	if gone {
		s.sayf("The app %s is already gone on GitHub.", app.Slug)
	} else {
		s.openPage("the app's Advanced settings", "delete the app there, since no API does; that also uninstalls it everywhere", s.appSettingsURL(app, "advanced"))

		if key != nil {
			if err := s.waitAppGone(app, key); err != nil {
				if errors.Is(err, ghapp.ErrKeyRefused) {
					return s.keptForDelete(app, err)
				}

				return err
			}
		}

		if unusable {
			return s.keptForDelete(app, nil)
		}
	}

	s.stepDone()

	for _, k := range app.Keys {
		if k.Orphaned {
			s.sayf("Dropping the orphaned key %s with the app, since deleting the app deletes its keys.", k.Fingerprint)
		}
	}

	if err := s.deleteStoredKey(app); err != nil {
		return err
	}

	if err := s.local("delete the app "+app.Slug+" from the App record", func() error {
		rec.Record.Remove(app)

		return s.saveRecord(rec)
	}); err != nil {
		return err
	}

	s.stepDone()

	if !s.apply {
		s.sayf("\nNothing was changed; run it again with --apply.")
	}

	return nil
}

// removeHolderCreds takes the app's credentials away from a holder, a
// repository or an organization.
func (s *appSession) removeHolderCreds(holder string, vars map[string]string) error {
	has := s.hasSecret(holder)
	switch has.state {
	case unknown:
		return has.why
	case present, absent:
	}

	secret := has.state == present

	if strings.Contains(holder, "/") {
		return s.deleteRepoCreds(holder, vars, secret)
	}

	return s.deleteOrgCreds(holder, vars, secret)
}

// waitAppGone waits, with the key at hand, until GET /app says the app is
// deleted, so the stored key isn't deleted while the app still needs it.
func (s *appSession) waitAppGone(app *ghapp.App, key *ghapp.Key) error {
	if !s.apply {
		s.sayf("  would wait until it is deleted, checking as the app")

		return nil
	}

	s.sayf("Waiting until it is deleted, checking as the app, up to an hour.")

	ctx, cancel := context.WithTimeout(s.ctx, browserWait)
	defer cancel()

	for {
		_, err := s.getAppAs(ctx, issuer(app), key)
		if errors.Is(err, ghapp.ErrAppGone) {
			s.sayf("The app %s is deleted.", app.Slug)

			return nil
		}

		if errors.Is(err, ghapp.ErrKeyRefused) {
			return err
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// keptForDelete is delete stopping, without a stored key that works, before
// it deletes the stored key and the app's record.
func (s *appSession) keptForDelete(app *ghapp.App, cause error) error {
	err := fmt.Errorf("can't tell when the app is gone without a stored key that works, so the stored key and the app's record are kept: "+
		"once the app is deleted, delete the stored key yourself and run `%s`", s.cmd("delete --owner "+app.Owner))
	if cause != nil {
		return fmt.Errorf("%w: %w", err, cause)
	}

	return err
}

// deleteStoredKey deletes the app's key from its file or the keyring.
func (s *appSession) deleteStoredKey(app *ghapp.App) error {
	switch app.KeyStore {
	case ghapp.StoreFile:
		return s.removeFileIfAny("delete the stored key "+string(app.KeyFile), string(app.KeyFile))
	case ghapp.StoreKeyring:
		account := s.keyringAccount(app)

		return s.keyringDelete("delete the stored key from the system keyring, "+ghapp.KeyringService+" "+account, account)
	}

	return nil
}
