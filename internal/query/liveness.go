package query

import "github.com/nguyenngocanh94/mate/internal/store"

// Liveness is what the hosts of the workspace's agents say at one moment. A
// recorded host is not evidence of a live agent: a machine restart takes every
// host with it and leaves the meta files as they were, so the loader asks
// instead of trusting the file.
//
// The zero value means nobody asked, and the loader keeps the recorded state
// with its caveat - the answer for a one-shot read that asks nothing.
//
// Hosts holds what the host of each Mate said (store.MateHosted, CON-225), by
// project, and CrewHosts that of each Crew (store.CrewDirect). One missing
// from them was not asked. Nothing here says whether a Crew that an older mate
// left in a Herdr pane (store.CrewInPane) still runs: that costs a look at the
// machine's processes, which recovery and the core's watch take.
type Liveness struct {
	Hosts     map[string]bool
	CrewHosts map[CrewKey]bool
}

// CrewKey names one Crew of the workspace.
type CrewKey struct{ Project, Crew string }

// Host reports whether the host of project's Mate answered on its socket,
// and whether it was asked at all.
func (l Liveness) Host(project string) (alive, asked bool) {
	alive, asked = l.Hosts[project]
	return alive, asked
}

// MateGone reports whether the Mate meta records for project is known to be
// gone: its host did not answer. A question nobody asked is never "gone". A
// Mate that an older mate ran in a pane counts as gone whether its agent still
// runs or not: nothing can reach it there, and a start brings it back.
func (l Liveness) MateGone(project string, meta map[string]string) bool {
	if store.MateInPane(meta) {
		return true
	}
	alive, asked := l.Host(project)
	return store.MateHosted(meta) && asked && !alive
}

// CrewGone reports whether the agent the meta of a Crew of this machine
// records is known to be gone: its host is dead. A Crew with no host
// recorded, and a question nobody asked, is never "gone".
func (l Liveness) CrewGone(project, crew string, meta map[string]string) bool {
	alive, asked := l.CrewHosts[CrewKey{project, crew}]
	return store.CrewDirect(meta) && store.CrewRecorded(meta) && asked && !alive
}
