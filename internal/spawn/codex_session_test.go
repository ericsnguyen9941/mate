package spawn_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/spawn"
)

const codexSessionA = "01a0d260-cd47-77d2-bee7-46d98aa0461a"

// codexDeps is fakeDeps with Codex's rollouts in a directory of the test's
// own, which it returns, so no test reads the operator's ~/.codex.
func codexDeps(t *testing.T, rt *runtime.Fake) (spawn.Deps, string) {
	t.Helper()
	deps := fakeDeps(t, rt)
	sessions := t.TempDir()
	deps.Harnesses = codexSessionsIn(t, sessions)
	return deps, sessions
}

// writeCodexRollout writes a rollout file of codex-cli 0.154.0's naming and
// first-record shape.
func writeCodexRollout(t *testing.T, sessions, id, cwd string, at time.Time) {
	t.Helper()
	local := at.Local()
	dir := filepath.Join(sessions, local.Format("2006"), local.Format("01"), local.Format("02"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("rollout-%s-%s.jsonl", local.Format("2006-01-02T15-04-05"), id)
	line := fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"session_id":%q,"id":%q,"timestamp":%q,"cwd":%q,"cli_version":"0.154.0","model_provider":"openai"}}`+"\n",
		at.UTC().Format(time.RFC3339Nano), id, id, at.UTC().Format(time.RFC3339Nano), cwd)
	if err := os.WriteFile(filepath.Join(dir, name), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
}

func lastArgv(t *testing.T, rt *runtime.Fake) []string {
	t.Helper()
	if len(rt.StartArgv) == 0 {
		t.Fatal("nothing was started")
	}
	return rt.StartArgv[len(rt.StartArgv)-1]
}
