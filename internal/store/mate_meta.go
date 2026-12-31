package store

import "strings"

// ReadMateMeta reads `mate/mate.meta`.
func (w *Workspace) ReadMateMeta(project string) (map[string]string, error) {
	if err := ValidateProjectName(project); err != nil {
		return nil, err
	}
	return ReadMeta(w.MateMeta(project))
}

// WriteMateMeta writes `mate/mate.meta` atomically, inside the workspace.
func (w *Workspace) WriteMateMeta(project string, meta map[string]string) error {
	if err := ValidateProjectName(project); err != nil {
		return err
	}
	data, err := encodeMeta(meta)
	if err != nil {
		return err
	}
	return w.writeFile(w.MateMeta(project), data, 0o644)
}

// MetaMateMode is the mate.meta key recording how the Mate runs, and
// MateModeHeadless its value for a host (CON-78), the only one written now.
// They live here because the outbox, stow and the console ask it as well as
// spawn.
const (
	MetaMateMode     = "mode"
	MateModeHeadless = "headless"
)

// MateHeadless is MateHosted of what mate.meta records for project now.
func (w *Workspace) MateHeadless(project string) bool {
	meta, err := w.ReadMateMeta(project)
	return err == nil && MateHosted(meta)
}

// MetaMatePID and MetaMateSocket are the mate.meta keys of a Mate's host
// (CON-225): its pid and the socket it answers on.
const (
	MetaMatePID    = "pid"
	MetaMateSocket = "socket"
)

// MateHosted reports whether a mate.meta records a Mate that was started in a
// host and not stopped: the headless mode and an agent name. Whether it is
// alive is the host's socket's to say. A host an older mate started in a
// Herdr pane, which its meta then names too, answers on the same socket.
func MateHosted(meta map[string]string) bool {
	return meta[MetaMateMode] == MateModeHeadless && strings.TrimSpace(meta["agent"]) != ""
}

// MateInPane reports whether a mate.meta records a Mate that an older mate
// ran in a terminal pane, as the harness's TUI, and that was not stopped
// since. No Mate runs that way any more, and nothing reaches one that does.
func MateInPane(meta map[string]string) bool {
	return meta[MetaMateMode] != MateModeHeadless && (strings.TrimSpace(meta["agent"]) != "" || strings.TrimSpace(meta["pane"]) != "")
}

// MateRecorded reports whether a mate.meta records a Mate that was started
// and not stopped, in a host or in a pane.
func MateRecorded(meta map[string]string) bool { return MateHosted(meta) || MateInPane(meta) }
