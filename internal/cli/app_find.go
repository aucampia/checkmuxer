package cli

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/values"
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

func (a appSource) identity() appIdentity {
	return appIdentity{id: idText(a.id), clientID: a.clientID, slug: a.slug}
}

// infoSource is what GET /app, signed with a key from, says.
func infoSource(from string, info ghapp.AppInfo) appSource {
	return appSource{from: from + " and GET /app", id: info.ID, slug: info.Slug, clientID: info.ClientID}
}

func (a appSource) empty() bool { return a.id == 0 && a.slug == "" && a.clientID == "" }

// appFlagsGiven are --client-id and --id.
type appIDFlags struct {
	AppClientID string    `cmenv:"CHECKMUXER_APP_CLIENT_ID" help:"The app's client id, for an app this computer has no record of; the slug and id are looked up as the app, with the key from --import-key-file or --key-source new." name:"client-id" placeholder:"ID" exclusive:"appid"`
	AppID       values.ID `cmenv:"CHECKMUXER_APP_ID" yields:"CHECKMUXER_APP_CLIENT_ID" help:"The app's numeric id, as --client-id."                                                                                                                   name:"id"        placeholder:"ID" exclusive:"appid"`
}

func (f appIDFlags) given() bool { return f.AppClientID != "" || f.AppID != 0 }

func (f appIDFlags) issuer() string {
	if f.AppClientID != "" {
		return f.AppClientID
	}

	return strconv.FormatInt(int64(f.AppID), 10)
}

// findOpts say whose app to find, as B13 says.
type findOpts struct {
	owner string
	isOrg bool
	// repo, OWNER/NAME, when the command is for one repository.
	repo  string
	flags appIDFlags
	// key, when one is at hand from --import-key-file or new, looks the rest up.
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

// findApp finds the owner's app from, in order, --client-id or --id,
// the App record, the organization's and the repository's variables, and the
// organization's installations, and adds it to rec when it came from
// elsewhere.
func (s *appSession) findApp(rec *appRecord, o findOpts) (*foundApp, error) {
	var sources []appSource

	if o.flags.given() {
		src := appSource{from: s.env.option("client-id"), clientID: o.flags.AppClientID, id: int64(o.flags.AppID)}
		if o.flags.AppID != 0 {
			src.from = s.env.option("id")
		}

		if o.key != nil {
			info, err := s.appAsKey(o.flags.issuer(), o.key, src.identity(), o.owner, o.flags.issuer())
			if err != nil {
				return nil, err
			}

			src = infoSource(src.from, info)
		}

		sources = append(sources, src)
	}

	recorded := rec.Record.Find(s.server, o.owner)
	if recorded != nil {
		sources = append(sources, appSource{from: "the App record", id: recorded.ID, slug: recorded.Slug, clientID: recorded.ClientID})
	}

	if o.isOrg {
		vars := s.variables(o.owner)
		switch vars.state {
		case unknown, absent:
			return nil, s.orgCallError(vars.why, "reading "+o.owner+"'s variables")
		case present:
		}

		src, err := varSource(o.owner+"'s variables", vars.value)
		if err != nil {
			return nil, err
		}

		if !src.empty() {
			sources = append(sources, src)
		}
	}

	if o.repo != "" {
		vars := s.variables(o.repo)
		switch vars.state {
		case unknown, absent:
			return nil, vars.why
		case present:
		}

		src, err := varSource(o.repo+"'s variables", vars.value)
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

		info, err := s.appAsKey(issuer, o.key, merged.identity(), o.owner, issuer)
		if err != nil {
			return nil, err
		}

		sources = append(sources, infoSource(merged.from, info))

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
		return nil, fmt.Errorf("found the app from %s, but not its %s, which can only be looked up as the app: give --import-key-file or --key-source new",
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

		switch has := s.hasSecret(o.owner); has.state {
		case unknown:
			// The record would keep a guess.
			return nil, s.orgCallError(has.why, "reading "+o.owner+"'s secrets")
		case present:
			app.KeyStore = ghapp.StoreOrg
		case absent:
		}
	}

	found.app, s.unrecorded = app, app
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
	insts := s.orgInstallations(org)
	switch insts.state {
	case unknown, absent:
		return appSource{}, insts.why
	case present:
	}

	var ours []orgInstallation

	for _, in := range insts.value {
		if strings.HasPrefix(in.AppSlug, "checkmuxer") {
			ours = append(ours, in)
		}
	}

	if len(ours) != 1 {
		return appSource{}, nil
	}

	return appSource{from: org + "'s installations", id: ours[0].AppID, slug: ours[0].AppSlug, clientID: ours[0].ClientID}, nil
}

// mergeSources fills in each field from the first source that has it, and
// stops when two disagree.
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
	create := s.cmd("create" + s.ownerArg(owner, isOrg) + s.keyStoreArg(isOrg))

	return &noAppError{fmt.Sprintf("found no app of %s on %s: create one with `%s`, or name one made elsewhere with --client-id or --id", owner, s.host, create)}
}

// noAppError is no app found for an owner.
type noAppError struct{ msg string }

func (e *noAppError) Error() string { return e.msg }

// pickApp is the recorded app for --owner, or the only one on the server,
// for the commands that take --owner.
func (s *appSession) pickApp(rec *appRecord, owner string) (*ghapp.App, error) {
	if owner != "" {
		if app := rec.Record.Find(s.server, owner); app != nil {
			return app, nil
		}

		return nil, fmt.Errorf("the App record has no app of %s on %s", owner+s.env.from("owner"), s.host)
	}

	apps := rec.Record.OnServer(s.server)

	switch len(apps) {
	case 0:
		return nil, fmt.Errorf("the App record has no app on %s; create one with `%s`", s.host, s.cmd("create"+s.keyStoreArg(false)))
	case 1:
		return apps[0], nil
	}

	owners := make([]string, 0, len(apps))
	for _, a := range apps {
		owners = append(owners, a.Owner)
	}

	return nil, fmt.Errorf("the App record has apps of several owners on %s; pick one with --owner: %s", s.host, strings.Join(owners, ", "))
}
