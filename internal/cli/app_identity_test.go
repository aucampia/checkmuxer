package cli

import (
	"testing"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

var (
	thisApp  = appIdentity{id: "1", clientID: "Iv1.this", slug: "this-app"}
	otherApp = appIdentity{id: "2", clientID: "Iv1.other", slug: "other-app"}
)

func pick(which, this, other string) string {
	switch which {
	case "this":
		return this
	case "other":
		return other
	}

	return ""
}

// TestMatchIdentity covers every combination of id, client id and slug, each
// missing, this app's or another's, against this app (C4).
func TestMatchIdentity(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		id, clientID, slug string
		want               identityMatch
	}{
		{"-", "-", "-", identityNone},
		{"-", "-", "this", identitySame},
		{"-", "-", "other", identityOther},
		{"-", "this", "-", identitySame},
		{"-", "this", "this", identitySame},
		{"-", "this", "other", identitySame},
		{"-", "other", "-", identityOther},
		{"-", "other", "this", identityOther},
		{"-", "other", "other", identityOther},
		{"this", "-", "-", identitySame},
		{"this", "-", "this", identitySame},
		{"this", "-", "other", identitySame},
		{"this", "this", "-", identitySame},
		{"this", "this", "this", identitySame},
		{"this", "this", "other", identitySame},
		{"this", "other", "-", identityOther},
		{"this", "other", "this", identityOther},
		{"this", "other", "other", identityOther},
		{"other", "-", "-", identityOther},
		{"other", "-", "this", identityOther},
		{"other", "-", "other", identityOther},
		{"other", "this", "-", identityOther},
		{"other", "this", "this", identityOther},
		{"other", "this", "other", identityOther},
		{"other", "other", "-", identityOther},
		{"other", "other", "this", identityOther},
		{"other", "other", "other", identityOther},
	} {
		name := "id " + tt.id + ", client id " + tt.clientID + ", slug " + tt.slug
		seen := appIdentity{
			id:       pick(tt.id, thisApp.id, otherApp.id),
			clientID: pick(tt.clientID, thisApp.clientID, otherApp.clientID),
			slug:     pick(tt.slug, thisApp.slug, otherApp.slug),
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := matchIdentity(thisApp, seen); got != tt.want {
				t.Errorf("matchIdentity = %d, want %d", got, tt.want)
			}

			s := &appSession{gh: &ghRunner{}}
			vars := map[string]string{}

			for n, v := range map[string]string{varID: seen.id, varClientID: seen.clientID, varSlug: seen.slug} {
				if v != "" {
					vars[n] = v
				}
			}

			app := &ghapp.App{ID: 1, ClientID: thisApp.clientID, Slug: thisApp.slug}
			if got, want := s.namesApp("acme/repo", vars, app), tt.want != identityOther; got != want {
				t.Errorf("namesApp = %v, want %v", got, want)
			}

			info := ghapp.AppInfo{ID: map[string]int64{"this": 1, "other": 2}[tt.id], ClientID: seen.clientID, Slug: seen.slug}
			info.Owner.Login = "acme"

			whole := seen.id != "" && seen.clientID != "" && seen.slug != ""
			err := acceptIdentity(info, thisApp, "acme", "the key")

			if want := tt.want == identitySame && whole; (err == nil) != want {
				t.Errorf("acceptIdentity = %v, want accepted %v", err, want)
			}
		})
	}
}

func TestAcceptIdentity(t *testing.T) {
	t.Parallel()

	info := ghapp.AppInfo{ID: 1, ClientID: thisApp.clientID, Slug: thisApp.slug}
	info.Owner.Login = "Acme"

	for _, tt := range []struct {
		name   string
		known  appIdentity
		owner  string
		accept bool
	}{
		{"the app known in full", thisApp, "acme", true},
		{"no owner to check", thisApp, "", true},
		{"another owner", thisApp, "octo-user", false},
		{"the client id alone", appIdentity{clientID: thisApp.clientID}, "acme", true},
		{"the id alone", appIdentity{id: thisApp.id}, "acme", true},
		{"a renamed app, by its client id", appIdentity{clientID: thisApp.clientID, slug: "old-name"}, "acme", true},
		{"another app's id", appIdentity{id: otherApp.id, clientID: thisApp.clientID}, "acme", false},
		{"another app's slug alone", appIdentity{slug: otherApp.slug}, "acme", false},
		{"nothing known", appIdentity{}, "acme", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if err := acceptIdentity(info, tt.known, tt.owner, "the key"); (err == nil) != tt.accept {
				t.Errorf("acceptIdentity = %v, want accepted %v", err, tt.accept)
			}
		})
	}
}
