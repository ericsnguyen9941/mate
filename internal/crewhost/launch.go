// Package crewhost runs a Crew's agent without a terminal
// (docs/plans/native-app-2026-12-30.md). `mate crew host <project> <crew>`
// is a background process of its own, one per Crew: it holds the pipes of
// one agent process, reads what the agent reports through its harness's
// DirectConn, and answers the rest of mate on a unix socket in the Crew's
// directory. It outlives the core, the console and the command that started
// it, and the agent ends with it: an agent whose stdin closes exits.
//
// What it saw is in LogName, so a Crew whose host is gone can still be
// looked at.
package crewhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Files of a held Crew, all in its directory (store.Paths.CrewDir).
const (
	// LaunchName is what spawn prepared for the host to run. A stop removes
	// it (End), and a host runs only the launch that is there.
	LaunchName = "host.launch.json"
	// SocketName is the host's control socket.
	SocketName = "host.sock"
	// LogName is what the agent did, one Item per line, over every session
	// of the Crew. Forget leaves it, and OutputName.
	LogName = "agent.jsonl"
	// MessagesName holds the messages the agent has not taken yet and the
	// ids of the last ones it took.
	MessagesName = "messages.json"
	// LockName is held, with flock, by the Crew's host as long as it lives.
	LockName = "host.lock"
	// OutputName is the host's own stdout and stderr, and the agent's
	// stderr.
	OutputName = "host.log"
)

// maxSocketPath is the longest path a unix socket binds.
var maxSocketPath = len(syscall.RawSockaddrUnix{}.Path) - 1

// SocketPath is the control socket of the Crew in crewDir.
func SocketPath(crewDir string) string { return filepath.Join(crewDir, SocketName) }

// CheckSocketPath refuses a Crew directory whose socket the kernel would
// not bind.
func CheckSocketPath(crewDir string) error {
	if path := SocketPath(crewDir); len(path) > maxSocketPath {
		return fmt.Errorf("crewhost: the crew's socket path %s is %d bytes; a unix socket path holds at most %d", path, len(path), maxSocketPath)
	}
	return nil
}

// OutputPath is the host's log of the Crew in crewDir.
func OutputPath(crewDir string) string { return filepath.Join(crewDir, OutputName) }

// Launch is one agent to hold, as spawn prepared it.
type Launch struct {
	// ID is this launch's own (WriteLaunch): another one of the same words
	// is not it.
	ID      string `json:"id"`
	Project string `json:"project"`
	Crew    string `json:"crew"`
	// Harness is the harness kind whose Direct capability reads the agent.
	Harness string `json:"harness"`
	Program string `json:"program"`
	// Args are the harness launch's (LaunchSpec.Args), before Direct turns
	// them into a conversation over pipes.
	Args []string `json:"args"`
	// Dir is the Crew's worktree.
	Dir string `json:"dir"`
	// Env is set over the captain's login environment, UnsetEnv dropped
	// from it.
	Env      []string `json:"env,omitempty"`
	UnsetEnv []string `json:"unset_env,omitempty"`
	// Prompt is the first message.
	Prompt string `json:"prompt"`
	// Conversation names the conversation the launch opens or goes on with,
	// in words of spawn's own: a message the agent took in another one is
	// not in this (Client.Find).
	Conversation string `json:"conversation,omitempty"`
}

func (l Launch) valid() error {
	switch {
	case l.Project == "" || l.Crew == "":
		return errors.New("crewhost: the launch names no crew")
	case l.Harness == "":
		return errors.New("crewhost: the launch names no harness")
	case l.Program == "":
		return errors.New("crewhost: the launch names no program")
	case !filepath.IsAbs(l.Dir):
		return errors.New("crewhost: the launch names no absolute directory")
	case l.Prompt == "":
		return errors.New("crewhost: the launch has no first message")
	}
	return nil
}

// WriteLaunch writes the launch into crewDir under an ID of its own,
// replacing the last one.
func WriteLaunch(crewDir string, l Launch) error {
	if err := l.valid(); err != nil {
		return err
	}
	l.ID = NewID()
	return writeJSON(filepath.Join(crewDir, LaunchName), l)
}

// ReadLaunch reads the launch in crewDir.
func ReadLaunch(crewDir string) (Launch, error) {
	data, err := os.ReadFile(filepath.Join(crewDir, LaunchName))
	if err != nil {
		return Launch{}, err
	}
	var l Launch
	if err := json.Unmarshal(data, &l); err != nil {
		return Launch{}, fmt.Errorf("crewhost: %s: %w", LaunchName, err)
	}
	return l, l.valid()
}

// writeJSON replaces path whole and waits until the disk has it.
func writeJSON(path string, v any) error { return replaceJSON(path, v, true) }

// replaceJSON replaces path whole, readable by its owner alone: a launch and
// an unsent message may carry what a brief does. With synced a power cut
// leaves the old file or the new one; without, perhaps an empty one.
func replaceJSON(path string, v any, synced bool) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if err == nil && synced {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if synced {
		// The rename is in the directory. It has happened for every process
		// by now, so a disk that will not sync it is no reason to say the
		// file was not written.
		if dir, err := os.Open(filepath.Dir(path)); err == nil {
			_ = dir.Sync()
			_ = dir.Close()
		}
	}
	return nil
}
