package send_test

import (
	"os"
	"testing"
)

// requireLive gates this package's live proof the same way internal/spawn
// and internal/runtime do. scripts/gotestreport allows TestLive* and nothing
// else to skip.
func requireLive(t *testing.T) {
	t.Helper()
	if os.Getenv("MATE_LIVE") != "1" {
		t.Skip("set MATE_LIVE=1 to run live Herdr proofs")
	}
}
