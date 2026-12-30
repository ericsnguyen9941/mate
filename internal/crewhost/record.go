package crewhost

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// agentName is the record of the agent a host holds, for whoever comes
// after a host that was killed: a closed stdin ends an agent only after its
// turn, and two agents must not share a session. It is there before the
// agent runs (gate) and until the agent and what it ran are gone.
const agentName = "agent.json"

// agentRecord is the agent's process and what ran below it when the host
// last looked: the commands of an agent that has ended itself are init's,
// and only this still says whose they were (procs.kept).
type agentRecord struct {
	proc
	Running []proc `json:"running,omitempty"`
}

// writeAgentRecord replaces the record without waiting for the disk: it is
// written every few seconds while an agent works, and a power cut that
// tears it also ended the agent.
func writeAgentRecord(crewDir string, rec agentRecord) error {
	return replaceJSON(filepath.Join(crewDir, agentName), rec, false)
}

func removeAgentRecord(crewDir string) { _ = os.Remove(filepath.Join(crewDir, agentName)) }

// readAgentRecord is the record in crewDir, nil when there is none that can
// still mean a running process. One that does not parse was torn by a power
// cut, and is worth nothing once the machine has booted since; in the same
// boot nobody can say which agent it named, and that is an error.
func readAgentRecord(crewDir string) (*agentRecord, error) {
	path := filepath.Join(crewDir, agentName)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rec agentRecord
	if json.Unmarshal(data, &rec) == nil && rec.PID > 1 && !rec.Started.IsZero() {
		return &rec, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	t, err := listProcs()
	if err != nil {
		return nil, err
	}
	// The first process started when the machine did.
	if boot, ok := t[1]; ok && info.ModTime().Before(boot.Started) {
		removeAgentRecord(crewDir)
		return nil, nil
	}
	return nil, fmt.Errorf("crewhost: %s does not say which agent an earlier host left; end that agent if it still runs, then remove the file", path)
}

// leftOf is what still runs of the agent rec names and of what that ran. An
// agent that runs says itself what is its own now, so what the host noted
// counts only once it has ended.
func (t procs) leftOf(rec *agentRecord) []proc {
	if t.runs(rec.proc) {
		return t.family([]proc{rec.proc})
	}
	return t.family(t.kept(rec.proc, rec.Running))
}

// leftover is what a dead host had left running: anything at all, and
// whether its agent was among it.
type leftover struct{ any, agent bool }

// endLeftover ends the agent a dead host left, and what that ran. On a nil
// error none of it runs. The caller holds the Crew's host lock.
func endLeftover(crewDir string) (leftover, error) {
	rec, err := readAgentRecord(crewDir)
	if err != nil || rec == nil {
		return leftover{}, err
	}
	t, err := listProcs()
	if err != nil {
		return leftover{}, fmt.Errorf("crewhost: look for the agent an earlier host left (pid %d): %w", rec.PID, err)
	}
	left := leftover{agent: t.runs(rec.proc)}
	left.any, err = endFamily(t.leftOf(rec), 0, syscall.SIGTERM, killWait)
	if err != nil {
		return left, fmt.Errorf("crewhost: end the agent an earlier host left (pid %d): %w", rec.PID, err)
	}
	removeAgentRecord(crewDir)
	return left, nil
}
