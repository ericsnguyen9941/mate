package codex

// codex-cli 0.180.0's `codex login`, read from its own --help.

// SignedInArgs implements harness.SignIn.
func (Codex) SignedInArgs() []string { return []string{"login", "status"} }

// SignedIn implements harness.SignIn: the status is the command's end.
func (Codex) SignedIn(exit int, _ []byte) bool { return exit == 0 }

// SignInArgs implements harness.SignIn.
func (Codex) SignInArgs() []string { return []string{"login"} }

// InstallURL implements harness.SignIn.
func (Codex) InstallURL() string { return "https://developers.openai.com/codex/cli" }
