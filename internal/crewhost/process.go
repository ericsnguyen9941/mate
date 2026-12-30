package crewhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/platform"
)

// agentName is the record of the agent a host holds, so the next host can
// end one that outlived a host that was killed: a closed stdin ends an
// agent only after its turn, and two agents must not share a session.
const agentName = "agent.json"

type agentRecord struct {
	PID int `json:"pid"`
	// Started is when that process started, as ps says it: a pid alone may
	// be another program's by now.
	Started string `json:"started"`
}

func writeAgentRecord(crewDir string, pid int) error {
	started, err := processStart(pid)
	if err != nil {
		return err
	}
	return writeJSON(filepath.Join(crewDir, agentName), agentRecord{PID: pid, Started: started})
}

func removeAgentRecord(crewDir string) { _ = os.Remove(filepath.Join(crewDir, agentName)) }

// endLeftover ends the agent a dead host left running; ended is false when
// there was none. The caller holds the Crew's host lock.
func endLeftover(crewDir string) (ended bool, err error) {
	data, err := os.ReadFile(filepath.Join(crewDir, agentName))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var rec agentRecord
	if err := json.Unmarshal(data, &rec); err != nil || rec.PID <= 0 {
		return false, fmt.Errorf("crewhost: %s is not a record of an agent; look at it, then remove it", agentName)
	}
	same := func() bool {
		started, err := processStart(rec.PID)
		return err == nil && started == rec.Started
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if !same() {
			break
		}
		ended = true
		if err := platform.SignalGroup(rec.PID, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			return ended, fmt.Errorf("crewhost: end the agent an earlier host left (pid %d): %w", rec.PID, err)
		}
		for deadline := time.Now().Add(killWait); same() && time.Now().Before(deadline); {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if same() {
		return ended, fmt.Errorf("crewhost: the agent an earlier host left (pid %d) still runs", rec.PID)
	}
	removeAgentRecord(crewDir)
	return ended, nil
}

// processStart is when pid started, or an error when it does not run.
func processStart(pid int) (string, error) {
	cmd := exec.Command("ps", "-o", "stat=,lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("ps %d: %w", pid, err)
	}
	stat, started, ok := strings.Cut(strings.TrimSpace(string(out)), " ")
	if !ok || strings.HasPrefix(stat, "Z") {
		return "", fmt.Errorf("no process %d", pid)
	}
	return strings.TrimSpace(started), nil
}

// loginEnvWait bounds the captain's shell startup files.
const loginEnvWait = 20 * time.Second

// LoginEnv is base as the captain's login shell leaves it: a terminal pane
// runs the agent under their profile, which is where a version manager or
// a tool's own bin directory gets on PATH, and a host started from the
// core has none of it. On an error it returns base.
func LoginEnv(ctx context.Context, base []string) ([]string, error) {
	shell := lookEnv(base, "SHELL")
	if shell == "" {
		return base, errors.New("crewhost: SHELL is not set; the agent runs without the login shell's environment")
	}
	exe, err := os.Executable()
	if err != nil {
		return base, err
	}
	ctx, cancel := context.WithTimeout(ctx, loginEnvWait)
	defer cancel()
	// Interactive as well as login: zsh and bash read .zshrc and .bashrc,
	// where most installers write, for nothing else. The environment is
	// printed by this binary, so no shell quotes it, and after a mark, as
	// startup files print too.
	cmd := exec.Command(shell, "-l", "-i", "-c", `exec "$MATE_ENV_PRINTER" `+PrintEnvArg)
	cmd.Env = append(slices.Clone(base), "MATE_ENV_PRINTER="+exe)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if err := platform.StartNewSession(cmd); err != nil {
		return base, fmt.Errorf("crewhost: read the login shell's environment: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = platform.SignalGroup(cmd.Process.Pid, syscall.SIGKILL) })
	defer stop()
	if err := cmd.Wait(); err != nil {
		return base, fmt.Errorf("crewhost: read the login shell's environment: %s: %w", shell, err)
	}
	_, found, ok := bytes.Cut(out.Bytes(), []byte(envMark))
	if !ok {
		return base, fmt.Errorf("crewhost: %s printed no environment", shell)
	}
	var env []string
	for _, kv := range strings.Split(strings.TrimSuffix(string(found), "\x00"), "\x00") {
		switch key, _, _ := strings.Cut(kv, "="); key {
		case "", "MATE_ENV_PRINTER", "SHLVL", "PWD", "OLDPWD", "_":
		default:
			env = append(env, kv)
		}
	}
	if len(env) == 0 {
		return base, fmt.Errorf("crewhost: %s printed an empty environment", shell)
	}
	return env, nil
}

// PrintEnvArg is the mate command LoginEnv has the login shell run.
const PrintEnvArg = "__print-env"

const envMark = "\x00mate-env\x00"

// PrintEnv is that command: this process's environment, for LoginEnv.
func PrintEnv() string { return envMark + strings.Join(os.Environ(), "\x00") }

// launchEnv is base with what the launch unsets dropped, and what the
// launch and then the harness's data channel set last.
func launchEnv(base []string, l Launch, direct []harness.EnvVar) []string {
	last := slices.Clone(l.Env)
	for _, v := range direct {
		last = append(last, v.Key+"="+v.Value)
	}
	set := map[string]bool{}
	for _, kv := range last {
		key, _, _ := strings.Cut(kv, "=")
		set[key] = true
	}
	env := make([]string, 0, len(base)+len(last))
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if !set[key] && !slices.Contains(l.UnsetEnv, key) {
			env = append(env, kv)
		}
	}
	return append(env, last...)
}

func lookEnv(env []string, name string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if key, value, _ := strings.Cut(env[i], "="); key == name {
			return value
		}
	}
	return ""
}

// lookProgram finds program on env's PATH, which is the agent's and not
// this process's.
func lookProgram(program string, env []string) (string, error) {
	if strings.ContainsRune(program, filepath.Separator) {
		return program, nil
	}
	path := lookEnv(env, "PATH")
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		full := filepath.Join(dir, program)
		if info, err := os.Stat(full); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return full, nil
		}
	}
	return "", fmt.Errorf("crewhost: %s is not on the PATH of your login shell (%s)", program, path)
}
