package harness

// NestedSessionEnv lists the variables a running Claude Code session exports
// to its child processes. A harness launched in a pane that inherits them
// treats itself as a nested child session. Measured on Claude Code 2.1.274
// (2026-09-17): such a session fires its Stop hook with a transcript_path it
// never writes, while the same launch with these variables removed writes the
// transcript before the hook runs.
//
// Whoever starts a Mate or a Crew is often an agent, whose shell carries these
// variables and would otherwise hand them on. A host is therefore started
// without them, and so is the harness it runs.
var NestedSessionEnv = []string{
	"CLAUDECODE",
	"CLAUDE_CODE_SESSION_ID",
	"CLAUDE_CODE_CHILD_SESSION",
	"CLAUDE_CODE_SESSION_ATTENDED",
	"CLAUDE_CODE_ENTRYPOINT",
	"CLAUDE_CODE_EXECPATH",
	"CLAUDE_CODE_MESSAGING_SOCKET",
	"CLAUDE_CODE_MESSAGING_TOKEN",
	"CLAUDE_PID",
	"CLAUDE_EFFORT",
}

// IsNestedSessionEnv reports whether key is one of NestedSessionEnv.
func IsNestedSessionEnv(key string) bool {
	for _, k := range NestedSessionEnv {
		if k == key {
			return true
		}
	}
	return false
}
