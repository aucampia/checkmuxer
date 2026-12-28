package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// GitHubCmd is `checkmuxer github`.
type GitHubCmd struct {
	App  GitHubAppCmd  `cmd:"" help:"Manage checkmuxer's GitHub App."`
	Fake GitHubFakeCmd `cmd:"" help:"Try checkmuxer against a fake GitHub API, which logs what it gets and reports what it would show."`
}

// GitHubAppCmd is `checkmuxer github app`.
type GitHubAppCmd struct {
	Create    GitHubAppCreateCmd    `cmd:"" help:"Register a GitHub App for checkmuxer, and put its key in a key store."`
	Install   GitHubAppInstallCmd   `cmd:"" help:"Install the app on a repository, or an organization as a whole, and give it the app's credentials."`
	Uninstall GitHubAppUninstallCmd `cmd:"" help:"Take the app's credentials away from a repository, or an organization, and uninstall it there."`
	Delete    GitHubAppDeleteCmd    `cmd:"" help:"Delete the app, on its settings page, and its stored key and record."`
	Key       GitHubAppKeyCmd       `cmd:"" help:"List, rotate and forget the app's keys."`
	Setup     GitHubAppSetupCmd     `cmd:"" help:"Create the app and install it on a repository, in one step."`
}

// GitHubAppSetupCmd is `checkmuxer github app setup`.
type GitHubAppSetupCmd struct {
	appFlags `embed:""`

	Owner       string `help:"Register the app for the organization ORG rather than for you."                                       placeholder:"ORG"`
	Name        string `help:"The app's name, unique on GitHub. Defaults to checkmuxer-ORG, or to checkmuxer- and a random suffix."`
	KeyStore    string `default:""                                                                                                  enum:",none,org,file,keyring" help:"Where the key goes: none, the repository's secret alone; org; file; or keyring, as for create. Defaults as for create, except none for a personal account's repository." placeholder:"none|org|file|keyring"`
	KeyFile     string `help:"Store the key in a file at PATH, rather than the default path."                                       placeholder:"PATH"            type:"path"`
	Repo        string `help:"The repository to install the app on, OWNER/NAME."                                                    placeholder:"OWNER/NAME"      xor:"target"`
	CurrentRepo bool   `help:"Install the app on the working directory's repository."                                               xor:"target"`
	NoBrowser   bool   `help:"Print the URLs to open, without opening a browser."`
	Apply       bool   `help:"Do it; without it, setup registers no app."`
}

// Validate implements kong's validation hook.
func (c *GitHubAppSetupCmd) Validate() error {
	if err := keyStoreXorFile(c.KeyStore, c.KeyFile); err != nil {
		return err
	}

	if c.Repo != "" && !repoPattern.MatchString(c.Repo) {
		return fmt.Errorf("--repo %q isn't OWNER/NAME", c.Repo)
	}

	return nil
}

// Run implements the command.
func (c *GitHubAppSetupCmd) Run(env *Env) error {
	return runApp(env, c.appFlags, c.Apply, c.NoBrowser, func(s *appSession) error {
		repo := c.Repo

		if c.CurrentRepo {
			r, host, err := s.currentRepo()
			if err != nil {
				return err
			}

			repo = r

			if err := s.resolveHost(host); err != nil {
				return err
			}
		} else if err := s.resolveHost(""); err != nil {
			return err
		}

		// With --apply the lock is held from here through the browser flow,
		// so no other command records an app meanwhile.
		rec, err := s.openRecord()
		if err != nil {
			return err
		}
		defer rec.Close()

		reg, err := s.prepareRegistration(rec, regOpts{owner: c.Owner, name: c.Name, store: c.KeyStore, keyFile: c.KeyFile, repo: repo})
		if err != nil {
			return err
		}

		if repo != "" {
			if err := s.precheckSetupRepo(reg, repo); err != nil {
				return err
			}
		}

		if reg.unfinished != nil {
			return s.finishSetup(reg, rec, repo)
		}

		if !s.apply {
			if err := s.describeRegistration(reg); err != nil {
				return err
			}

			if repo != "" {
				s.sayf("Would then install it on %s, and give %s the app's credentials, with the key %s.", s.bold(repo), repo, setupKeyDesc(reg))
			}

			return nil
		}

		if err := s.recordWritable(rec); err != nil {
			return err
		}

		s.plan(registrationSteps...)

		app, key, err := s.register(reg)
		if err != nil {
			return err
		}

		s.stepDone()

		if err := s.storeKey(reg, app, key, rec); err != nil {
			// With store none the key is only in memory, for the install
			// to put in the secret; the fallback writes it to a file.
			if reg.store == ghapp.StoreNone && repo != "" {
				return s.setupInstallFailed(err, reg, app, key, repo, false, false)
			}

			return err
		}

		return s.setupInstall(reg, rec, repo, app, key)
	})
}

// finishSetup finishes what an earlier create or setup left unfinished:
// it puts the key in the store, then installs the app as setup does.
func (s *appSession) finishSetup(reg *registration, rec *appRecord, repo string) error {
	done, err := s.finishStore(reg, rec)
	if err != nil {
		return err
	}

	if !s.apply {
		if repo != "" {
			s.sayf("Would then install it on %s, and give %s the app's credentials, with the key %s.", s.bold(repo), repo, setupKeyDesc(reg))
		}

		s.sayf("\nNothing was changed; run it again with --apply.")

		return nil
	}

	return errors.Join(s.setupInstall(reg, rec, repo, done.app, done.key), done.leftover)
}

// setupInstall installs the app setup has, with its key in memory, on
// repo, or with no repository says how to install it.
func (s *appSession) setupInstall(reg *registration, rec *appRecord, repo string, app *ghapp.App, key *ghapp.Key) error {
	if repo == "" {
		s.installHint(app)

		return nil
	}

	var installed bool

	in := installOpts{source: sourceMemory, key: key, app: app, rec: rec, confirmed: &installed}
	if reg.store == ghapp.StoreOrg {
		in.source = sourceOrg
	}

	err := s.ctx.Err()
	if err != nil {
		s.notDone = append(s.notDone, "install the app on "+repo)
		err = fmt.Errorf("interrupted, so the app isn't installed on %s: %w", repo, err)
	} else {
		err = s.installRepo(repo, in)
	}

	if err != nil {
		return s.setupInstallFailed(err, reg, app, key, repo, true, installed)
	}

	return nil
}

func setupKeyDesc(reg *registration) string {
	if reg.store == ghapp.StoreOrg {
		return "in " + reg.owner + "'s secret"
	}

	return "GitHub makes, held in memory"
}

// precheckSetupRepo checks what install would stop on and needs no app,
// before the app is registered.
func (s *appSession) precheckSetupRepo(reg *registration, repo string) error {
	r, err := s.repo(repo)
	if err != nil {
		return err
	}

	if !equalOwner(r.ownerName(), reg.owner) {
		return fmt.Errorf("%s belongs to %s, not %s, the app's owner; a private app can only be installed on its owner's account", repo, r.ownerName(), reg.owner)
	}

	free := reg.store == ghapp.StoreOrg && r.Visibility != visibilityPublic && s.orgFree(reg.owner)

	if free {
		return fmt.Errorf("%s is on GitHub Free, where the organization's secret doesn't reach %s, which is %s; pick another key store with --key-store",
			reg.owner, repo, r.Visibility)
	}

	switch has := s.hasSecret(repo); has.state {
	case unknown:
		return has.why
	case absent:
		return nil
	case present:
	}

	vars := s.variables(repo)
	switch vars.state {
	case unknown, absent:
		return vars.why
	case present:
	}

	return fmt.Errorf("%s has its own %s already, with the key %s; setup won't write over it: run create, then install --force",
		repo, secretKey, orDash(vars.value[varFingerprint]))
}

// setupInstallFailed keeps the key when the install fails after the app is
// registered, and says how to finish: naming the app when the App record
// doesn't hold it, for install to find it. With store org, install has no
// key to check the installation with, so it is told when that is done.
func (s *appSession) setupInstallFailed(err error, reg *registration, app *ghapp.App, key *ghapp.Key, repo string, recorded, installed bool) error {
	target := "--repo " + repo
	if !recorded {
		target += " --app-client-id " + shellWord(app.ClientID)
	}

	if reg.store == ghapp.StoreOrg && installed {
		target += " --installed"
	}

	finish := s.cmd("install " + target + " --apply")

	if reg.store == ghapp.StoreNone {
		path, ferr := s.writeFallbackKey(app.Owner, key)
		if ferr != nil {
			return errors.Join(err, fmt.Errorf("and writing the key to a file failed too, so it is lost; generate a new one on %s: %w",
				s.appSettingsURL(app, "key_pairs"), ferr))
		}

		finish = s.cmd("install " + target + " --key-file " + shellWord(path) + " --apply")
	}

	fmt.Fprintf(s.env.Stderr, "Finish the install with:\n\n  %s\n\n", finish)

	return err
}

func equalOwner(a, b string) bool { return strings.EqualFold(a, b) }
