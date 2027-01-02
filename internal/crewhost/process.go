package crewhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/platform"
)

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
	if lookEnv(base, printerEnv) != "" {
		// A program that does not know PrintEnvArg, a test binary for one,
		// would come back here for ever.
		return base, errors.New("crewhost: this process was started to print a login shell's environment, not to read one")
	}
	exe, err := os.Executable()
	if err != nil {
		return base, err
	}
	// Interactive as well as login: zsh and bash read .zshrc and .bashrc,
	// where most installers write, for nothing else. The environment is
	// printed by this binary, so no shell quotes it, and between two marks,
	// as startup files print too.
	cmd := exec.Command(shell, "-l", "-i", "-c", `exec "$`+printerEnv+`" `+PrintEnvArg)
	cmd.Env = append(slices.Clone(base), printerEnv+"="+exe)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	if err := platform.StartNewSession(cmd); err != nil {
		return base, fmt.Errorf("crewhost: read the login shell's environment: %w", err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	ctx, cancel := context.WithTimeout(ctx, loginEnvWait)
	defer cancel()
	leader := cmd.Process.Pid
	select {
	case err = <-ended:
		// A startup file's background job that holds the output is no
		// failure of the shell's.
		if errors.Is(err, exec.ErrWaitDelay) {
			err = nil
		}
	case <-ctx.Done():
		err = fmt.Errorf("its startup files did not end: %w", ctx.Err())
		if t, lerr := listProcs(); lerr == nil {
			// Its commands are found below it only while it runs.
			hangUp(t.family([]proc{t[leader]}), 0)
		} else {
			_ = platform.SignalGroup(leader, syscall.SIGKILL)
		}
		select {
		case <-ended:
		case <-time.After(killWait):
		}
	}
	// What the startup files left in the background goes as it does when a
	// terminal closes. A daemon with a session of its own, an ssh-agent,
	// stays: the environment names it.
	hangUp(nil, leader)
	if err != nil {
		return base, fmt.Errorf("crewhost: read the login shell's environment: %s: %w", shell, err)
	}
	_, found, ok := strings.Cut(out.String(), envMark)
	if ok {
		found, _, ok = strings.Cut(found, envEnd)
	}
	if !ok {
		return base, fmt.Errorf("crewhost: %s printed no environment", shell)
	}
	var env []string
	for kv := range strings.SplitSeq(found, "\x00") {
		switch key, _, _ := strings.Cut(kv, "="); key {
		case "", printerEnv, "SHLVL", "PWD", "OLDPWD", "_":
		default:
			env = append(env, kv)
		}
	}
	if len(env) == 0 {
		return base, fmt.Errorf("crewhost: %s printed an empty environment", shell)
	}
	return env, nil
}

// hangUp ends processes a login shell started, or the group leader led, the
// way a closing terminal does.
func hangUp(known []proc, leader int) {
	_, _ = endFamily(known, leader, syscall.SIGHUP, time.Second)
}

// PrintEnvArg is the mate command LoginEnv has the login shell run.
const PrintEnvArg = "__print-env"

// printerEnv tells the login shell which binary prints the environment.
const printerEnv = "MATE_ENV_PRINTER"

const (
	envMark = "\x00mate-env\x00"
	envEnd  = "\x00mate-env-end\x00"
)

// PrintEnv is that command: this process's environment, for LoginEnv.
func PrintEnv() string { return envMark + strings.Join(os.Environ(), "\x00") + envEnd }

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

// Program is where env's PATH has the program name, "" when it has not.
func Program(env []string, name string) string {
	path, _ := lookProgram(name, "", env)
	return path
}

// lookProgram finds program on env's PATH, which is the agent's and not
// this process's. A path is taken from dir, where the agent starts.
func lookProgram(program, dir string, env []string) (string, error) {
	runnable := func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && !info.IsDir() && info.Mode()&0o111 != 0
	}
	if strings.ContainsRune(program, filepath.Separator) {
		if !filepath.IsAbs(program) {
			program = filepath.Join(dir, program)
		}
		if !runnable(program) {
			return "", fmt.Errorf("crewhost: %s is not a program", program)
		}
		return program, nil
	}
	path := lookEnv(env, "PATH")
	for _, dir := range filepath.SplitList(path) {
		if full := filepath.Join(dir, program); filepath.IsAbs(dir) && runnable(full) {
			return full, nil
		}
	}
	return "", fmt.Errorf("crewhost: %s is not on the PATH of your login shell (%s)", program, path)
}
