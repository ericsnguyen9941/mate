package spawn

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/nguyenngocanh94/mate/internal/matehost"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// TUIArgv is what the `tui` script in project's Mate directory runs.
func TUIArgv(binary, root, project string) []string {
	return []string{binary, "mate-agent", "tui", project, "--workspace", root}
}

// writeTUIScript writes the `tui` script into the Mate's directory (CON-227),
// again on every start, so it names the binary that started the Mate. It
// opens the Mate's session in the harness's own TUI from any terminal. note
// says why there is none, and what does the same; it never fails a start.
func writeTUIScript(w *store.Workspace, deps Deps, project, mateDir string) (path, note string) {
	path = filepath.Join(mateDir, matehost.TUIName)
	err := func() error {
		binary, err := deps.binary()
		if err != nil {
			return err
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(matehost.TUIScript(TUIArgv(binary, w.Root(), project))), 0o755); err != nil {
			return err
		}
		if err := os.Chmod(tmp, 0o755); err != nil {
			return err
		}
		return os.Rename(tmp, path)
	}()
	if err != nil {
		return "", fmt.Sprintf("no %s script in %s (%s); run `mate mate-agent tui %s`", matehost.TUIName, mateDir, oneLineErr(err), project)
	}
	return path, ""
}
