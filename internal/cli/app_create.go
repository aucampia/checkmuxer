package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/setup"
)

const suffixBytes = 3

// GitHubAppCreateCmd is `checkmuxer github app create`.
type GitHubAppCreateCmd struct {
	appFlags      `embed:""`
	ownerFlag     `embed:"" kong:"set='ownerHelp=Register the app for the organization ORG rather than for you.',set='ownerPlaceholder=ORG'"`
	newAppFlags   `embed:"" kong:"set='keyStores=,org,file,keyring',set='keyStorePlaceholder=org|file|keyring',set='keyStoreHelp=Where the key goes: org, the organization\\'s secret; file; or keyring, the system keyring. Defaults to org for an organization on a paid plan, and keyring otherwise.'"`
	noBrowserFlag `embed:"" set:"noBrowserHelp=Print the URL to open, without opening a browser."`
	applyFlag     `embed:"" set:"applyHelp=Register the app and store its key, rather than only saying what it would do."`
}

// Validate implements kong's validation hook.
func (c *GitHubAppCreateCmd) Validate() error { return keyStoreXorFile(c.KeyStore, c.KeyFile) }

func keyStoreXorFile(store, file string) error {
	if store != "" && file != "" {
		return errors.New("--key-store and --key-file can't be used together")
	}

	return nil
}

// Run implements the command.
func (c *GitHubAppCreateCmd) Run(env *Env) error {
	return runApp(env, c.appFlags, c.Apply, c.NoBrowser, func(s *appSession) (err error) {
		var reg *registration

		registering := false

		defer func() {
			if !registering {
				err = s.nothingRegistered(reg, err)
			}
		}()

		if err := s.resolveHost(""); err != nil {
			return err
		}

		// With --apply the lock is held from here through the browser flow,
		// so no other command records an app meanwhile.
		rec, err := s.openRecord()
		if err != nil {
			return err
		}
		defer rec.Close()

		reg, err = s.prepareRegistration(rec, regOpts{owner: c.Owner, name: c.Name, store: c.KeyStore, keyFile: c.KeyFile})
		if err != nil {
			return err
		}

		if reg.unfinished != nil {
			done, err := s.finishStore(reg, rec)
			if err != nil {
				return err
			}

			if !s.apply {
				s.sayf("\nNothing was changed; run it again with --apply.")

				return nil
			}

			s.installHint(done.app)

			return done.leftover
		}

		if !s.apply {
			return s.describeRegistration(reg)
		}

		if err := s.recordWritable(rec); err != nil {
			return err
		}

		s.plan(registrationSteps...)

		registering = true

		app, key, err := s.register(reg)
		if err != nil {
			return err
		}

		s.stepDone()

		if err := s.storeKey(reg, app, key, rec); err != nil {
			return err
		}

		s.installHint(app)

		return nil
	})
}

// installHint says how to install the app next, one command a line, so
// each can be copied.
func (s *appSession) installHint(app *ghapp.App) {
	targets := []string{"--repo=" + app.Owner + "/NAME", "--current-repo"}
	if app.OwnerType == ghapp.OwnerOrganization {
		targets = append(targets, "--org="+app.Owner, "--current-org")
	}

	s.sayf("\nInstall it next, with one of:\n")

	for _, t := range targets {
		s.sayf("  %s", s.notice(s.cmd("install "+t+s.appArg(app.ClientID)+s.newAppSourceArg(app.KeyStore, strings.HasPrefix(t, "--org") || t == "--current-org"))))
	}

	s.sayf("")
}

type regOpts struct {
	owner, name, store, keyFile string
	// repo is the repository setup installs on, so store none is allowed.
	repo string
}

// registration is an app about to be registered.
type registration struct {
	owner string
	isOrg bool
	name  string
	// randomName says name has a random suffix, which a dry run doesn't
	// show, since the real run picks another.
	randomName bool
	store      string
	keyFile    string
	// orgVars are the organization's app variables there already.
	orgVars map[string]string
	// unfinished is the recorded app an earlier create registered and
	// didn't finish, for this one to finish rather than register another.
	unfinished *ghapp.App
	// repo is the repository setup installs on.
	repo string
	// held says the store holds the unfinished app's key already: the key
	// file, or the organization's secret with all its variables, as when
	// create stopped after putting it there, or install gave it them.
	held bool
}

// noAppYet stops when the record has an app of owner already, but for one
// create or setup left unfinished, which it returns, with true, for this one
// to finish.
func (s *appSession) noAppYet(rec *appRecord, owner string) (*ghapp.App, bool, error) {
	app := rec.Record.Find(s.server, owner)

	switch {
	case app == nil:
		return nil, false, nil
	case app.Unfinished != "":
		return app, true, nil
	}

	return nil, false, fmt.Errorf("%s already has the app %s on %s; one app an owner. Delete it first with `%s`",
		owner, app.Slug, s.host, s.cmd("delete --owner "+owner))
}

// finishCmd is the create command, or setup's with repo, that finishes an
// app left unfinished, putting the key in keyFile, when given, for store
// file.
func (s *appSession) finishCmd(app *ghapp.App, keyFile, repo string) string {
	args := "create"
	if repo != "" {
		args = "setup --repo " + repo
	}

	args += s.ownerArg(app.Owner, app.OwnerType == ghapp.OwnerOrganization)

	if keyFile != "" {
		args += " --key-file " + shellWord(keyFile)
	} else {
		args += " --key-store " + app.Unfinished
	}

	return s.cmd(args + " --apply")
}

// recordWritable stops before the app is registered when the App record
// can't be written, since the app would then be registered with no record
// of it.
func (s *appSession) recordWritable(rec *appRecord) error {
	if err := rec.locked.CheckWritable(); err != nil {
		return fmt.Errorf("can't write the App record %s, so what this changes would go unrecorded: %w", rec.Path, err)
	}

	return nil
}

// prepareRegistration checks everything that can be checked before the app
// is registered, so no key is made with nowhere to go.
func (s *appSession) prepareRegistration(rec *appRecord, o regOpts) (*registration, error) {
	reg := &registration{owner: o.owner, store: o.store, keyFile: o.keyFile, repo: o.repo}

	if reg.owner == "" || equalOwner(reg.owner, s.login) {
		reg.owner = s.login
	} else {
		acct, err := s.account(reg.owner)
		if err != nil {
			return nil, err
		}

		if acct.Type != ghTypeOrganization {
			return nil, fmt.Errorf("%[1]s %[2]s is a personal account, not an organization; leave %[1]s out to register the app for %[3]s", s.env.option("owner"), reg.owner, s.login)
		}

		reg.isOrg = true
	}

	unfinished, found, err := s.noAppYet(rec, reg.owner)
	if err != nil {
		return nil, err
	}

	if found {
		reg.unfinished = unfinished
	}

	var free bool

	if reg.isOrg {
		if free, err = s.orgFree(reg.owner); err != nil {
			// With reg, which says whether an app is registered already.
			return reg, err
		}
	}

	if reg.keyFile != "" {
		reg.store = ghapp.StoreFile
	}

	if reg.store == "" {
		switch {
		case reg.unfinished != nil:
			reg.store = reg.unfinished.Unfinished
		case o.repo != "" && !reg.isOrg:
			reg.store = ghapp.StoreNone
		case reg.isOrg && !free:
			reg.store = ghapp.StoreOrg
		default:
			reg.store = ghapp.StoreKeyring
		}
	}

	reg.name = o.name
	if reg.unfinished != nil {
		reg.name = reg.unfinished.Slug
	} else if reg.name == "" {
		reg.name, err = appName(reg.owner, reg.isOrg)
		if err != nil {
			return nil, err
		}

		reg.randomName = !reg.isOrg
	}

	return reg, s.checkStore(reg, o.repo, free)
}

// checkStore checks the key store can take the key.
func (s *appSession) checkStore(reg *registration, repo string, free bool) error {
	switch reg.store {
	case ghapp.StoreNone:
		if repo == "" {
			return fmt.Errorf("%s none needs a repository to put the key in; give --repo or --current-repo, or another key store", s.env.option("key-store"))
		}

		// Finishing deletes the key file, which would leave the key in
		// memory alone, and lost when the install fails.
		if reg.unfinished != nil {
			return fmt.Errorf("the app %[1]s is unfinished, with its key in %[2]s, which %[4]s none would delete; leave %[4]s out to put it in key store %[3]s",
				reg.unfinished.Slug, reg.unfinished.KeyFile, reg.unfinished.Unfinished, s.env.option("key-store"))
		}
	case ghapp.StoreOrg:
		if !reg.isOrg {
			return fmt.Errorf("%s org is for an organization's app, and %s is a personal account", s.env.option("key-store"), reg.owner)
		}

		if err := s.requireAdminOrg(s.env.option("key-store") + " org"); err != nil {
			return err
		}

		vars, full, err := s.orgStoreFree(reg)
		if err != nil {
			return err
		}

		reg.orgVars, reg.held = vars, full

		if free {
			s.warnf("%s is on GitHub Free, where an organization's secrets and variables reach its public repositories only; "+
				"private and internal ones need their own, with `install --key-source record` or `new`", reg.owner)
		}
	case ghapp.StoreFile:
		if reg.keyFile == "" {
			reg.keyFile = s.defaultKeyFile(reg.owner)
		}

		if _, err := os.Lstat(reg.keyFile); err == nil {
			// Only a create finishing reads what is there, as a regular file
			// holding the unfinished app's key.
			fp := reg.unfinishedFingerprint()
			if reg.held = fp != "" && ghapp.CheckKeyFile(reg.keyFile, fp) == nil; !reg.held {
				return fmt.Errorf("the key file %s is there already, and a key file is never written over", reg.keyFile)
			}

			// A key file is mode 0600; one others can read isn't taken as
			// the key's place, which would leave the key readable.
			if info, err := os.Stat(reg.keyFile); err != nil || info.Mode().Perm()&0o077 != 0 {
				return fmt.Errorf("the key file %s holds the app's key, but others can read it; run `chmod 600 %s`, then this again", reg.keyFile, shellWord(reg.keyFile))
			}
		}
	case ghapp.StoreKeyring:
		// A create stopped after putting the key there leaves the
		// unfinished app's key, which Put puts there again.
		account, may := ghapp.KeyringAccount(s.host, reg.owner), reg.unfinishedFingerprint()
		if err := s.keyring(func(kr ghapp.Keyring) error { return kr.CheckSlot(account, may) }); err != nil {
			return keyringSlotError(err)
		}
	}

	return nil
}

// orgStoreFree reads the owner's variables, and refuses when the owner holds
// an app's secret or variables, which key store org would write over, but
// for those of the app an earlier create left unfinished; full says the
// owner holds all of those already.
func (s *appSession) orgStoreFree(reg *registration) (vars map[string]string, full bool, err error) {
	owner := reg.owner

	read := s.variables(owner)
	switch read.state {
	case unknown, absent:
		return nil, false, s.orgCallError(read.why, s.env.option("key-store")+" org")
	case present:
	}

	sec := s.orgSecret(owner)
	switch sec.state {
	case unknown:
		return nil, false, s.orgCallError(sec.why, s.env.option("key-store")+" org")
	case present, absent:
	}

	vars = read.value
	has := sec.state == present

	own := appOnly(vars)
	if (len(own) > 0 || has) && !reg.finishesOrgCreds(own, has) {
		which := "an app's credentials"
		if slug := own[varSlug]; slug != "" {
			which = "the app " + slug + "'s credentials"
		}

		// With no client id there to carry, a variable would pick the app.
		unset := ""
		if own[varClientID] == "" && (s.lookup("CHECKMUXER_APP_CLIENT_ID") != "" || s.lookup("CHECKMUXER_APP_ID") != "") {
			unset = ", with CHECKMUXER_APP_CLIENT_ID and CHECKMUXER_APP_ID unset"
		}

		return nil, false, fmt.Errorf("%s holds %s already, which %s org would write over: "+
			"to use that app, run `%s`%s; otherwise take them away first, or pick another key store with --key-store",
			owner, which, s.env.option("key-store"), s.cmd("install --org "+owner+s.appArg(own[varClientID])+s.newAppSourceArg(ghapp.StoreOrg, true)), unset)
	}

	return vars, has && len(own) == len(appVars) && reg.finishesOrgCreds(own, true), nil
}

// finishesOrgCreds says whether the organization's app variables there
// already, own, and its secret, when it has one, are the ones an earlier
// create was putting there for the app it left unfinished, which this one
// writes over. The record names the organization as a holder of the app's
// key once that create set the secret; without that, the secret is another's.
func (reg *registration) finishesOrgCreds(own map[string]string, secret bool) bool {
	app := reg.unfinished
	if app == nil {
		return false
	}

	if k := app.Key(reg.unfinishedFingerprint()); secret && (k == nil || !slices.ContainsFunc(k.Holders, func(h string) bool { return equalOwner(h, reg.owner) })) {
		return false
	}

	for _, kv := range appVarValues(app, reg.unfinishedFingerprint()) {
		if v, ok := own[kv[0]]; ok && v != kv[1] {
			return false
		}
	}

	// What create was putting there is partial credentials, in the store it
	// was finishing; complete ones, such as install --org gave, are the
	// app's whichever store it was unfinished in.
	return app.Unfinished == ghapp.StoreOrg || secret && len(own) == len(appVars)
}

// unfinishedFingerprint is the key of the app an earlier create left
// unfinished, or empty.
func (reg *registration) unfinishedFingerprint() string {
	if reg.unfinished == nil {
		return ""
	}

	if stored := reg.unfinished.StoredKey(); stored != nil {
		return stored.Fingerprint
	}

	return ""
}

// appNamePrefix starts every app name checkmuxer picks.
const appNamePrefix = "checkmuxer-"

func appName(owner string, isOrg bool) (string, error) {
	if isOrg {
		return appNamePrefix + owner, nil
	}

	buf := make([]byte, suffixBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}

	return appNamePrefix + hex.EncodeToString(buf), nil
}

func (reg *registration) ownerDesc() string {
	if reg.isOrg {
		return "the organization " + reg.owner
	}

	return reg.owner
}

// describeRegistration is what a dry run of create says.
func (s *appSession) describeRegistration(reg *registration) error {
	name := reg.name
	if reg.randomName {
		name = appNamePrefix + "<random>"
	}

	// Without HTML escaping, so the placeholders read as they are.
	var manifest strings.Builder

	enc := json.NewEncoder(&manifest)
	enc.SetEscapeHTML(false)
	enc.SetIndent("  ", "  ")
	if err := enc.Encode(setup.NewManifest(name, "http://127.0.0.1:<port>/callback")); err != nil {
		return err
	}

	s.sayf("Would register the GitHub App %s for %s on %s, with the manifest:\n\n  %s", s.bold(name), reg.ownerDesc(), s.host, manifest.String())
	s.sayf("Would put its key in key store %s:", s.bold(reg.store))

	placeholder := &ghapp.App{Owner: reg.owner, Slug: name}
	key := &ghapp.Key{}

	switch reg.store {
	case ghapp.StoreOrg:
		if err := s.setOrgCreds(reg.owner, placeholder, key, visibilitySelected, reg.orgVars); err != nil {
			return err
		}
	case ghapp.StoreFile:
		s.describe("write the key to " + reg.keyFile + ", mode 0600")
	case ghapp.StoreKeyring:
		s.describe("put the key in the system keyring as " + ghapp.KeyringService + " " + ghapp.KeyringAccount(s.host, reg.owner))
	case ghapp.StoreNone:
		s.describe("keep the key in memory, for the repository's secret alone")
	}

	s.describe("record the app in " + ghapp.RecordPath(s.dataDir))
	s.sayf("\nNothing was registered and no key was made; run it again with --apply.")

	return nil
}

// nothingRegistered is err, from create or setup before registering, saying
// that nothing was registered when an interrupt may have caused it. It doesn't
// say so once reg has an unfinished app, which is registered already; before
// that, it speaks of this run only.
func (s *appSession) nothingRegistered(reg *registration, err error) error {
	if err == nil || s.ctx.Err() == nil || s.limits.Err() != nil || reg != nil && reg.unfinished != nil {
		return err
	}

	// Here rather than in runApp, which would put the error of a wait a second
	// interrupt ended in place of this one.
	return fmt.Errorf("nothing was registered: %w", s.withGivenUp(err))
}

// register runs the manifest flow and returns the app, with its key in
// memory.
func (s *appSession) register(reg *registration) (*ghapp.App, *ghapp.Key, error) {
	// Nothing is to be registered once a rate limit stopped the session.
	if err := s.limits.Err(); err != nil {
		return nil, nil, err
	}

	// Nor once interrupted.
	if err := s.ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("nothing was registered: %w", err)
	}

	ctx, cancel := context.WithTimeout(s.ctx, browserWait)
	defer cancel()

	org := ""
	if reg.isOrg {
		org = reg.owner
	}

	flow := &setup.Flow{ServerURL: s.server, APIURL: s.apiURL, Org: org, Name: reg.name, Warnf: s.warnf, Exchanging: s.holdInterrupts}

	start, err := flow.Listen(ctx)
	if err != nil {
		return nil, nil, err
	}

	// An interrupt since the check above leaves Wait to close the listener.
	if s.ctx.Err() == nil {
		if s.browse {
			fmt.Fprintf(s.env.Stderr, "Opening the registration page: %s\n", s.env.Err.Notice(start))
		} else {
			fmt.Fprintf(s.env.Stderr, "Required user action: go to the registration page: %s\n", s.env.Err.Notice(start))
		}

		fmt.Fprintf(s.env.Stderr, "Required user action: register the GitHub App %s on GitHub there.\n", s.env.Err.Bold(reg.name))

		if s.browse {
			s.openBrowser(start)
		}
	}

	got, err := flow.Wait(ctx)
	if errors.Is(err, setup.ErrNoCredentials) {
		s.keepRateLimit(err)
		// GitHub may have registered it, so the report lists the
		// registration as partly done.
		s.changes++

		return nil, nil, fmt.Errorf("%w; delete it on %s if it is there, then run this again", err, s.appsURL(reg))
	}

	if err != nil {
		return nil, nil, fmt.Errorf("nothing was registered: %w", err)
	}

	key, err := ghapp.ParseKey([]byte(got.PEM), "")
	if err != nil {
		// GitHub registered it, but without a key checkmuxer can use.
		s.changes++

		return nil, nil, fmt.Errorf("the key GitHub gave for %s: %w; delete the app on %s, then run this again", got.Slug, err, s.appsURL(reg))
	}

	ownerType := ghapp.OwnerUser
	if reg.isOrg {
		ownerType = ghapp.OwnerOrganization
	}

	app := &ghapp.App{
		ServerURL: s.server, Owner: reg.owner, OwnerType: ownerType,
		ID: got.ID, Slug: got.Slug, ClientID: got.ClientID, KeyStore: reg.store, Keys: []*ghapp.KeyEntry{},
	}

	s.sayf("Registered the GitHub App %s, id %d, client id %s, with the key %s.", s.bold(app.Slug), app.ID, s.bold(app.ClientID), s.bold(key.Fingerprint))

	return app, key, nil
}

// registrationSteps are the steps create and setup take to register an
// app, for the report when they stop; storeKey marks the last two done.
var registrationSteps = []string{"register the app", "store its key", "record the app"}

// storeKey puts the new app's key in its store and records the app. When
// storing fails, or an interrupt comes with store org, the key goes to the
// default file path rather than being lost, the app is recorded with store
// file, and it stops.
func (s *appSession) storeKey(reg *registration, app *ghapp.App, key *ghapp.Key, rec *appRecord) error {
	err := s.putInStore(reg, app, key)

	// With store none there is nothing to store, and with store file or
	// keyring the key is where it was to go: the app is recorded, and an
	// interrupt, unless it stopped a wait for the keyring, stops setup's install, which with store none writes the key to
	// a file.
	if err == nil && s.ctx.Err() != nil && reg.store == ghapp.StoreOrg {
		err = s.ctx.Err()
	}

	if err != nil && reg.store != ghapp.StoreNone {
		s.fallBack("write its key to a file instead", "record the app with key store file")

		path, ferr := s.writeFallbackKey(app.Owner, key)
		if ferr != nil {
			return fmt.Errorf("storing the key failed (%w), and so did writing it to a file (%w); generate a new key on %s",
				err, ferr, s.appSettingsURL(app, "key_pairs"))
		}

		app.KeyStore, app.KeyFile, app.Unfinished = ghapp.StoreFile, ghapp.KeyPath(path), reg.store
		app.EnsureKey(key.Fingerprint).Stored = true
		s.markDone()

		rec.Record.Apps = append(rec.Record.Apps, app)

		if serr := s.saveRecordOfChanges(rec); serr != nil {
			return errors.Join(err, serr)
		}

		s.markDone()

		fmt.Fprintf(s.env.Stderr, "Finish putting the key in key store %s with:\n\n  %s\n\n", reg.store, s.finishCmd(app, reg.keyFile, reg.repo))

		return fmt.Errorf("storing the key in key store %s failed, so it is in %s and the app is recorded with key store file: %w", reg.store, path, err)
	}

	if err != nil {
		return err
	}

	s.stepDone()

	rec.Record.Apps = append(rec.Record.Apps, app)
	if err := s.saveRecord(rec); err != nil {
		return err
	}

	s.stepDone()

	s.sayf("Recorded the app in %s.", rec.Path)

	return nil
}

func (s *appSession) putInStore(reg *registration, app *ghapp.App, key *ghapp.Key) error {
	switch reg.store {
	case ghapp.StoreOrg:
		// Read again, since the browser flow gives another command time to
		// set the organization's credentials.
		delete(s.varCache, strings.ToLower(reg.owner))

		vars, _, err := s.orgStoreFree(reg)
		if err != nil {
			return err
		}

		if err := s.setOrgSecret(reg.owner, key, visibilitySelected); err != nil {
			return err
		}

		// Recorded at once, so a create run again after a failure from
		// here on knows the secret is the app's.
		app.AddHolder(key.Fingerprint, reg.owner)

		if err := s.setOrgVars(reg.owner, app, key, visibilitySelected, vars); err != nil {
			return err
		}

		s.sayf("Put the key %s in %s's secret, with its variables, visible to no repository yet.", key.Fingerprint, reg.owner)
	case ghapp.StoreFile:
		if err := s.writeKeyFile("write the key "+key.Fingerprint+" to "+reg.keyFile+", mode 0600", reg.keyFile, key.PEM); err != nil {
			return err
		}

		app.KeyFile = ghapp.KeyPath(reg.keyFile)
		app.EnsureKey(key.Fingerprint).Stored = true
	case ghapp.StoreKeyring:
		account := ghapp.KeyringAccount(s.host, app.Owner)
		if err := s.keyringPut("put the key "+key.Fingerprint+" in the system keyring as "+ghapp.KeyringService+" "+account, account, key, ""); err != nil {
			if _, ok := errors.AsType[*ghapp.SlotTakenError](err); ok {
				return keyringSlotError(err)
			}

			return err
		}

		app.EnsureKey(key.Fingerprint).Stored = true
	}

	return nil
}

// keyringSlotError is err, from checking that the keyring can take a new
// app's key, with what to do about it.
func keyringSlotError(err error) error {
	if errors.Is(err, errSecondInterrupt) {
		return err
	}

	if _, ok := errors.AsType[*ghapp.SlotTakenError](err); ok {
		return fmt.Errorf("%w, which a new app's key would write over, and which may be the only copy of an app's key the App record has lost: "+
			"recover it, or remove it from the keyring yourself, or pick another key store with --key-store", err)
	}

	return fmt.Errorf("%w; pick another key store with --key-store", err)
}

// appsURL is the page that lists the apps reg's owner has registered.
func (s *appSession) appsURL(reg *registration) string {
	if reg.isOrg {
		return s.server + "/organizations/" + url.PathEscape(reg.owner) + "/settings/apps"
	}

	return s.server + "/settings/apps"
}

// keepOrgHolder records, on the app still unfinished, that the organization
// holds its key, when putting it there set the organization's secret before
// failing, so that running it again knows the secret is the app's; even
// after a rate limit, since a change made it so. It returns err, with a
// failure to save.
func (s *appSession) keepOrgHolder(reg *registration, rec *appRecord, app, finished *ghapp.App, key *ghapp.Key, err error) error {
	k := finished.Key(key.Fingerprint)
	if reg.store != ghapp.StoreOrg || k == nil || !slices.ContainsFunc(k.Holders, func(h string) bool { return equalOwner(h, reg.owner) }) {
		return err
	}

	// The store being finished is the one this attempt was putting the key
	// in, so running it again finds the organization's credentials its own.
	app.AddHolder(key.Fingerprint, reg.owner)
	app.Unfinished = reg.store

	if serr := s.saveRecordOfChanges(rec); serr != nil {
		return errors.Join(err, serr)
	}

	return err
}

// finishedStore is what finishStore returns: the app, its key, and the error
// of deleting the key file it left, when that failed.
type finishedStore struct {
	app      *ghapp.App
	key      *ghapp.Key
	leftover error
}

// finishStore finishes what an earlier create or setup left unfinished: it
// puts the key that it left in a file in the key store, records the app with
// that store, and deletes the file. It returns the app and its key, for
// setup to install with, and apart from them the error of deleting the file
// when that failed, which leaves the app finished; without --apply, it only
// says what it would do.
func (s *appSession) finishStore(reg *registration, rec *appRecord) (finishedStore, error) {
	app := reg.unfinished
	path := string(app.KeyFile)

	// Reading a FIFO, say, could wait for ever, holding the App record's lock.
	if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() {
		return finishedStore{}, fmt.Errorf("the key create left in %s, for the app %s, is not a regular file", path, app.Slug)
	}

	key, err := ghapp.ReadKeyFile(path)
	if err != nil {
		return finishedStore{}, fmt.Errorf("can't read the key create left in %s, for the app %s: %w", path, app.Slug, err)
	}

	if stored := app.StoredKey(); stored == nil || stored.Fingerprint != key.Fingerprint {
		return finishedStore{}, fmt.Errorf("%s holds the key %s, which the App record doesn't name as the app %s's", path, key.Fingerprint, app.Slug)
	}

	verb := "Finishing"
	if !s.apply {
		verb = "Would finish"
	} else if err := s.recordWritable(rec); err != nil {
		return finishedStore{}, err
	}

	s.sayf("%s creating the GitHub App %s for %s on %s: it is registered, and its key %s is in %s, for key store %s.",
		verb, s.bold(app.Slug), reg.ownerDesc(), s.host, s.bold(key.Fingerprint), path, s.bold(reg.store))

	// The file stays only when it is the key file store file is to use.
	removes := reg.store != ghapp.StoreFile || !ghapp.KeyPath(path).SameFile(ghapp.KeyPath(reg.keyFile))

	steps := []string{"store its key in key store " + reg.store, "record the app with key store " + reg.store}
	if removes {
		steps = append(steps, "delete the key file "+path)
	}

	s.plan(steps...)

	// The app's keys are kept, copied, since install and uninstall may have
	// added to them meanwhile; the moved key is in the store once it is put
	// there.
	finished := *app
	finished.Keys = make([]*ghapp.KeyEntry, 0, len(app.Keys))
	finished.KeyStore, finished.KeyFile, finished.Unfinished = reg.store, "", ""

	for _, k := range app.Keys {
		c := *k
		c.Holders = slices.Clone(k.Holders)
		c.Stored = false
		finished.Keys = append(finished.Keys, &c)
	}

	switch {
	case reg.held && reg.store == ghapp.StoreOrg:
		// Left as they are, with the repositories they are visible to.
		finished.AddHolder(key.Fingerprint, reg.owner)
	case reg.held:
		finished.KeyFile = ghapp.KeyPath(reg.keyFile)
		finished.EnsureKey(key.Fingerprint).Stored = true
	default:
		if err := s.putInStore(reg, &finished, key); err != nil {
			return finishedStore{}, fmt.Errorf("putting the key in key store %s failed, so it is still in %s; run this again to finish: %w",
				reg.store, path, s.keepOrgHolder(reg, rec, app, &finished, key, err))
		}
	}

	s.stepDone()
	s.changeRecord("record the app with key store "+reg.store, func() { *app = finished })

	if err := s.saveRecord(rec); err != nil {
		return finishedStore{}, err
	}

	s.stepDone()

	var leftover error

	if removes {
		if err := s.removeFile("delete the key file "+path+", now that key store "+reg.store+" holds the key", path); err != nil {
			// Reported as done part way, since setup goes on to install.
			s.fallBack()

			leftover = fmt.Errorf("the app is recorded with key store %s, but deleting %s failed; delete it yourself: %w", reg.store, path, err)
		} else {
			s.stepDone()
		}
	}

	if !s.apply {
		return finishedStore{app, key, leftover}, nil
	}

	s.sayf("Recorded the app in %s.", rec.Path)

	return finishedStore{app, key, leftover}, nil
}
