package cli

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// appSource is what one place says about the app.
type appSource struct {
	from     string
	id       int64
	slug     string
	clientID string
}

func (a appSource) String() string {
	var parts []string
	if a.id != 0 {
		parts = append(parts, "id "+strconv.FormatInt(a.id, 10))
	}

	if a.slug != "" {
		parts = append(parts, "slug "+a.slug)
	}

	if a.clientID != "" {
		parts = append(parts, "client id "+a.clientID)
	}

	return a.from + ": " + strings.Join(parts, ", ")
}

func (a appSource) empty() bool { return a.id == 0 && a.slug == "" && a.clientID == "" }

// appFlagsGiven are --app-client-id and --app-id.
type appIDFlags struct {
	AppClientID string `help:"The app's client id, for an app this computer has no record of; the slug and id are looked up as the app, with the key from --key-file or --key-source new." name:"app-client-id" placeholder:"ID" xor:"appid"`
	AppID       int64  `help:"The app's numeric id, as --app-client-id."                                                                                                                   name:"app-id"        placeholder:"ID" xor:"appid"`
}

func (f appIDFlags) given() bool { return f.AppClientID != "" || f.AppID != 0 }

func (f appIDFlags) issuer() string {
	if f.AppClientID != "" {
		return f.AppClientID
	}

	return strconv.FormatInt(f.AppID, 10)
}

// findOpts say whose app to find, as B13 says.
type findOpts struct {
	owner string
	isOrg bool
	// repo, OWNER/NAME, when the command is for one repository.
	repo  string
	flags appIDFlags
	// key, when one is at hand from --key-file or new, looks the rest up.
	key *ghapp.Key
	// partial returns an app that lacks its slug or id rather than
	// stopping, for --key-source new to look them up.
	partial bool
}

// foundApp is the app and where it came from.
type foundApp struct {
	app *ghapp.App
	// recorded says the App record had it.
	recorded bool
	missing  []string
}

// findApp finds the owner's app from, in order, --app-client-id or --app-id,
// the App record, the organization's and the repository's variables, and the
// organization's installations, and adds it to rec when it came from
// elsewhere.
func (s *appSession) findApp(rec *ghapp.RecordFile, o findOpts) (*foundApp, error) {
	var sources []appSource

	if o.flags.given() {
		src := appSource{from: "--app-client-id", clientID: o.flags.AppClientID, id: o.flags.AppID}
		if o.flags.AppID != 0 {
			src.from = "--app-id"
		}

		if o.key != nil {
			var err error
			if src, err = s.appAsKey(o.flags.issuer(), o.key, o.owner, src.from); err != nil {
				return nil, err
			}
		}

		sources = append(sources, src)
	}

	recorded := rec.Record.Find(s.server, o.owner)
	if recorded != nil {
		sources = append(sources, appSource{from: "the App record", id: recorded.ID, slug: recorded.Slug, clientID: recorded.ClientID})
	}

	if o.isOrg {
		vars, err := s.variables(o.owner)
		if err != nil {
			return nil, orgCallError(err, "reading "+o.owner+"'s variables")
		}

		src, err := varSource(o.owner+"'s variables", vars)
		if err != nil {
			return nil, err
		}

		if !src.empty() {
			sources = append(sources, src)
		}
	}

	if o.repo != "" {
		vars, err := s.variables(o.repo)
		if err != nil {
			return nil, err
		}

		src, err := varSource(o.repo+"'s variables", vars)
		if err != nil {
			return nil, err
		}

		if !src.empty() {
			sources = append(sources, src)
		}
	}

	if len(sources) == 0 && o.isOrg {
		src, err := s.installedApp(o.owner)
		if err != nil {
			return nil, err
		}

		if !src.empty() {
			sources = append(sources, src)
		}
	}

	if len(sources) == 0 {
		return nil, s.noAppError(o.owner, o.isOrg)
	}

	merged, err := mergeSources(sources)
	if err != nil {
		return nil, err
	}

	// A place that names the app only in part, such as the old setup's
	// client id variable, is completed with the key at hand.
	if (merged.id == 0 || merged.slug == "" || merged.clientID == "") && o.key != nil && !o.flags.given() {
		issuer := merged.clientID
		if issuer == "" {
			issuer = strconv.FormatInt(merged.id, 10)
		}

		src, err := s.appAsKey(issuer, o.key, o.owner, merged.from)
		if err != nil {
			return nil, err
		}

		sources = append(sources, src)

		if merged, err = mergeSources(sources); err != nil {
			return nil, err
		}
	}

	found := &foundApp{}

	if merged.id == 0 {
		found.missing = append(found.missing, "id")
	}

	if merged.slug == "" {
		found.missing = append(found.missing, "slug")
	}

	if merged.clientID == "" {
		found.missing = append(found.missing, "client id")
	}

	if len(found.missing) > 0 && !o.partial {
		return nil, fmt.Errorf("found the app from %s, but not its %s, which can only be looked up as the app: give --key-file or --key-source new",
			sources[0].from, strings.Join(found.missing, " or "))
	}

	if recorded != nil {
		recorded.ID, recorded.Slug, recorded.ClientID = merged.id, merged.slug, merged.clientID
		found.app, found.recorded = recorded, true

		return found, nil
	}

	app := &ghapp.App{
		ServerURL: s.server, Owner: o.owner, OwnerType: ghapp.OwnerUser,
		ID: merged.id, Slug: merged.slug, ClientID: merged.clientID, KeyStore: ghapp.StoreNone, Keys: []*ghapp.KeyEntry{},
	}

	if o.isOrg {
		app.OwnerType = ghapp.OwnerOrganization

		has, err := s.hasSecret(o.owner)
		if isRateLimit(err) {
			return nil, err
		}

		if err == nil && has {
			app.KeyStore = ghapp.StoreOrg
		}
	}

	found.app = app
	rec.Record.Apps = append(rec.Record.Apps, app)

	s.sayf("Found the app %s from %s; recording it as key store %s.", s.bold(orDash(app.Slug)), sources[0].from, app.KeyStore)

	return found, nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}

	return s
}

// varSource is the app that the variables name. An id that isn't a number
// is an error, rather than taken as no id.
func varSource(from string, vars map[string]string) (appSource, error) {
	src := appSource{from: from, slug: vars[varSlug], clientID: vars[varClientID]}

	if v := vars[varID]; v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			return appSource{}, fmt.Errorf("%s: %s is %q, not an app id", from, varID, v)
		}

		src.id = id
	}

	return src, nil
}

// installedApp is the one app installed in org whose slug starts
// checkmuxer, if exactly one is.
func (s *appSession) installedApp(org string) (appSource, error) {
	insts, err := s.orgInstallations(org)
	if err != nil {
		return appSource{}, err
	}

	var found []orgInstallation

	for _, in := range insts {
		if strings.HasPrefix(in.AppSlug, "checkmuxer") {
			found = append(found, in)
		}
	}

	if len(found) != 1 {
		return appSource{}, nil
	}

	return appSource{from: org + "'s installations", id: found[0].AppID, slug: found[0].AppSlug, clientID: found[0].ClientID}, nil
}

// mergeSources fills in each field from the first source that has it, and
// stops when two disagree.
// appAsKey looks the app up by signing GET /app with key, and checks that
// owner owns it.
func (s *appSession) appAsKey(issuer string, key *ghapp.Key, owner, from string) (appSource, error) {
	info, err := s.appClient(issuer, key).GetApp(s.ctx)
	if err != nil {
		return appSource{}, fmt.Errorf("the key %s isn't the app %s's: %w", key.Fingerprint, issuer, err)
	}

	if !strings.EqualFold(info.Owner.Login, owner) {
		return appSource{}, fmt.Errorf("the app %s belongs to %s, not %s; a private app can only be installed on its owner's account", info.Slug, info.Owner.Login, owner)
	}

	return appSource{from: from + " and GET /app", id: info.ID, slug: info.Slug, clientID: info.ClientID}, nil
}

func mergeSources(sources []appSource) (appSource, error) {
	merged := appSource{from: sources[0].from}
	conflict := false

	for _, src := range sources {
		conflict = conflict ||
			(src.id != 0 && merged.id != 0 && src.id != merged.id) ||
			(src.slug != "" && merged.slug != "" && src.slug != merged.slug) ||
			(src.clientID != "" && merged.clientID != "" && src.clientID != merged.clientID)

		if merged.id == 0 {
			merged.id = src.id
		}

		if merged.slug == "" {
			merged.slug = src.slug
		}

		if merged.clientID == "" {
			merged.clientID = src.clientID
		}
	}

	if !conflict {
		return merged, nil
	}

	lines := make([]string, 0, len(sources))
	for _, src := range sources {
		lines = append(lines, "  "+src.String())
	}

	return merged, errors.New("the places that name the app disagree; fix the one that is wrong:\n" + strings.Join(lines, "\n"))
}

func (s *appSession) noAppError(owner string, isOrg bool) error {
	create := s.cmd("create")
	if isOrg {
		create += " --owner " + owner
	}

	return &noAppError{fmt.Sprintf("found no app of %s on %s: create one with `%s`, or name one made elsewhere with --app-client-id or --app-id", owner, s.host, create)}
}

// noAppError is no app found for an owner.
type noAppError struct{ msg string }

func (e *noAppError) Error() string { return e.msg }

// pickApp is the recorded app for --owner, or the only one on the server,
// for the commands that take --owner.
func (s *appSession) pickApp(rec *ghapp.RecordFile, owner string) (*ghapp.App, error) {
	if owner != "" {
		if app := rec.Record.Find(s.server, owner); app != nil {
			return app, nil
		}

		return nil, fmt.Errorf("the App record has no app of %s on %s", owner, s.host)
	}

	apps := rec.Record.OnServer(s.server)

	switch len(apps) {
	case 0:
		return nil, fmt.Errorf("the App record has no app on %s; create one with `%s`", s.host, s.cmd("create"))
	case 1:
		return apps[0], nil
	}

	owners := make([]string, 0, len(apps))
	for _, a := range apps {
		owners = append(owners, a.Owner)
	}

	return nil, fmt.Errorf("the App record has apps of several owners on %s; pick one with --owner: %s", s.host, strings.Join(owners, ", "))
}
