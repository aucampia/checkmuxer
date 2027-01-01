package cli

import (
	"maps"
	"testing"
)

func TestListedTrapsSplitsEachShellsQuoting(t *testing.T) {
	t.Parallel()

	got := listedTraps("trap -- $'echo $x\\' y\\n' EXIT\n" +
		"trap -- 'a '\\''b'\\''\nc' SIGINT\n" +
		"trap -- 'd '\"'\"'e'\"'\"'' TERM\n")
	want := map[string]string{"EXIT": `$'echo $x\' y\n'`, "INT": "'a '\\''b'\\''\nc'", "TERM": `'d '"'"'e'"'"''`}

	if !maps.Equal(got, want) {
		t.Errorf("listedTraps = %q, want %q", got, want)
	}
}
