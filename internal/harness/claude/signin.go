package claude

import "encoding/json"

// Claude Code 2.1.352's `claude auth`, read from its own --help.

// SignedInArgs implements harness.SignIn.
func (Claude) SignedInArgs() []string { return []string{"auth", "status"} }

// SignedIn implements harness.SignIn: the status is JSON.
func (Claude) SignedIn(exit int, stdout []byte) bool {
	var status struct{ LoggedIn bool }
	return exit == 0 && json.Unmarshal(stdout, &status) == nil && status.LoggedIn
}

// SignInArgs implements harness.SignIn.
func (Claude) SignInArgs() []string { return []string{"auth", "login"} }

// InstallURL implements harness.SignIn.
func (Claude) InstallURL() string { return "https://code.claude.com/docs/en/setup" }
