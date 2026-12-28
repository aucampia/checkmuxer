package auth_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/aucampia/checkmuxer/internal/auth"
)

func privateKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	return key, string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

// api answers the installation lookup and the token call with the given
// statuses and token.
func api(t *testing.T, install, mint int, token string, jwts *[]string) string {
	t.Helper()

	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if jwts != nil {
			*jwts = append(*jwts, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		}

		status, body := install, `{"id":1}`
		if r.Method == http.MethodPost {
			status, body = mint, `{"token":"`+token+`"}`
		}

		w.WriteHeader(status)
		if _, err := io.WriteString(w, body); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(s.Close)

	return s.URL
}

func TestInstallationToken(t *testing.T) {
	t.Parallel()

	key, text := privateKey(t)
	now := time.Now().Add(-time.Minute).Truncate(time.Second)

	var jwts []string

	app := auth.App{
		// A key pasted with its newlines written as \n.
		PrivateKey: strings.ReplaceAll(text, "\n", `\n`),
		APIURL:     api(t, http.StatusOK, http.StatusCreated, "ghs_new", &jwts),
		ClientID:   "Iv1.abc", Owner: "o", Repo: "r",
		Now: func() time.Time { return now },
	}

	got, err := app.InstallationToken(t.Context())
	if err != nil || got != "ghs_new" {
		t.Fatalf("InstallationToken = %q, %v", got, err)
	}

	var claims jwt.RegisteredClaims
	if _, err := jwt.ParseWithClaims(jwts[0], &claims, func(*jwt.Token) (any, error) { return &key.PublicKey, nil }); err != nil {
		t.Fatal(err)
	}

	if want := now.Add(-time.Minute); !claims.IssuedAt.Equal(want) || claims.Issuer != "Iv1.abc" {
		t.Errorf("claims = %+v, want issued at %v by Iv1.abc", claims, want)
	}
}

func TestInstallationTokenFails(t *testing.T) {
	t.Parallel()

	_, text := privateKey(t)

	tests := []struct {
		name, key, apiURL, want string
	}{
		{"not a key", "nonsense", "", "CHECKMUXER_APP_PRIVATE_KEY:"},
		{"a bad API URL", text, "://", "github client:"},
		{"no installation", text, api(t, http.StatusNotFound, http.StatusCreated, "x", nil), "installation on o/r"},
		{"no token allowed", text, api(t, http.StatusOK, http.StatusForbidden, "x", nil), "minting an installation token:"},
		{"an empty token", text, api(t, http.StatusOK, http.StatusCreated, "", nil), "GitHub returned none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			app := auth.App{APIURL: tt.apiURL, PrivateKey: tt.key, ClientID: "c", Owner: "o", Repo: "r"}

			got, err := app.InstallationToken(t.Context())
			if got != "" || err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("InstallationToken = %q, %v, want an error with %q", got, err, tt.want)
			}
		})
	}
}
