package cli

import "testing"

func TestInvokedAs(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct{ arg0, exe, want string }{
		{"/tmp/go-build123/b001/exe/checkmuxer", "/tmp/go-build123/b001/exe/checkmuxer", "go run ."},
		{"checkmuxer", "/usr/local/bin/checkmuxer", "checkmuxer"},
		{"./checkmuxer", "/home/u/src/checkmuxer/checkmuxer", "./checkmuxer"},
		{"/opt/my tools/checkmuxer", "/opt/my tools/checkmuxer", "'/opt/my tools/checkmuxer'"},
		{"", "", "checkmuxer"},
	} {
		if got := InvokedAs(tt.arg0, tt.exe); got != tt.want {
			t.Errorf("InvokedAs(%q, %q) = %q, want %q", tt.arg0, tt.exe, got, tt.want)
		}
	}
}
