package codex

import (
	"testing"

	"github.com/nguyenngocanh94/mate/internal/harness"
)

var _ harness.SignIn = Codex{}

func TestSignedInIsHowTheStatusEnds(t *testing.T) {
	if !(Codex{}).SignedIn(0, nil) || (Codex{}).SignedIn(1, nil) {
		t.Error("codex login status ends with 0 when somebody is signed in, and only then")
	}
}
