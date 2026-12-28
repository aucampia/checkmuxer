package cli

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

// appIdentity is an app's id, client id and slug, each empty when not
// known. The id is kept as text, as the variables hold it.
type appIdentity struct {
	id, clientID, slug string
}

func identityOf(app *ghapp.App) appIdentity {
	return appIdentity{id: idText(app.ID), clientID: app.ClientID, slug: app.Slug}
}

func identityOfInfo(info ghapp.AppInfo) appIdentity {
	return appIdentity{id: idText(info.ID), clientID: info.ClientID, slug: info.Slug}
}

func identityOfVars(vars map[string]string) appIdentity {
	return appIdentity{id: vars[varID], clientID: vars[varClientID], slug: vars[varSlug]}
}

func idText(id int64) string {
	if id == 0 {
		return ""
	}

	return strconv.FormatInt(id, 10)
}

func (a appIdentity) String() string {
	return fmt.Sprintf("id %s, client id %s, slug %s", orDash(a.id), orDash(a.clientID), orDash(a.slug))
}

// identityMatch is what an identity says about the app.
type identityMatch int

const (
	// identityNone neither names the app nor another: no field of it is
	// known on both sides.
	identityNone identityMatch = iota
	// identitySame names the app.
	identitySame
	// identityOther names another app.
	identityOther
)

// matchIdentity says whether seen names the app known. An id or client id
// of another app makes it another's, and so does another slug, unless the
// id or client id says it is the app's, since an app's slug changes with its
// name. A field missing from either side neither confirms nor rules out.
func matchIdentity(known, seen appIdentity) identityMatch {
	same := func(k, s string) bool { return k != "" && s != "" && k == s }
	differ := func(k, s string) bool { return k != "" && s != "" && k != s }

	confirmed := same(known.id, seen.id) || same(known.clientID, seen.clientID)

	switch {
	case differ(known.id, seen.id) || differ(known.clientID, seen.clientID):
		return identityOther
	case differ(known.slug, seen.slug) && !confirmed:
		return identityOther
	case confirmed || same(known.slug, seen.slug):
		return identitySame
	}

	return identityNone
}

// acceptIdentity checks what GitHub's GET /app says for a key or id against
// what is known of the app, and its owner against owner, as B10 says. Every
// path that takes a key or app id as the app's goes through it.
func acceptIdentity(info ghapp.AppInfo, known appIdentity, owner, keyDesc string) error {
	seen := identityOfInfo(info)

	switch matchIdentity(known, seen) {
	case identityNone:
		return fmt.Errorf("GitHub named no app for %s", keyDesc)
	case identityOther:
		return fmt.Errorf("%s is the app %s's (%s), not the one known (%s)", keyDesc, orDash(info.Slug), seen, known)
	case identitySame:
	}

	if seen.id == "" || seen.clientID == "" || seen.slug == "" {
		return fmt.Errorf("GitHub didn't give the whole of the app %s for %s (%s)", orDash(info.Slug), keyDesc, seen)
	}

	if owner != "" && !strings.EqualFold(info.Owner.Login, owner) {
		return fmt.Errorf("the app %s belongs to %s, not %s; a private app can only be installed on its owner's account", info.Slug, info.Owner.Login, owner)
	}

	return nil
}

// errKeyUnchecked is a key GitHub didn't get to accept or refuse.
var errKeyUnchecked = errors.New("can't check whether")

// appAsKey looks the app up by signing GET /app with key as issuer, and
// accepts it as the app known, owned by owner.
func (s *appSession) appAsKey(issuer string, key *ghapp.Key, known appIdentity, owner, name string) (ghapp.AppInfo, error) {
	info, err := s.getAppAs(s.ctx, issuer, key)
	switch {
	case errors.Is(err, ghapp.ErrAppGone):
		return info, fmt.Errorf("can't use the key %s for the app %s: %w", key.Fingerprint, name, err)
	case errors.Is(err, ghapp.ErrKeyRefused):
		return info, fmt.Errorf("the key %s isn't the app %s's: %w", key.Fingerprint, name, err)
	case err != nil:
		return info, fmt.Errorf("%w the key %s is the app %s's: %w", errKeyUnchecked, key.Fingerprint, name, err)
	}

	if err := acceptIdentity(info, known, owner, "the key "+key.Fingerprint); err != nil {
		return info, err
	}

	return info, nil
}
