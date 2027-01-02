// Package node is how a hub reaches the machines that run Crews for it
// (docs/plans/cluster-2026-12-28.md). The hub calls the node over ssh and
// the node never calls back, so a machine that runs agents holds no way into
// the hub.
//
// A node runs a whole mate of its own: the worktree, the Crew's host, its
// observer and its budget are its, in the code that does them for a local
// Crew. Nothing here asks a host: the hub learns how a Crew is from the files
// the node's core and the Crew write, and talks to it by a mate command run
// there. This package holds what crosses between the two: the wire format
// (wire.go), the ssh client (client.go), what a node reads to answer
// (serve.go), and how the hub keeps its copy of a remote Crew (mirror.go,
// loop.go).
package node
