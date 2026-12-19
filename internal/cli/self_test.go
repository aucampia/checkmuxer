package cli

import "testing"

func TestInvokedAs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ arg0, exe, goCache, want string }{
		{"/tmp/go-build123/b001/exe/checkmuxer", "/tmp/go-build123/b001/exe/checkmuxer", "", "go run ."},
		{"/home/u/.cache/go-build/d1/d12d-d/checkmuxer", "/home/u/.cache/go-build/d1/d12d-d/checkmuxer", "", "go run ."},
		{"/srv/gocache/d1/d12d-d/checkmuxer", "/srv/gocache/d1/d12d-d/checkmuxer", "/srv/gocache", "go run ."},
		{"checkmuxer", "/usr/local/bin/checkmuxer", "/srv/gocache", "checkmuxer"},
		{"./checkmuxer", "/home/u/src/checkmuxer/checkmuxer", "", "./checkmuxer"},
		{"/opt/my tools/checkmuxer", "/opt/my tools/checkmuxer", "", "'/opt/my tools/checkmuxer'"},
		{"", "", "", "checkmuxer"},
	} {
		if got := InvokedAs(tt.arg0, tt.exe, tt.goCache); got != tt.want {
			t.Errorf("InvokedAs(%q, %q, %q) = %q, want %q", tt.arg0, tt.exe, tt.goCache, got, tt.want)
		}
	}
}
