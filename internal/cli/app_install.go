package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"github.com/alecthomas/kong"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/github"
)

// The key sources, as --key-source names them, and file for --import-key-file.
const (
	sourceAuto   = "auto"
	sourceRepo   = "repo"
	sourceOrg    = "org"
	sourceRecord = "record"
	sourceNew    = "new"
	sourceFile   = "file"
	// sourceMemory is setup's key, which GitHub just made.
	sourceMemory = "memory"
)

// pollInterval is the shortest wait between polls for the installation,
// as B23 says, and between those for a deleted app. It is a var so that the
// checkmuxer the spec tests build can shorten it.
var pollInterval = 5 * time.Second

// GitHubAppInstallCmd is `checkmuxer github app install`.
type GitHubAppInstallCmd struct {
	appFlags    `embed:""`
	targetFlags `embed:""`
	appIDFlags  `embed:""`

	KeySource       string `cmenv:"CHECKMUXER_APP_KEY_SOURCE" exclusive:"keysource" default:"auto" enum:"auto,repo,org,record,new" help:"Where the key comes from: auto, the default, the first of repo, org and record that has one; repo, the repository's own secret; org, the organization's; record, the App record's key store; new, a key generated for this repository alone." placeholder:"auto|repo|org|record|new"`
	importKeyFlag   `embed:"" set:"keyFileHelp=A key to put in the repository's secret, such as one just generated, deleted from disk after."`
	Force           bool `help:"Write over the repository's own secret, or the organization's with --org; with --key-source org, delete the repository's own secret and variables so the organization's apply."`
	Installed       bool `help:"The app is installed on the repository already, so don't wait for it where there is no key to check with."`
	noBrowserFlag   `embed:"" set:"noBrowserHelp=Print the install and settings URLs, without opening a browser."`
	applyFlag       `embed:"" set:"applyHelp=Do it, rather than only saying what it would do."`
	downloadDirFlag `embed:""`
}

// Validate implements kong's validation hook.
func (c *GitHubAppInstallCmd) Validate(kctx *kong.Context) error {
	if c.ImportKeyFile != "" && c.KeySource != sourceAuto {
		return errors.New("--key-source and --import-key-file can't be used together")
	}

	if c.Installed && (c.Org != "" || c.CurrentOrg) {
		for _, p := range kctx.Path {
			if p.Flag != nil && p.Resolved && p.Flag.Name == "org" {
				return errors.New("--installed is for one repository, and CHECKMUXER_APP_ORG names an organization")
			}
		}

		return errors.New("--installed is for one repository")
	}

	return c.validate()
}

// Run implements the command.
func (c *GitHubAppInstallCmd) Run(env *Env) error {
	return runApp(env, c.appFlags, c.Apply, c.NoBrowser, func(s *appSession) error {
		s.downloadDir = c.DownloadDir

		tgt, err := s.resolveTarget(c.targetFlags)
		if err != nil {
			return err
		}

		in := installOpts{source: c.KeySource, keyFile: c.ImportKeyFile, force: c.Force, ids: c.appIDFlags, installed: c.Installed}
		if in.source == "" {
			in.source = sourceAuto
		}

		if tgt.org != "" {
			return s.installOrg(tgt.org, in)
		}

		return s.installRepo(tgt.repo, in)
	})
}

// installOpts are what install is asked to do.
type installOpts struct {
	source  string
	keyFile string
	force   bool
	ids     appIDFlags
	// key is setup's key, held in memory.
	key *ghapp.Key
	// app is setup's app, just registered.
	app *ghapp.App
	rec *appRecord
	// installed is --installed.
	installed bool
	// confirmed, when set, is told the app is installed.
	confirmed *bool
}

// repoPlan is what install decided for one repository.
type repoPlan struct {
	repo   repoInfo
	app    *ghapp.App
	source string
	// key goes in the repository's secret; nil for sources repo and org.
	key *ghapp.Key
	// pollKey signs the poll for the installation, when one is at hand.
	pollKey      *ghapp.Key
	repoVars     map[string]string
	repoSecret   bool
	installed    *ghapp.Installation
	maybeInstall bool
	// checkFailed says the check as the app failed, so there is a key to
	// check with again.
	checkFailed bool
	// notInOrg says the organization's installations don't have the app.
	notInOrg bool
	// deleteKey says key is a file only the secret is to hold.
	deleteKey bool
	// orgSec is the organization's secret, when it was read and is there.
	orgSec *orgSecretInfo
	// selection is how the organization's credentials come to reach the
	// repository, with source org.
	selection orgSelectionPlan
}

// orgSelectionPlan is how a repository comes to see the organization's
// secret and variables: those to add it to the selection of, and the
// variables that name the app to make, selected, first.
type orgSelectionPlan struct {
	secret bool
	vars   map[string]string
	create [][2]string
}

func (s *appSession) installRepo(full string, in installOpts) (err error) {
	// Until the plan is applied, an interrupt leaves full as it was.
	applying := false

	defer func() {
		if !applying {
			err = s.nothingSet(err, full)
		}
	}()

	r, err := s.repo(full)
	if err != nil {
		return err
	}

	rec := in.rec
	if rec == nil {
		rec, err = s.openRecord()
		if err != nil {
			return err
		}
		defer rec.Close()
	}

	p, err := s.planRepoInstall(r, rec, in)
	if err != nil {
		return err
	}

	if p.installed != nil && p.installed.RepositorySelection == visibilityAll {
		s.warnf("the installation is on all of %s's repositories, rather than selected ones; change it on %s", r.ownerName(), s.installationURL(p.app, p.installed.ID))
	}

	// The app may have been found elsewhere than the record just now, so the
	// record is saved even with nothing else to change.
	record := &step{"record " + full + " as a holder", func() error {
		p.recordHolder(full)

		return s.saveRecord(rec)
	}}

	if p.setUpAlready() {
		applying = true

		s.sayf("%s is set up already: it holds the app %s's credentials, with the key %s, and the app is installed on it (installation %d).",
			full, p.app.Slug, orDash(namedKey(p.repoVars)), p.installed.ID)

		return s.applyPlan(changePlan{record: record})
	}

	if !s.apply {
		s.sayf("Would install the app %s on %s:", s.bold(p.app.Slug), s.bold(full))
	}

	plan := changePlan{
		install: &step{"install the app on " + full, func() error {
			spot := installSpot{owner: r.ownerName(), ownerID: r.Owner.ID, repo: full, repoID: r.ID, again: installAgain(in, p.checkFailed)}
			if p.checkFailed {
				spot.why = "it couldn't check the installation as the app"
			}

			if in.installed && p.notInOrg && p.pollKey == nil && p.installed == nil {
				s.warnf("--installed is left aside: %s's installations don't have the app %s", r.ownerName(), p.app.Slug)
			}

			var err error
			if in.installed && p.pollKey == nil && p.installed == nil && !p.notInOrg {
				s.sayf("Taking the app %s to be installed on %s, as --installed says, without checking.", p.app.Slug, full)
			} else {
				err = s.waitForInstall(p.app, p.pollKey, spot, p.installed != nil)
			}

			// A wait for Enter doesn't see the installation.
			if err == nil && in.confirmed != nil && p.pollKey != nil {
				*in.confirmed = true
			}

			if err != nil && p.key != nil && p.deleteKey && s.apply {
				s.warnf("the key %s is still on disk", p.key.Describe())
			}

			return err
		}},
		give: &step{"give " + full + " the app's credentials", func() error {
			return s.giveRepoCreds(rec, p, in)
		}},
		record:  record,
		cleanup: s.keyFileStep(func() (*ghapp.Key, bool) { return p.key, p.deleteKey }),
	}

	if p.source == sourceNew {
		plan.key = &step{"get a new key", func() error { return s.newKeyIfAsked(p, in) }}
		plan.failed = func(err error) error {
			s.finishWithNewKey("install --repo "+full, p.app, p.key, in)

			return err
		}
	}

	applying = true

	if err := s.applyPlan(plan); err != nil {
		return err
	}

	if s.apply {
		s.sayf("Installed the app %s on %s, with the key from source %s%s.", s.bold(p.app.Slug), s.bold(full), p.source, keySuffix(p.key))
	}

	return nil
}

// setUpAlready says there is nothing to install or to give the repository.
func (p *repoPlan) setUpAlready() bool {
	return p.source == sourceRepo && !p.maybeInstall && p.installed != nil && len(missingIdentity(p.app, p.repoVars)) == 0
}

// finishWithNewKey names, after a failure, the command that finishes with
// the key --key-source new got: run again as it was, the command would get
// another, and leave this one on disk and on GitHub.
func (s *appSession) finishWithNewKey(command string, app *ghapp.App, key *ghapp.Key, in installOpts) {
	if !s.apply || key == nil || key.Path == "" {
		return
	}

	args := command + " --import-key-file " + shellWord(string(key.Path))
	if in.force {
		args += " --force"
	}

	// The record may not have the app yet. While the key hasn't told the
	// app's id, both app id variables are left to name it, since --client-id
	// would leave the id uncompared.
	switch {
	case s.env.held["id"] != "" && app.ID == 0:
	case in.ids.AppClientID != "":
		args += " --client-id " + shellWord(in.ids.AppClientID)
	case in.ids.AppID != 0:
		args += " --id " + strconv.FormatInt(int64(in.ids.AppID), 10)
	}

	s.warnf("finish with `%s`, also where the error below says to run this again, which would ask for another key", s.cmd(args+" --apply"))
}

// keyFileStep deletes the key file of key, when only the holders are to
// keep it.
func (s *appSession) keyFileStep(key func() (*ghapp.Key, bool)) *step {
	return &step{"delete the key file", func() error {
		if k, remove := key(); remove {
			return s.deleteKeyFile(k)
		}

		return nil
	}}
}

// recordHolder records full as a holder of the key its secret holds: the
// key given it, or with source repo the one its variable names.
func (p *repoPlan) recordHolder(full string) {
	switch {
	case p.key != nil && p.key.Fingerprint != "":
		p.app.AddHolder(p.key.Fingerprint, full)
	case p.source == sourceRepo && namedKey(p.repoVars) != "":
		p.app.AddHolder(namedKey(p.repoVars), full)
	}
}

func keySuffix(key *ghapp.Key) string {
	if key == nil || key.Fingerprint == "" {
		return ""
	}

	return ", " + key.Fingerprint
}

// planRepoInstall finds the app and picks the key, as B13, B14 and B15
// say, changing nothing.
func (s *appSession) planRepoInstall(r repoInfo, rec *appRecord, in installOpts) (*repoPlan, error) {
	full, owner, isOrg := r.FullName, r.ownerName(), r.ownerIsOrg()
	p := &repoPlan{repo: r, source: in.source}

	var fileKey *ghapp.Key

	if in.keyFile != "" {
		key, err := ghapp.ReadKeyFile(in.keyFile)
		if err != nil {
			return nil, err
		}

		fileKey, p.source = key, sourceFile
	}

	if in.app != nil {
		p.app = in.app
	} else {
		found, err := s.findApp(rec, findOpts{owner: owner, isOrg: isOrg, repo: full, flags: in.ids, key: fileKey, partial: p.source == sourceNew})
		if err != nil {
			return nil, err
		}

		p.app = found.app
	}

	if err := s.wantedApp(p.app); err != nil {
		return nil, err
	}

	vars := s.variables(full)
	switch vars.state {
	case unknown, absent:
		return nil, vars.why
	case present:
	}

	p.repoVars = appOnly(vars.value)

	switch has := s.hasSecret(full); has.state {
	case unknown:
		return nil, has.why
	case present:
		p.repoSecret = true
	case absent:
	}

	var (
		freePrivate bool
		err         error
	)

	if isOrg && r.Visibility != visibilityPublic && (p.source == sourceAuto || p.source == sourceOrg || p.source == sourceRecord) {
		if freePrivate, err = s.orgFree(owner); err != nil {
			return nil, err
		}
	}

	if err := s.pickRepoKey(p, in, fileKey, freePrivate); err != nil {
		return nil, err
	}

	if p.key != nil && p.key.Fingerprint != "" && (p.source == sourceFile) {
		if err := s.verifyInstallKey(p.app, p.key); err != nil {
			return nil, err
		}

		p.deleteKey = p.app.KeyStore != ghapp.StoreFile || !p.key.Path.SameFile(p.app.KeyFile)
	}

	switch {
	case p.key != nil && p.key.Fingerprint != "":
		p.pollKey = p.key
	case in.key != nil:
		p.pollKey = in.key
	case p.app.KeyStore == ghapp.StoreFile || p.app.KeyStore == ghapp.StoreKeyring:
		switch key := s.keyAtHand(p.app, false); key.state {
		case present:
			p.pollKey = key.value
		case absent, unknown:
		}

		if err := s.cantInstall(p.app); err != nil {
			return nil, err
		}
	}

	if err := s.checkInstalled(p, owner, full, isOrg); err != nil {
		return p, err
	}

	// Before anything else can fail, for setup's hint.
	if p.installed != nil && in.confirmed != nil {
		*in.confirmed = true
	}

	if p.source == sourceOrg {
		if err := s.planSelection(p); err != nil {
			return nil, err
		}
	}

	// Without a usable stored one, the new key still to be made is what
	// polls.
	if p.pollKey == nil && p.source == sourceNew {
		p.pollKey = p.key
	}

	return p, nil
}

// pickRepoKey picks the key source, as B14 and B15 say.
func (s *appSession) pickRepoKey(p *repoPlan, in installOpts, fileKey *ghapp.Key, freePrivate bool) error {
	full, owner, isOrg := p.repo.FullName, p.repo.ownerName(), p.repo.ownerIsOrg()
	repoFP := namedKey(p.repoVars)

	orgHas := func() (bool, error) {
		if !isOrg || freePrivate {
			return false, nil
		}

		if err := s.requireAdminOrg("checking " + owner + "'s secret"); err != nil {
			return false, err
		}

		switch sec := s.orgSecret(owner); sec.state {
		case present:
			p.orgSec = &sec.value

			return true, nil
		case absent:
			return false, nil
		case unknown:
			return false, sec.why
		}

		return false, nil
	}

	switch p.source {
	case sourceFile:
		p.key = fileKey
	case sourceMemory:
		p.key = in.key
	case sourceNew:
		p.key = &ghapp.Key{}
		p.deleteKey = true
	case sourceRepo:
		if !p.repoSecret {
			return fmt.Errorf("%s repo: %s has no %s of its own to keep", s.env.option("key-source"), full, secretKey)
		}
	case sourceOrg:
		if !isOrg {
			return fmt.Errorf("%s org is for an organization's repository, and %s is a personal account", s.env.option("key-source"), owner)
		}

		if freePrivate {
			return fmt.Errorf("%s org: %s is on GitHub Free, where the organization's secret doesn't reach %s, which is %s; use --key-source record or new",
				s.env.option("key-source"), owner, full, p.repo.Visibility)
		}

		has, err := orgHas()
		if err != nil {
			return err
		}

		if !has {
			return fmt.Errorf("%s org: %s has no %s", s.env.option("key-source"), owner, secretKey)
		}
	case sourceRecord:
		if err := s.recordSource(p, orgHas); err != nil {
			return err
		}
	case sourceAuto:
		if p.repoSecret && repoFP != "" {
			p.source = sourceRepo

			break
		}

		// A secret with no fingerprint beside it, which the record says
		// holds the stored key, is what a failed install left.
		// The failed install had set the variables that name the app.
		if p.repoSecret && holdsStored(p.app, full) && len(missingIdentity(p.app, p.repoVars)) == 0 {
			p.source = sourceRecord

			return s.recordSource(p, orgHas)
		}

		switch has, err := orgHas(); {
		case err != nil:
			return err
		case has:
			p.source = sourceOrg
		case p.app.KeyStore == ghapp.StoreFile || p.app.KeyStore == ghapp.StoreKeyring:
			p.source = sourceRecord
			if err := s.recordSource(p, orgHas); err != nil {
				return err
			}
		default:
			return fmt.Errorf("no key source has a key for %s: give --key-source new, to generate one for it, or --import-key-file", full)
		}
	}

	// The secret is the one a failed run set, when the record says so.
	ours := repoFP == "" && p.key != nil && holds(p.app, p.key.Fingerprint, full) && len(missingIdentity(p.app, p.repoVars)) == 0

	if p.repoSecret && !in.force && !ours {
		switch {
		case p.source == sourceOrg:
			return fmt.Errorf("%s has its own %s, with the key %s, which would shadow the organization's; give --force to delete it",
				full, secretKey, orDash(repoFP))
		case p.key != nil && (p.key.Fingerprint == "" || p.key.Fingerprint != repoFP):
			return fmt.Errorf("%s has its own %s, with the key %s, which this would write over; give --force to write over it",
				full, secretKey, orDash(repoFP))
		}
	}

	return nil
}

// recordSource takes the key from the App record's key store.
func (s *appSession) recordSource(p *repoPlan, orgHas func() (bool, error)) error {
	switch p.app.KeyStore {
	case ghapp.StoreOrg:
		has, err := orgHas()
		if err != nil {
			return err
		}

		if !has {
			return fmt.Errorf("the App record has key store org, but %s has no %s", p.repo.ownerName(), secretKey)
		}

		p.source = sourceOrg
	case ghapp.StoreFile, ghapp.StoreKeyring:
		key, err := s.storedKey(p.app)
		if err != nil {
			return err
		}

		if err := s.verifyInstallKey(p.app, key); err != nil {
			if s.appGone || errors.Is(err, errKeyUnchecked) {
				return err
			}

			return fmt.Errorf("the stored key, which would go in %s's secret, doesn't work as the app: %w", p.repo.FullName, err)
		}

		p.key = key
	default:
		return fmt.Errorf("the App record keeps no key for %s (key store none): give --key-source new, or --import-key-file", p.app.Slug)
	}

	return nil
}

// verifyKey checks key is the app's, by signing GET /app with it, and fills
// in what the app lacks.
func (s *appSession) verifyKey(app *ghapp.App, key *ghapp.Key) error {
	info, err := s.appAsKey(issuer(app), key, identityOf(app), app.Owner, orDash(app.Slug))
	if err != nil {
		return err
	}

	app.ID, app.Slug, app.ClientID = info.ID, info.Slug, info.ClientID

	return nil
}

// cantInstall says, after keyAtHand, why the app can't be installed: a rate
// limit stopped the command, or GitHub no longer knows the app.
func (s *appSession) cantInstall(app *ghapp.App) error {
	if err := s.limits.Err(); err != nil {
		return err
	}

	// delete only takes an app the record has.
	if s.appGone && app == s.unrecorded {
		create := "create" + s.ownerArg(app.Owner, app.OwnerType == ghapp.OwnerOrganization) + s.keyStoreArg(app.OwnerType == ghapp.OwnerOrganization) + " --apply"

		return fmt.Errorf("the app %s, which isn't in the App record, is deleted on GitHub, so it can't be installed; "+
			"delete the variables and secret that name it, then create a new one with `%s`", app.Slug, s.cmd(create))
	}

	if s.appGone {
		return fmt.Errorf("the app %s is deleted on GitHub, so it can't be installed; drop it from the App record with `%s`",
			app.Slug, s.cmd("delete --owner "+app.Owner+" --remove-credentials --apply"))
	}

	return nil
}

// verifyInstallKey is verifyKey for install, which says what to run when
// the app is deleted.
func (s *appSession) verifyInstallKey(app *ghapp.App, key *ghapp.Key) error {
	err := s.verifyKey(app, key)
	if errors.Is(err, ghapp.ErrAppGone) {
		s.appGone = true

		return s.cantInstall(app)
	}

	return err
}

// checkInstalled finds whether the app is installed on the repository: as
// the app with a key at hand, or from the organization's installations.
func (s *appSession) checkInstalled(p *repoPlan, owner, full string, isOrg bool) error {
	_, name := splitRepo(full)

	if p.pollKey != nil && p.pollKey.Fingerprint != "" && p.app.ClientID != "" {
		inst, _, err := s.installationAsApp(s.ctx, issuer(p.app), p.pollKey, owner, name)
		if err != nil {
			// A key the secret is to hold must be one GitHub accepts; only
			// a key held just to check the installation, or a call that
			// didn't reach GitHub, can give way to the browser.
			if github.Status(err) == http.StatusUnauthorized && p.pollKey == p.key {
				return fmt.Errorf("the key %s, which would go in %s's secret, doesn't work as the app %s: %w", p.key.Fingerprint, full, p.app.Slug, err)
			}

			if cut := s.checkCutShort(); cut != nil {
				return cut
			}

			s.warnf("can't check the installation as the app: %v", err)
			p.pollKey, p.checkFailed = nil, true
		} else {
			p.installed = inst

			return nil
		}
	}

	if isOrg {
		switch inst := s.orgAppInstallation(owner, p.app); inst.state {
		case present:
			if inst.value.RepositorySelection == visibilityAll {
				p.installed = &ghapp.Installation{ID: inst.value.ID, RepositorySelection: inst.value.RepositorySelection}
			}
		case absent:
			p.notInOrg = true
		case unknown:
			s.trace("can't list " + owner + "'s installations: " + inst.why.Error())
		}
	}

	p.maybeInstall = p.installed == nil

	return s.checkCutShort()
}

// checkCutShort is the context's error once it is done, since a check of the
// installation that it cut short says nothing of the installation.
func (s *appSession) checkCutShort() error {
	if err := s.ctx.Err(); err != nil {
		return fmt.Errorf("checking the installation: %w", err)
	}

	return nil
}

// orgAppInstallation is the app's installation in org, from gh's token.
func (s *appSession) orgAppInstallation(org string, app *ghapp.App) reading[orgInstallation] {
	insts := s.orgInstallations(org)
	switch insts.state {
	case unknown, absent:
		return unread[orgInstallation](fmt.Errorf("listing %s's installations: %w", org, insts.why))
	case present:
	}

	for _, in := range insts.value {
		if (app.ID != 0 && in.AppID == app.ID) || (app.Slug != "" && in.AppSlug == app.Slug) {
			return found(in)
		}
	}

	return missing[orgInstallation]()
}

// orgAppInstallationIfKnown is orgAppInstallation where a listing that
// fails only means it isn't known to be installed.
func (s *appSession) orgAppInstallationIfKnown(org string, app *ghapp.App) *orgInstallation {
	switch inst := s.orgAppInstallation(org, app); inst.state {
	case present:
		return &inst.value
	case unknown:
		s.trace("can't list " + org + "'s installations: " + inst.why.Error())
	case absent:
	}

	return nil
}

// newKeyIfAsked gets the key for --key-source new from the browser, as B16
// says.
func (s *appSession) newKeyIfAsked(p *repoPlan, _ installOpts) error {
	if p.source != sourceNew {
		return nil
	}

	key, err := s.generateKey(p.app)
	if err != nil {
		return s.nothingSet(err, p.repo.FullName)
	}

	if !s.apply {
		return nil
	}

	if err := s.verifyKey(p.app, key); err != nil {
		// One GitHub didn't get to check may still be the app's.
		if errors.Is(err, errKeyUnchecked) {
			p.key = key
		}

		return s.nothingSet(err, p.repo.FullName)
	}

	// An app known by its client id alone gets its id from the key.
	if err := s.wantedApp(p.app); err != nil {
		return deleteGenerated(err, key, p.app)
	}

	p.key, p.pollKey = key, key

	if p.installed == nil {
		_, name := splitRepo(p.repo.FullName)

		if inst, _, err := s.installationAsApp(s.ctx, issuer(p.app), key, p.repo.ownerName(), name); err == nil {
			p.installed = inst
		}

		if err := s.checkCutShort(); err != nil {
			return s.nothingSet(err, p.repo.FullName)
		}
	}

	return nil
}

// wantedApp stops install when both app id variables are set and they name
// different apps: the client id finds the app, and the id is only compared.
func (s *appSession) wantedApp(app *ghapp.App) error {
	want := s.env.held["id"]
	// The resolver has checked the value's form.
	id, err := strconv.ParseInt(want, 10, 64)
	if want == "" || app.ID == 0 || err == nil && id == app.ID {
		return nil
	}

	return fmt.Errorf("%s names the app %s, whose id is %d, not CHECKMUXER_APP_ID's %s; unset the one that is wrong",
		s.env.option("client-id"), cmp.Or(app.Slug, app.ClientID), app.ID, want)
}

// deleteGenerated adds to err, which refuses the app, that the key just
// generated for it is to be deleted.
func deleteGenerated(err error, key *ghapp.Key, app *ghapp.App) error {
	return fmt.Errorf("%w; delete the key %s just generated for %s, both on GitHub and in %s", err, key.Fingerprint, app.Slug, key.Path)
}

// generateKey sends the operator to the app's private keys to generate a
// key, and waits for its download, as B16 says. Without --apply it says it
// would.
func (s *appSession) generateKey(app *ghapp.App) (*ghapp.Key, error) {
	page := s.appSettingsURL(app, "key_pairs")
	if app.Slug == "" {
		page = s.server + "/settings/apps"
		if app.OwnerType == ghapp.OwnerOrganization {
			page = s.server + "/organizations/" + url.PathEscape(app.Owner) + "/settings/apps"
		}
	}

	dir := s.downloadDir
	if dir == "" {
		var err error
		if dir, err = ghapp.DownloadDir(s.env.Lookup); err != nil {
			return nil, fmt.Errorf("no directory to wait for the key in: %w; give --download-dir", err)
		}
	}
	action, dryAction := "click \"Generate a private key\" there", "generate a private key there"
	if app.Slug == "" {
		name := "with the App ID " + strconv.FormatInt(app.ID, 10)
		if app.ClientID != "" {
			name = "with the client ID " + app.ClientID
		}
		action = "pick the app " + name + " there, and generate a private key on its page"
		// openPage follows this with the link, which is the list's, not the app's.
		dryAction = "generate a private key for the app " + name + ", picked there"
	}

	if !s.apply {
		s.openPage("the app's private keys", dryAction, page)
		s.sayf("  would wait for the key's download in %s, and move it to %s", dir, s.keysDir())

		return &ghapp.Key{}, nil
	}

	waiting, err := ghapp.KeyWait{Dir: dir, Prefix: app.Slug, Typed: s.stdinTerminal(), Into: s.keysDir()}.Begin()
	if err != nil {
		return nil, err
	}

	s.openPage("the app's private keys", action, page)
	s.sayf("Waiting for the key's download in %s, up to an hour%s.", dir, typedHint(s.stdinTerminal() != nil))

	ctx, cancel := context.WithTimeout(s.ctx, browserWait)
	defer cancel()

	key, err := waiting.Wait(ctx)
	if err != nil {
		return nil, err
	}

	s.sayf("Got the key %s, moved to %s.", s.bold(key.Fingerprint), key.Path)

	return key, nil
}

func typedHint(terminal bool) string {
	if terminal {
		return ", or type its path and Enter"
	}

	return ""
}

// nothingSet is err, from a step that install takes before it sets anything on
// target, saying so when an interrupt or the wait's timeout ended it.
func (s *appSession) nothingSet(err error, target string) error {
	if err == nil || s.limits.Err() != nil || s.ctx.Err() == nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}

	// As in nothingRegistered, before runApp would put the error of a wait a
	// second interrupt ended in place of this one.
	return fmt.Errorf("%w; nothing was set on %s", s.withGivenUp(err), target)
}

// installSpot is where an app is to be installed: one repository, or with
// repo empty the owner as a whole. The ids, when known, pick it on the
// install page.
type installSpot struct {
	owner   string
	ownerID int64
	repo    string
	repoID  int64
	// again says what to do once the app is installed, where this command
	// can't tell that it is.
	again string
	// why says why it can't tell, when not for want of a key.
	why string
}

// installAgain is installSpot's again for one repository. setup refuses to
// run again once its app is recorded, so it points at its install command.
func installAgain(in installOpts, checkFailed bool) string {
	switch {
	// The command may not have been printed, and with store org it has no
	// key to check with.
	case in.app != nil && in.source == sourceOrg:
		return "finish with `install --installed`"
	case in.app != nil:
		return "finish with `install`"
	case in.installed, checkFailed:
		return "run this again"
	}

	return "run this again with --installed, or from a terminal, where it can wait for Enter"
}

// waitForInstall opens the install page and waits until the app is
// installed on the repository, or with repo empty on the organization owner,
// as B3 says. installed skips it.
func (s *appSession) waitForInstall(app *ghapp.App, key *ghapp.Key, at installSpot, installed bool) error {
	owner, repo := at.owner, at.repo
	page := s.installURL(app, at.ownerID, at.repoID)

	if installed {
		on := repo
		if on == "" {
			on = owner
		}

		s.sayf("The app %s is installed on %s already.", app.Slug, on)

		return nil
	}

	choice := "\"All repositories\""
	on := owner + " as a whole"

	if repo != "" {
		choice = "\"Only select repositories\" and " + repo
		on = repo
	}

	what := on + ", picking " + choice
	if at.ownerID != 0 {
		what = on + ", with " + choice + " picked"
	}

	if !s.apply {
		s.openPage("the app's install page", "install it there, on "+what, page)

		if key == nil {
			s.sayf("  would wait for Enter once it is installed")
		} else {
			s.sayf("  would wait until it is installed, checking as the app")
		}

		return nil
	}

	if key == nil && s.stdinTerminal() == nil {
		again := at.again
		if again == "" {
			again = "run this again, or run it from a terminal, where it can wait for Enter"
		}

		why := at.why
		if why == "" {
			why = "with no key at hand, it can't check the installation itself"
		}

		return fmt.Errorf("install the app on %s at %s, then %s: %s", what, page, again, why)
	}

	s.openPage("the app's install page", "install the app "+s.bold(app.Slug)+" there, on "+what, page)

	if key == nil {
		if err := s.waitEnter("Waiting for the installation."); err != nil {
			return s.nothingSet(fmt.Errorf("waiting for the installation: %w", err), cmp.Or(repo, owner))
		}

		return nil
	}

	inst, err := s.pollInstallation(app, key, owner, repo)
	if err != nil {
		return err
	}

	s.sayf("The app is installed: installation %d, %s repositories.", inst.ID, inst.RepositorySelection)

	switch {
	case repo != "" && inst.RepositorySelection == visibilityAll:
		s.warnf("the installation is on all of %s's repositories, rather than selected ones; change it on %s", owner, s.installationURL(app, inst.ID))
	case repo == "" && inst.RepositorySelection != visibilityAll:
		s.warnf("the installation is on selected repositories only, so only those can get tokens; change it on %s", s.installationURL(app, inst.ID))
	}

	return nil
}

// pollInstallation polls as the app until it is installed, no more often
// than every five seconds or the x-poll-interval GitHub gives, up to an
// hour.
func (s *appSession) pollInstallation(app *ghapp.App, key *ghapp.Key, owner, repo string) (*ghapp.Installation, error) {
	ctx, cancel := context.WithTimeout(s.ctx, cmp.Or(s.installWait, browserWait))
	defer cancel()

	_, name := "", ""
	if repo != "" {
		_, name = splitRepo(repo)
	}

	// setup may have set the organization's secret already, so only of the
	// target is it true that nothing was set.
	unset := "nothing was set on " + cmp.Or(repo, owner)

	for {
		inst, resp, err := s.installationAsApp(ctx, issuer(app), key, owner, name)
		if err != nil {
			// An interrupt or the hour's end fails the call in flight. A rate
			// limit cancels ctx too.
			if ctx.Err() != nil && s.limits.Err() == nil {
				return nil, fmt.Errorf("waiting for the installation: %w; %s", err, unset)
			}

			return nil, fmt.Errorf("waiting for the installation: %w", err)
		}

		if inst != nil {
			return inst, nil
		}

		wait := pollInterval
		if resp == nil {
			return nil, errors.New("waiting for the installation: GitHub gave no answer")
		}

		if secs, err := strconv.Atoi(resp.Header.Get("X-Poll-Interval")); err == nil && time.Duration(secs)*time.Second > wait {
			wait = time.Duration(secs) * time.Second
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for the installation: %w; %s", ctx.Err(), unset)
		case <-time.After(wait):
		}
	}
}

// giveRepoCreds sets the repository's variables and secret, or makes the
// organization's visible to it.
func (s *appSession) giveRepoCreds(rec *appRecord, p *repoPlan, in installOpts) error {
	full := p.repo.FullName
	owner := p.repo.ownerName()

	switch p.source {
	case sourceRepo:
		for _, kv := range missingIdentity(p.app, p.repoVars) {
			if err := s.apiChange(setRepoVariable(full, kv[0], kv[1])); err != nil {
				return err
			}
		}

		s.sayf("Keeping %s's own secret, with the key %s.", full, orDash(namedKey(p.repoVars)))

		return nil
	case sourceOrg:
		// The repository's own credentials go only once the organization's
		// reach it, so a refusal keeps the key it has.
		// Read again: the organization's may have changed while waiting for
		// the install.
		switch sec := s.orgSecret(owner); sec.state {
		case unknown:
			return sec.why
		case present:
			p.orgSec = &sec.value
		case absent:
			return fmt.Errorf("%s's %s was deleted while waiting for the install; run this again", owner, secretKey)
		}

		if err := s.planSelection(p); err != nil {
			return err
		}

		if err := s.selectRepoInOrg(owner, p.repo, p.selection); err != nil {
			return err
		}

		// Its own variables win over the organization's, so they go too,
		// and without a secret of its own they name no key it holds.
		if (p.repoSecret && in.force) || (!p.repoSecret && len(p.repoVars) > 0) {
			return s.deleteRepoCreds(full, p.repoVars, p.repoSecret)
		}

		return nil
	}

	held, err := s.setRepoCreds(full, p.app, p.key, namedKey(p.repoVars))
	if err != nil && held {
		return s.recordHeld(rec, p.app, p.key.Fingerprint, full, err)
	}

	return s.recordUnnamed(rec, p.app, p.repoSecret, err)
}

// planSelection works out how the repository comes to see the
// organization's secret and variables, leaving alone those visible to all or
// private repositories already, and refuses those that can't reach it.
func (s *appSession) planSelection(p *repoPlan) error {
	org := p.repo.ownerName()

	vis, err := s.orgVarVisibility(org)
	if err != nil {
		return err
	}

	sees := func(v string) bool {
		return v == visibilityAll || (v == visibilityPrivate && p.repo.Visibility != visibilityPublic)
	}

	secret := p.orgSec != nil && !sees(p.orgSec.Visibility)
	if p.orgSec != nil && p.orgSec.Visibility == visibilityPrivate && p.repo.Visibility == visibilityPublic {
		return fmt.Errorf("%s's secret is visible to private repositories, which leaves out %s, a public one; "+
			"make it visible to all or selected repositories, or use --key-source record or new", org, p.repo.FullName)
	}

	vars := map[string]string{}

	for name, v := range vis {
		if sees(v) {
			continue
		}

		// Only a selected variable takes a list of repositories.
		if v != visibilitySelected {
			return fmt.Errorf("%s's variable %s is visible to %s repositories, which leaves out %s; make it visible to all or selected repositories",
				org, name, v, p.repo.FullName)
		}

		vars[name] = v
	}

	// Workflows need every variable that names the app.
	create := missingIdentity(p.app, vis)
	for _, kv := range create {
		vars[kv[0]] = visibilitySelected
	}

	p.selection = orgSelectionPlan{secret: secret, vars: vars, create: create}

	return nil
}

// selectRepoInOrg makes the organization's secret and variables visible to
// the repository, as sel works out.
func (s *appSession) selectRepoInOrg(org string, r repoInfo, sel orgSelectionPlan) error {
	for _, kv := range sel.create {
		if err := s.setOrgVariable(org, kv[0], kv[1], visibilitySelected, false); err != nil {
			return err
		}
	}

	if !sel.secret && len(sel.vars) == 0 {
		s.sayf("%s's secret and variables are visible to %s already.", org, r.FullName)

		return nil
	}

	return s.orgSelection(org, true, r.ID, sel.vars, sel.secret)
}

// installOrg installs the app on the organization as a whole, as B20 says.
func (s *appSession) installOrg(org string, in installOpts) (err error) {
	// Until the plan is applied, an interrupt leaves org as it was.
	applying := false

	defer func() {
		if !applying {
			err = s.nothingSet(err, org)
		}
	}()

	orgID, err := s.requireOrg(org)
	if err != nil {
		return err
	}

	if err := s.requireAdminOrg(s.env.option("org")); err != nil {
		return err
	}

	if in.source == sourceRepo {
		return fmt.Errorf("%s repo is for one repository; with %s there is no repository's secret to keep", s.env.option("key-source"), s.env.option("org"))
	}

	rec, err := s.openRecord()
	if err != nil {
		return err
	}
	defer rec.Close()

	var key *ghapp.Key

	if in.keyFile != "" {
		if key, err = ghapp.ReadKeyFile(in.keyFile); err != nil {
			return err
		}

		in.source = sourceFile
	}

	found, err := s.findApp(rec, findOpts{owner: org, isOrg: true, flags: in.ids, key: key, partial: in.source == sourceNew})
	if err != nil {
		return err
	}

	app := found.app
	if err := s.wantedApp(app); err != nil {
		return err
	}

	vars := s.variables(org)
	switch vars.state {
	case unknown, absent:
		return s.orgCallError(vars.why, "reading "+org+"'s variables")
	case present:
	}

	var sec *orgSecretInfo

	switch read := s.orgSecret(org); read.state {
	case unknown:
		return read.why
	case present:
		sec = &read.value
	case absent:
	}

	orgVars := vars.value
	orgFP := namedKey(orgVars)

	switch in.source {
	case sourceAuto:
		switch {
		// A secret with no fingerprint beside it, which the record says
		// holds the stored key, is what a failed install left.
		case sec != nil && (orgFP != "" || len(heldKeys(app, org, "")) == 0):
			in.source = sourceOrg
		case sec != nil && !holdsStored(app, org):
			give := "give --import-key-file with it"
			if app.KeyStore == ghapp.StoreOrg {
				give = "give --key-source org to keep the secret as it is, which leaves " + varFingerprint + " unset, or --import-key-file with that key"
			}

			return fmt.Errorf("%s has no %s, and the App record says its secret holds the key %s, which isn't the stored one: %s",
				org, varFingerprint, joinNames(heldKeys(app, org, "")), give)
		case app.KeyStore == ghapp.StoreFile || app.KeyStore == ghapp.StoreKeyring:
			in.source = sourceRecord
		default:
			return fmt.Errorf("no key source has a key for %s: give --key-source new, or --import-key-file", org)
		}
	case sourceOrg:
		if sec == nil {
			return fmt.Errorf("%s org: %s has no %s", s.env.option("key-source"), org, secretKey)
		}
	}

	deleteKey := false

	switch in.source {
	case sourceRecord:
		if app.KeyStore == ghapp.StoreOrg && sec != nil {
			in.source = sourceOrg

			break
		}

		if app.KeyStore != ghapp.StoreFile && app.KeyStore != ghapp.StoreKeyring {
			return fmt.Errorf("the App record keeps no key for %s (key store %s): give --key-source new, or --import-key-file", app.Slug, app.KeyStore)
		}

		if key, err = s.acceptedStoredKey(app); err != nil {
			return err
		}
	case sourceFile:
		if err := s.verifyInstallKey(app, key); err != nil {
			return err
		}

		deleteKey = app.KeyStore != ghapp.StoreFile || !key.Path.SameFile(app.KeyFile)
	case sourceNew:
		key, deleteKey = &ghapp.Key{}, true
	}

	// The secret is the one a failed run set, when the record says so.
	ours := orgFP == "" && key != nil && holds(app, key.Fingerprint, org)

	if sec != nil && in.source != sourceOrg && !in.force && !ours && (key.Fingerprint == "" || key.Fingerprint != orgFP) {
		return fmt.Errorf("%s has the app's secret already, with the key %s, which this would write over; give --force to write over it", org, orDash(orgFP))
	}

	// Only a selected secret takes a list of repositories, and one with
	// another visibility can't be widened without its value.
	if in.source == sourceOrg && sec != nil && sec.Visibility != visibilityAll && sec.Visibility != visibilitySelected {
		return fmt.Errorf("%s's secret is visible to %s repositories, and can't be made visible to all of them without its key: give --import-key-file or --key-source new",
			org, sec.Visibility)
	}

	free, err := s.orgFree(org)
	if err != nil {
		return err
	}

	if free {
		s.warnFreeOrg(org)
	}

	pollKey := key
	// A new key isn't made yet, so the stored one checks the installation.
	if (pollKey == nil || pollKey.Fingerprint == "") && (app.KeyStore == ghapp.StoreFile || app.KeyStore == ghapp.StoreKeyring) {
		stored := s.keyAtHand(app, false)
		if err := s.cantInstall(app); err != nil {
			return err
		}

		// Without one, a new key still to be made is what polls.
		switch stored.state {
		case present:
			pollKey = stored.value
		case absent, unknown:
		}
	}

	var (
		installed bool
		instID    int64
		selection string
	)

	if pollKey != nil && pollKey.Fingerprint != "" {
		if inst, _, err := s.installationAsApp(s.ctx, issuer(app), pollKey, org, ""); err == nil && inst != nil {
			installed, instID, selection = true, inst.ID, inst.RepositorySelection
		}
	} else {
		if inst := s.orgAppInstallationIfKnown(org, app); inst != nil {
			installed, instID, selection = true, inst.ID, inst.RepositorySelection
		}
	}

	if err := s.checkCutShort(); err != nil {
		return err
	}

	if installed && selection != visibilityAll {
		s.warnf("the installation is on selected repositories only, so only those can get tokens; change it to all repositories on %s", s.installationURL(app, instID))
	}

	if !s.apply {
		s.sayf("Would install the app %s on %s as a whole:", s.bold(app.Slug), s.bold(org))
	}

	plan := changePlan{
		install: &step{"install the app on " + org, func() error {
			return s.waitForInstall(app, pollKey, installSpot{owner: org, ownerID: orgID}, installed)
		}},
		give: &step{"give " + org + " the app's credentials", func() error {
			if in.source == sourceOrg {
				return s.widenOrgCreds(org, app, orgVars)
			}

			held, err := s.giveOrgKey(org, app, key, orgVars)
			if err == nil {
				return nil
			}

			if !held {
				return s.recordUnnamed(rec, app, sec != nil, err)
			}

			err = fmt.Errorf("%s's secret holds the key %s, but setting its variables failed; run this again: %w", org, key.Fingerprint, err)

			return s.recordHeld(rec, app, key.Fingerprint, org, err)
		}},
		record: &step{"record " + org + " as a holder", func() error {
			switch {
			case key != nil && key.Fingerprint != "":
				app.AddHolder(key.Fingerprint, org)
			case in.source == sourceOrg && orgFP != "":
				app.AddHolder(orgFP, org)
			}

			return s.saveRecord(rec)
		}},
		cleanup: s.keyFileStep(func() (*ghapp.Key, bool) { return key, deleteKey }),
	}

	if in.source == sourceNew {
		plan.key = &step{"get a new key", func() error {
			if key, err = s.generateKey(app); err != nil {
				return s.nothingSet(err, org)
			}

			if !s.apply {
				return nil
			}

			pollKey = key

			err = s.verifyKey(app, key)
			if err != nil {
				if !errors.Is(err, errKeyUnchecked) {
					// Refused, so not one to finish with.
					key = nil
				}

				return s.nothingSet(err, org)
			}

			if err := s.wantedApp(app); err != nil {
				// Another app's than the one asked for, so not one to
				// finish with.
				generated := key
				key = nil

				return deleteGenerated(err, generated, app)
			}

			return nil
		}}
		plan.failed = func(err error) error {
			s.finishWithNewKey("install --org "+org, app, key, in)

			return err
		}
	}

	applying = true

	if err := s.applyPlan(plan); err != nil {
		return err
	}

	if s.apply {
		s.sayf("Installed the app %s on %s as a whole. Repositories with their own %s keep it, since it wins over the organization's.",
			s.bold(app.Slug), s.bold(org), secretKey)
	}

	return nil
}

// giveOrgKey sets the organization's secret to key, and its variables,
// visible to all its repositories, and says whether the secret got the key.
// A fingerprint variable there that names
// another key goes first, so it never names a key the secret doesn't hold.
func (s *appSession) giveOrgKey(org string, app *ghapp.App, key *ghapp.Key, orgVars map[string]string) (bool, error) {
	existing := maps.Clone(orgVars)

	was := namedKey(existing)
	stale := was != "" && was != key.Fingerprint

	if stale {
		if err := s.apiChange(deleteVariable(org, varFingerprint)); err != nil {
			return false, s.orgCallError(err, "deleting "+org+"'s variables")
		}

		delete(existing, varFingerprint)
	}

	if err := s.setOrgSecret(org, key, visibilityAll); err != nil {
		if stale {
			err = &unnamedKeyError{holder: org, was: was, err: err}
		}

		return false, err
	}

	return true, s.setOrgVars(org, app, key, visibilityAll, existing)
}

// warnFreeOrg warns that a Free organization's credentials don't reach its
// private and internal repositories, naming them.
func (s *appSession) warnFreeOrg(org string) {
	repos, err := s.ownerRepos(org, true)
	if err != nil {
		s.warnf("%s is on GitHub Free, where its secrets and variables reach its public repositories only", org)

		return
	}

	var private []string

	for _, r := range repos {
		if r.Visibility != visibilityPublic {
			private = append(private, r.FullName)
		}
	}

	slices.Sort(private)

	if len(private) == 0 {
		return
	}

	s.warnf("%s is on GitHub Free, where its secrets and variables reach its public repositories only; these won't get them: %s",
		org, strings.Join(private, ", "))
}
