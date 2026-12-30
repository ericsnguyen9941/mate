package platform

import (
	"os"
	"runtime"
	"testing"
)

func TestStatStart(t *testing.T) {
	for stat, want := range map[string]string{
		"4242 (a (b) c) S 1 4242 4242 0 -1 4194560 1 2 3 4 5 6 7 8 20 0 1 0 987654 1 2": "987654",
		"4242 (sh) S 1": "",
		"":              "",
	} {
		if got := statStart([]byte(stat)); got != want {
			t.Errorf("statStart(%q) = %q, want %q", stat, got, want)
		}
	}
}

func TestProcessStart(t *testing.T) {
	got := ProcessStart(os.Getpid())
	if (got != "") != (runtime.GOOS == "linux") || got != ProcessStart(os.Getpid()) {
		t.Errorf("ProcessStart of this process = %q", got)
	}
}
