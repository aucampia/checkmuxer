package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestGHTokenOutlivesTheCallsDeadline: gh may be refreshing its token,
// which a kill would lose, so gh auth token runs past the deadline of the
// call it is for.
func TestGHTokenOutlivesTheCallsDeadline(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nsleep 0.3\necho gho_refreshed\n"

	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o700); err != nil { //nolint:gosec // A script the test runs.
		t.Fatal(err)
	}

	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	tok := &ghToken{gh: &ghRunner{}, host: defaultHost}

	if got, err := tok.Token(ctx); err != nil || got != "gho_refreshed" {
		t.Errorf("Token = %q, %v; want gho_refreshed", got, err)
	}
}
