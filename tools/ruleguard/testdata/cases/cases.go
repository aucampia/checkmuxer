// Package cases holds the test cases of checkmuxer's ruleguard rules: each
// line a rule flags has a want comment, and each line it lets be has none.
package cases

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/aucampia/checkmuxer/internal/ghapp"
)

func keyPathCompare(a, b ghapp.KeyPath, s string) {
	_ = a == b                             // want `compare key paths with SameFile`
	_ = a != b                             // want `compare key paths with SameFile`
	_ = a == ghapp.KeyPath("keys/app.pem") // want `compare key paths with SameFile`
	_ = "keys/app.pem" != b                // want `compare key paths with SameFile`
	_ = a == "" || "" != b
	_ = string(a) == s
	_ = a.SameFile(b)
}

const truncate = os.O_WRONLY | os.O_CREATE | os.O_TRUNC

func overwriteInPlace(path string) {
	_ = os.WriteFile(path, nil, 0o600) // want `don't overwrite a file in place`
	_, _ = os.Create(path)             // want `don't overwrite a file in place`

	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // want `don't overwrite a file in place`
	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_TRUNC, 0o600)
	_, _ = os.OpenFile(path, truncate, 0o600) // want `spell os.OpenFile's flags out at the call`
	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	_, _ = os.CreateTemp("", "x")
}

func errorText(err error, s string) {
	_ = strings.Contains(err.Error(), "404")    // want `don't decide from an error's text`
	_ = strings.HasPrefix(err.Error(), "HTTP")  // want `don't decide from an error's text`
	_ = strings.HasSuffix(err.Error(), "limit") // want `don't decide from an error's text`
	_ = strings.Contains(s, "404")
	_ = errors.Is(err, os.ErrNotExist)
}

func records() ([]string, []error) { return nil, nil }

func record() (string, error) { return "", nil }

func check() []error { return nil }

func pages() ([]string, int, []error) { return nil, 0, nil }

func (cases) records() ([]string, []error) { return nil, nil }

type cases struct{}

func droppedErrors(c cases) {
	r, _ := records()  // want `handle the \[\]error result`
	r, _ = records()   // want `handle the \[\]error result`
	r, _ = c.records() // want `handle the \[\]error result`
	_ = check()        // want `handle the \[\]error result`
	p, n, _ := pages() // want `handle the \[\]error result`
	p, n, _ = pages()  // want `handle the \[\]error result`
	r, errs := records()
	errs = check()
	p, n, errs = pages()
	_, _, _, _ = r, errs, p, n
	_, _ = record()
}

func uncancellableWait(ctx context.Context) {
	time.Sleep(time.Second)  // want `a wait can be cancelled`
	_ = exec.Command("true") // want `a wait can be cancelled`
	_ = exec.CommandContext(ctx, "true")

	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
	}
}
