package store

import "strings"

// The values of ProjectConfig.CrewRunner: where the agent of a Crew runs.
const (
	// CrewRunnerHerdr is a pane of the Herdr session, the default.
	CrewRunnerHerdr = "herdr"
	// CrewRunnerDirect is the pipes of a host of the Crew's own, `mate crew
	// host`, with no terminal (internal/crewhost).
	CrewRunnerDirect = "direct"
)

// ValidCrewRunner reports whether s is a value project.yaml's crew_runner
// may hold.
func ValidCrewRunner(s string) bool { return s == CrewRunnerHerdr || s == CrewRunnerDirect }

// CrewRunnerMode is CrewRunner with its default filled in: anything but
// direct is a Herdr pane. A caller that acts on it says so when the file
// holds a value nobody knows (ValidCrewRunner).
func (c ProjectConfig) CrewRunnerMode() string {
	if c.CrewRunner == CrewRunnerDirect {
		return CrewRunnerDirect
	}
	return CrewRunnerHerdr
}

// MetaCrewRunner is the crew `.meta` key recording where the Crew's agent
// runs. Only CrewRunnerDirect is ever written: absent is a Herdr pane, so
// the meta of a Herdr Crew is what it always was. A stop keeps it, and a
// relaunch follows it whatever project.yaml says by then.
//
// MetaCrewPID and MetaCrewSocket are the host's pid and the socket it
// answers on while the Crew runs. Such a meta records no pane, tab, Herdr
// workspace or session.
const (
	MetaCrewRunner = "runner"
	MetaCrewPID    = "pid"
	MetaCrewSocket = "socket"
)

// CrewDirect reports whether a crew meta is of a Crew whose agent runs in a
// host of its own and not in Herdr, running or stopped.
func CrewDirect(meta map[string]string) bool {
	return meta[MetaCrewRunner] == CrewRunnerDirect
}

// CrewRecorded reports whether a crew meta records an agent that was started
// on this machine and not stopped: a pane, or a host of its own. A stop
// drops both. Whether the agent is alive is Herdr's to say of the one and
// the host's socket's of the other.
func CrewRecorded(meta map[string]string) bool {
	if CrewDirect(meta) {
		return strings.TrimSpace(meta["agent"]) != ""
	}
	return strings.TrimSpace(meta["pane"]) != ""
}
