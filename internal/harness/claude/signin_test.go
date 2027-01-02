package claude

import (
	"testing"

	"github.com/nguyenngocanh94/mate/internal/harness"
)

var _ harness.SignIn = Claude{}

func TestSignedInIsReadFromTheStatus(t *testing.T) {
	for _, tc := range []struct {
		exit int
		out  string
		want bool
	}{
		{0, `{"loggedIn": true, "authMethod": "claude.ai", "email": "an@example.com"}`, true},
		{1, `{"loggedIn": false, "authMethod": "none"}`, false},
		{0, `{"loggedIn": false}`, false},
		{1, "error: unknown command 'auth'", false},
	} {
		if got := (Claude{}).SignedIn(tc.exit, []byte(tc.out)); got != tc.want {
			t.Errorf("SignedIn(%d, %s) = %v", tc.exit, tc.out, got)
		}
	}
}
