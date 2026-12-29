package cli

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/aucampia/checkmuxer/internal/ghapp"
	"github.com/aucampia/checkmuxer/internal/github"
)

// holderScan is what GitHub's variables say about who holds the app's
// keys, as B21 says: the organization's and each repository's variables.
type holderScan struct {
	owner string
	isOrg bool
	// vars are the app's variables by holder, an organization or
	// OWNER/NAME, for those that have any.
	vars map[string]map[string]string
	// unreadable lists the holders whose variables can't be read, which
	// count as possible holders, and why, by holder.
	unreadable []string
	why        map[string]error
	// secretOnly are, in lower case, the holders the App record names that
	// have the app's secret and no variable saying which key it holds.
	secretOnly map[string]bool
}

func (h *holderScan) cantRead(holder string, err error) {
	h.unreadable = append(h.unreadable, holder)
	h.why[holder] = err
}

// reasons names holders, which are unreadable, each with why.
func (h *holderScan) reasons(holders []string) string {
	named := make([]string, 0, len(holders))
	for _, holder := range holders {
		named = append(named, fmt.Sprintf("%s (%v)", holder, h.why[holder]))
	}

	return joinNames(named)
}

// scanHolders reads the variables of owner, when an organization, and of
// each of its repositories, one call at a time. Those whose variables name
// another app than app are left out, so another app's credentials are
// never taken for app's.
func (s *appSession) scanHolders(app *ghapp.App, owner string, isOrg bool) (*holderScan, error) {
	scan := &holderScan{
		owner: owner, isOrg: isOrg, vars: map[string]map[string]string{}, why: map[string]error{},
		secretOnly: map[string]bool{},
	}

	if isOrg {
		switch vars := s.variables(owner); vars.state {
		case unknown, absent:
			if needsAdminOrg(vars.why) {
				return nil, s.adminOrgError("reading " + owner + "'s variables")
			}

			scan.cantRead(owner, vars.why)
		case present:
			if own := appOnly(vars.value); len(own) > 0 && s.namesApp(owner, own, app) {
				scan.vars[owner] = own
			}
		}
	}

	repos, err := s.ownerRepos(owner, isOrg)
	if err != nil {
		return nil, err
	}

	listed := map[string]bool{}
	names := make([]string, 0, len(repos))

	for _, r := range repos {
		listed[strings.ToLower(r.FullName)] = true
		names = append(names, r.FullName)
	}

	recorded := map[string]bool{}

	// A repository the record names as a holder may be missing from the
	// listing, so it is read too.
	for _, k := range app.Keys {
		for _, h := range k.Holders {
			if l := strings.ToLower(h); strings.Contains(h, "/") && strings.EqualFold(ownerOf(h), owner) && !listed[l] && !recorded[l] {
				recorded[l] = true
				names = append(names, h)
			}
		}
	}

	doubts := sync.OnceValues(func() (string, error) { return s.doubt404(owner, isOrg) })

	for _, name := range names {
		switch vars := s.variables(name); vars.state {
		case unknown, absent:
			// The rest would only be refused the same way.
			if limit := s.limits.Err(); limit != nil {
				return nil, limit
			}

			why := vars.why
			if vars.state == absent && recorded[strings.ToLower(name)] {
				doubt, err := doubts()
				if err != nil {
					return nil, err
				}

				if doubt == "" {
					s.trace(name + " isn't there; left out")

					continue
				}

				why = fmt.Errorf("%w; %s", why, doubt)
			}

			scan.cantRead(name, why)
		case present:
			if own := appOnly(vars.value); len(own) > 0 && s.namesApp(name, own, app) {
				scan.vars[name] = own
			}
		}
	}

	return scan, s.findSecretOnly(scan, app, owner)
}

// doubt404 says why a 404 for one of owner's repositories doesn't mean it is
// gone, or "" when it does: gh's token sees each of them as a classic token
// with the repo scope, of the account itself or of an organization's owner. A
// fine-grained token can be limited to some, and an organization's member may
// not see a private one. ownerRepos has checked that a user owner is gh's
// user.
func (s *appSession) doubt404(owner string, isOrg bool) (string, error) {
	const hidden = "GitHub answers that too for a private repository the token can't see, " +
		"and a classic token with the repo scope, of its owner or an organization owner, tells them apart"

	if !slices.Contains(s.scopes, "repo") {
		return hidden, nil
	}

	if !isOrg {
		return "", nil
	}

	client, err := s.client()
	if err != nil {
		return "", err
	}

	m, _, err := client.Organizations.GetOrgMembership(s.ctx, "", owner)
	if err != nil {
		err = s.callError(err)
		if limit := s.limits.Err(); limit != nil {
			return "", limit
		}

		// A refusal stays one, so running it again wouldn't help.
		if failed[struct{}](err).state == absent || github.Status(err) == http.StatusForbidden {
			return hidden, nil
		}

		return fmt.Sprintf("GitHub answers that too for a private repository the token can't see, "+
			"and whether it sees every one of %s couldn't be checked, so run this again: %v", owner, err), nil
	}

	if m.GetRole() == "admin" && m.GetState() == "active" {
		return "", nil
	}

	return hidden, nil
}

// findSecretOnly reads, for each holder the App record names that no
// fingerprint variable speaks for, whether it has the secret, as after
// setting one failed once the variable naming its key was deleted.
func (s *appSession) findSecretOnly(scan *holderScan, app *ghapp.App, owner string) error {
	for _, k := range app.Keys {
		for _, h := range k.Holders {
			if !strings.EqualFold(ownerOf(h), owner) && !strings.EqualFold(h, owner) ||
				scan.secretOnly[strings.ToLower(h)] || slices.ContainsFunc(scan.unreadable, func(u string) bool { return strings.EqualFold(u, h) }) {
				continue
			}

			vars := s.variables(h)
			switch vars.state {
			case unknown, absent:
				// Gone, or counted as unreadable above.
				continue
			case present:
			}

			own := appOnly(vars.value)
			if namedKey(own) != "" || len(own) > 0 && !s.namesApp(h, own, app) {
				continue
			}

			switch has := s.hasSecret(h); has.state {
			case present:
				scan.secretOnly[strings.ToLower(h)] = true
			case unknown:
				if limit := s.limits.Err(); limit != nil {
					return limit
				}

				scan.cantRead(h, has.why)
			case absent:
			}
		}
	}

	return nil
}

func ownerOf(full string) string {
	owner, _ := splitRepo(full)

	return owner
}

// namesApp says whether a holder's variables are app's, or name no app, as
// matchIdentity decides.
func (s *appSession) namesApp(holder string, vars map[string]string, app *ghapp.App) bool {
	seen := identityOfVars(vars)
	if matchIdentity(identityOf(app), seen) == identityOther {
		s.trace(fmt.Sprintf("%s's variables name another app (%s); left out", holder, seen))

		return false
	}

	return true
}

func appOnly(vars map[string]string) map[string]string {
	out := map[string]string{}

	for _, n := range appVars {
		if v, ok := vars[n]; ok {
			out[n] = v
		}
	}

	return out
}

// namedKey is the fingerprint a holder's variables name, "" for none: the
// key they say its secret holds. Who holds a key is holdersOf's to say.
func namedKey(vars map[string]string) string { return vars[varFingerprint] }

// keyHolders is who holds a key, or may.
type keyHolders struct {
	// named are those whose fingerprint variable names it.
	named []string
	// unnamed are those the App record says hold it, which have the secret
	// but no variable naming its key.
	unnamed []string
	// unreadable are those whose variables can't be read, which may hold
	// any key.
	unreadable []string
}

// holdersOf is who holds app's key fingerprint, or may: named and unnamed
// with the organization first, then repositories by name, and unreadable as
// the scan found them. It is what every decision about who holds a key reads.
func (h *holderScan) holdersOf(app *ghapp.App, fingerprint string) keyHolders {
	out := keyHolders{unnamed: h.unnamed(app, fingerprint), unreadable: slices.Clone(h.unreadable)}

	for holder, vars := range h.vars {
		if namedKey(vars) == fingerprint {
			out.named = append(out.named, holder)
		}
	}

	slices.SortFunc(out.named, holderOrder)

	return out
}

// but is k without holder.
func (k keyHolders) but(holder string) keyHolders {
	without := func(names []string) []string {
		return slices.DeleteFunc(slices.Clone(names), func(h string) bool { return strings.EqualFold(h, holder) })
	}

	return keyHolders{named: without(k.named), unnamed: without(k.unnamed), unreadable: without(k.unreadable)}
}

// appHolders lists those whose variables name the app, by its id, client
// id or slug, or a fingerprint in fingerprints. The scan has left out
// those that name another app.
func (h *holderScan) appHolders(app *ghapp.App, fingerprints []string) []string {
	var out []string

	for holder, vars := range h.vars {
		if matchIdentity(identityOf(app), identityOfVars(vars)) == identitySame || slices.Contains(fingerprints, namedKey(vars)) {
			out = append(out, holder)
		}
	}

	slices.SortFunc(out, holderOrder)

	return out
}

// recordedSecretOnly lists those in secretOnly, named as vars names them,
// or else as the App record does, which may differ in case.
func (h *holderScan) recordedSecretOnly(app *ghapp.App) []string {
	var out []string

	for _, k := range app.Keys {
		for _, holder := range h.unnamed(app, k.Fingerprint) {
			for listed := range h.vars {
				if strings.EqualFold(listed, holder) {
					holder = listed
				}
			}

			if !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, holder) }) {
				out = append(out, holder)
			}
		}
	}

	return out
}

// unnamed lists those the App record says hold fingerprint, which have the
// secret but no variable naming its key.
func (h *holderScan) unnamed(app *ghapp.App, fingerprint string) []string {
	k := app.Key(fingerprint)
	if k == nil {
		return nil
	}

	var out []string

	for _, holder := range k.Holders {
		if h.secretOnly[strings.ToLower(holder)] {
			out = append(out, holder)
		}
	}

	slices.SortFunc(out, holderOrder)

	return out
}

// fingerprints lists every fingerprint the variables name.
func (h *holderScan) fingerprints() []string {
	var out []string

	for _, vars := range h.vars {
		if fp := namedKey(vars); fp != "" && !slices.Contains(out, fp) {
			out = append(out, fp)
		}
	}

	slices.Sort(out)

	return out
}

// holderOrder puts an organization before repositories.
func holderOrder(a, b string) int {
	ar, br := strings.Contains(a, "/"), strings.Contains(b, "/")
	if ar != br {
		if br {
			return -1
		}

		return 1
	}

	return strings.Compare(a, b)
}
