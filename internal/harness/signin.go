package harness

// SignIn is what a harness offers so the app page can see that somebody is
// signed in to it on this machine, and sign them in (internal/onboard).
// mate runs the harness's own commands: what the person types goes to the
// harness or its web page, and mate neither sees nor keeps it.
type SignIn interface {
	// SignedInArgs asks whether somebody is signed in, and SignedIn reads
	// the answer: how the command ended, and its output.
	SignedInArgs() []string
	SignedIn(exit int, stdout []byte) bool
	// SignInArgs signs somebody in. The command opens the web page itself
	// and ends when that is done.
	SignInArgs() []string
	// InstallURL is the page that says how to get the harness.
	InstallURL() string
}
