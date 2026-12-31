package spawn

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/observability"
	"github.com/nguyenngocanh94/mate/internal/process"
	"github.com/nguyenngocanh94/mate/internal/runtime"
	"github.com/nguyenngocanh94/mate/internal/runtime/herdr"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// What the code outside this package that still reads Herdr panes names. No
// crew runs in one, nothing in this package uses any of it, and it goes with
// internal/runtime.

// CrewTabLabelPrefix + a crew's id was its tab's label.
const CrewTabLabelPrefix = "crew-"

// paneFields are empty for every crew.
type paneFields struct{ Session, Workspace, Tab, Pane string }

// LiveOption changes what LiveDeps builds.
type LiveOption func(*liveOptions)

type liveOptions struct{ herdrBinary string }

// WithHerdrBinary makes the adapter in Deps.Runtime run the herdr executable
// at path instead of the "herdr" on PATH.
func WithHerdrBinary(path string) LiveOption {
	return func(o *liveOptions) { o.herdrBinary = path }
}

// forPaneCallers sets the adapter over the real herdr. It runs nothing.
func forPaneCallers(d *Deps, opts []LiveOption) {
	var o liveOptions
	for _, opt := range opts {
		opt(&o)
	}
	rt := herdr.NewHerdr(process.ExecRunner{})
	d.Names = runtime.NewMemoryNameRegistry()
	rt.Binary, rt.Names = o.herdrBinary, d.Names
	d.Runtime = rt
}

// CrewHandle is the refusal to give a pane of a crew: it has none, or one
// nothing reaches (PaneCrewRefusal).
func CrewHandle(_ context.Context, w *store.Workspace, _ Deps, project, crew string) (runtime.AgentHandle, harness.Kind, error) {
	refuse := func(err error) (runtime.AgentHandle, harness.Kind, error) { return runtime.AgentHandle{}, "", err }
	if err := store.ValidateProjectName(project); err != nil {
		return refuse(err)
	}
	if err := store.ValidateCrewID(crew); err != nil {
		return refuse(err)
	}
	meta, err := w.ReadCrewMeta(project, crew)
	if err != nil {
		return refuse(err)
	}
	why := fmt.Sprintf("crew %s of %s runs without a terminal; it has no pane, only its host's socket", crew, project)
	switch on := meta[store.MetaNode]; {
	case on != "":
		why = fmt.Sprintf("crew %s of %s runs on node %s and has no pane on this machine; `mate peek %s %s` shows what it does", crew, project, on, project, crew)
	case store.CrewInPane(meta):
		return refuse(PaneCrewRefusal(project, crew))
	case !store.CrewDirect(meta):
		why = fmt.Sprintf("crew %s of %s is not running; %s names no agent", crew, project, w.CrewMeta(project, crew))
	}
	return refuse(observability.NewError(observability.CodeStateConflict, why))
}

// SessionSpec names the workspace's Herdr session: the name workspace.yaml
// has had since Init, and the owning id derived from the resolved root path.
func SessionSpec(deps Deps, w *store.Workspace) (runtime.SessionSpec, error) {
	home := strings.TrimSpace(deps.ConfigHome)
	if home == "" {
		home = herdrConfigHomeFromEnv()
	}
	if home == "" {
		return runtime.SessionSpec{}, errUsage("cannot resolve the Herdr config home: set HERDR_CONFIG_PATH, XDG_CONFIG_HOME or HOME")
	}
	id, err := runtime.ParseWorkspaceID(store.SessionName(w.Root()))
	if err != nil {
		return runtime.SessionSpec{}, err
	}
	names := deps.Names
	if names == nil {
		names = runtime.NewMemoryNameRegistry()
	}
	return runtime.SessionSpec{WorkspaceID: id, Name: w.Session(), ConfigHome: home, Names: names}, nil
}

func herdrConfigHomeFromEnv() string {
	if v := strings.TrimSpace(os.Getenv("HERDR_CONFIG_PATH")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); v != "" {
		return v
	}
	if home := strings.TrimSpace(os.Getenv("HOME")); home != "" {
		return filepath.Join(home, ".config")
	}
	return ""
}
