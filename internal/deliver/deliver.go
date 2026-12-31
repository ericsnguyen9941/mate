// Package deliver holds what the parts of mate that give an agent a line, or
// watch one, say in common: the marker a line of the app's opens with, and
// what the agent does. It imports nothing of mate, so internal/hook and the
// observer can use it.
package deliver

// Marker is the sentinel prefix on a line the app gives a Mate (docs/mvp.md
// section 4: "Digest được gõ với một ký tự vô hình đứng đầu"). A line the
// captain types goes without it, so the Mate - and its prompt hook - can tell
// the two apart.
//
// It was the control byte 0x1f until a live run on 2026-09-23 found that byte
// never reached Claude Code's UserPromptSubmit payload; a visible bracketed
// word cannot be lost that way, and reads the same to a human.
const Marker = "⟦mate⟧ "

// Activity is what an agent does, as its host states it.
type Activity string

const (
	// Idle is between turns: it takes a line now.
	Idle Activity = "empty"
	// Draft is a Mate whose chat holds the captain's unsent text.
	Draft Activity = "pending"
	// Busy is in a turn, or with work or messages waiting for one.
	Busy Activity = "busy"
	// Unknown is that nobody could tell.
	Unknown Activity = "unknown"
)

// State is an agent's Activity, and the captain's unsent text when it is
// Draft.
type State struct {
	Activity Activity
	Draft    string
}
