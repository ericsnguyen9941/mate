package store

import (
	"fmt"
	"strings"
)

// CrewRunnerDirect says that the agent of a Crew runs on the pipes of a host of
// the Crew's own, `mate crew host`, with no terminal (internal/crewhost), as
// every Crew's does. An older mate had another way too, "herdr", a pane of the
// Herdr session, and the settings chose between them.
const CrewRunnerDirect = "direct"

// crewRunnerNote is what a reader is told of a value left in a setting that
// chooses nothing any more, "" for none and for the one that says what happens
// anyway. key is where it is, and end the command that puts it right.
func crewRunnerNote(key, value, end string) string {
	if value == "" || value == CrewRunnerDirect {
		return ""
	}
	return fmt.Sprintf("%s is %q, which chooses nothing any more: every Crew runs without a terminal (`%s` ends this note)", key, value, end)
}

// ProjectCrewRunnerNote is Workspace.CrewRunnerNote for a Project's own
// `crew_runner`.
func ProjectCrewRunnerNote(project string, cfg ProjectConfig) string {
	return crewRunnerNote("project.yaml's crew_runner", cfg.CrewRunner, "mate project crew-runner "+project+" workspace")
}

// MetaCrewRunner is the crew `.meta` key that says where the Crew's agent
// runs. CrewRunnerDirect is written for every Crew: a meta without the key is
// of one an older mate started in a Herdr pane, and an older mate that reads a
// meta takes one without it for that.
//
// MetaCrewPID and MetaCrewSocket are the host's pid and the socket it
// answers on while the Crew runs.
const (
	MetaCrewRunner = "runner"
	MetaCrewPID    = "pid"
	MetaCrewSocket = "socket"
)

// CrewDirect reports whether a crew meta is of a Crew whose agent runs in a
// host of its own, running or stopped. It is not of one that an older mate
// started in a Herdr pane, and not the hub's record of one on a node.
func CrewDirect(meta map[string]string) bool {
	return meta[MetaCrewRunner] == CrewRunnerDirect
}

// CrewInPane reports whether a crew meta records an agent that an older mate
// started on this machine in a Herdr pane, and that was not stopped since. No
// Crew runs that way any more, and nothing reaches one that does. The hub's
// record of a Crew on a node names no pane.
func CrewInPane(meta map[string]string) bool {
	return !CrewDirect(meta) && strings.TrimSpace(meta["pane"]) != ""
}

// CrewRecorded reports whether a crew meta records an agent that was started
// on this machine and not stopped: a host of its own, or the pane an older
// mate gave it. A stop drops both. Whether the agent is alive is the host's
// socket's to say of the one and the process list's of the other.
func CrewRecorded(meta map[string]string) bool {
	if CrewDirect(meta) {
		return strings.TrimSpace(meta["agent"]) != ""
	}
	return strings.TrimSpace(meta["pane"]) != ""
}
