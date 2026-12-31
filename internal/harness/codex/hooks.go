package codex

import (
	"encoding/json"
	"path/filepath"

	"github.com/nguyenngocanh94/mate/internal/harness"
)

const (
	// CodexHooksFile is the Codex Mate's hook file, in the `.codex/` of its
	// cwd, which Codex loads once the directory is trusted (task 35, A3).
	// The operator's own `$CODEX_HOME/hooks.json` is never read or written.
	CodexHooksFile = "hooks.json"
)

// CodexHooksPath is the hook file of a Codex Mate in mateDir.
func CodexHooksPath(mateDir string) string {
	return filepath.Join(mateDir, Codex{}.Info().ConfigDir, CodexHooksFile)
}

const (
	// CodexHookContextLimit is the additionalContextLimit, in tokens, the
	// Codex Mate's hook is installed with: codex-cli 0.156.1 keeps the head
	// and the tail of a SessionStart hook's output and drops the middle past
	// about 2.5K tokens unless the hook raises it (docs/mvp.md section 7,
	// task 37).
	CodexHookContextLimit = 32000
	// CodexHookTimeoutSeconds bounds the hook, which reads files and git
	// metadata only.
	CodexHookTimeoutSeconds = 30
)

// The SessionStart digest's size, per harness (HookInstaller.DigestMaxBytes).
// Both are measured limits on what a hook's output puts in context
// (docs/mvp.md section 7, task 37).
const (
	// CodexSessionHookMaxBytes: codex-cli 0.156.1 keeps the head and the
	// tail of a SessionStart hook's output and drops the middle past about
	// 2.5K tokens unless the hook raises additionalContextLimit; with the
	// limit at 20000, 28K characters arrived whole. The digest is bounded
	// well inside CodexHookContextLimit.
	CodexSessionHookMaxBytes = 48000
)

// CodexSessionHookCommand is the exact command a Codex Mate's SessionStart
// hook runs. It names its harness so the digest is sized for it.
func CodexSessionHookCommand(binary string) string {
	return harness.SessionHookCommand(binary) + " --harness " + string(KindCodex)
}

// CodexHooks is `mate/.codex/hooks.json` for a Codex Mate: the same
// SessionStart hook, with its output limit raised so the digest arrives
// whole (see CodexHookContextLimit). Codex runs it at the first prompt
// after a launch, resume, /compact or /clear (task 35, A3). It is the app's
// file, rewritten on every start; the same bytes keep the same trust.
func CodexHooks(binary string) []byte {
	data, _ := json.MarshalIndent(map[string]any{
		"hooks": map[string]any{
			"SessionStart": []any{map[string]any{
				"hooks": []any{map[string]any{
					"type":                   "command",
					"command":                CodexSessionHookCommand(binary),
					"timeout":                CodexHookTimeoutSeconds,
					"additionalContextLimit": CodexHookContextLimit,
				}},
			}},
		},
	}, "", "  ")
	return append(data, '\n')
}
