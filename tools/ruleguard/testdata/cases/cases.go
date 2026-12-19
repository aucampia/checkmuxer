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
	_ = a == b // want `compare key paths with SameFile`
	_ = a != b // want `compare key paths with SameFile`
	_ = a == "" || b != ""
	_ = string(a) == s
	_ = a.SameFile(b)
}

func overwriteInPlace(path string) {
	_ = os.WriteFile(path, nil, 0o600) // want `don't overwrite a file in place`
	_, _ = os.Create(path)             // want `don't overwrite a file in place`

	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) // want `don't overwrite a file in place`
	_, _ = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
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

func droppedErrors() {
	r, _ := records() // want `handle the \[\]error result`
	r, _ = records()  // want `handle the \[\]error result`
	r, errs := records()
	_, _ = r, errs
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
