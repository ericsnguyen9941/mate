package crewhost

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
)

// shell writes a login shell for a test: body, then what its -c says.
func shell(t *testing.T, body string) (base []string, dir string) {
	t.Helper()
	dir = t.TempDir()
	path := filepath.Join(dir, "shell")
	if err := os.WriteFile(path, []byte("#!/bin/sh\ncd "+dir+"\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return []string{"SHELL=" + path, "PATH=/usr/bin:/bin", "HOME=" + dir, "KEEP=me"}, dir
}

// pidIn is the process whose pid the shell wrote to name.
func pidIn(t *testing.T, dir, name string) proc {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	return proc{PID: pid}
}

func wantNoPid(t *testing.T, what string, p proc) {
	t.Helper()
	all, err := listProcs()
	if err != nil {
		t.Fatal(err)
	}
	if q, ok := all[p.PID]; ok && time.Since(q.Started) < 5*time.Minute {
		t.Errorf("%s (pid %d) still runs", what, p.PID)
	}
}

func TestLoginEnvIsWhatTheProfileMakesOfTheBase(t *testing.T) {
	t.Parallel()
	base, dir := shell(t, `
echo "welcome, captain"
printf 'half a line'
export ADDED="two
lines" PATH="$HOME/bin:$PATH"
sleep 120 & echo $! > job
[ "$1 $2 $3" = "-l -i -c" ] && eval "$4"`)
	env, err := LoginEnv(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"KEEP=me", "ADDED=two\nlines", "PATH=" + dir + "/bin:/usr/bin:/bin"} {
		if !slices.Contains(env, want) {
			t.Errorf("no %q in %q", want, env)
		}
	}
	for _, kv := range env {
		if key, _, _ := strings.Cut(kv, "="); slices.Contains([]string{printerEnv, "PWD", "OLDPWD", "SHLVL", "_", ""}, key) {
			t.Errorf("%q is the printing's own", kv)
		}
	}
	wantNoPid(t, "a background job of the startup files", pidIn(t, dir, "job"))
}

// A real shell, so the flags mean what LoginEnv takes them to mean.
func TestLoginEnvReadsARealShellsProfile(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".bash_profile"), []byte("echo noise\nexport FROM_PROFILE=yes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := LoginEnv(context.Background(), []string{"SHELL=/bin/bash", "PATH=/usr/bin:/bin", "HOME=" + home})
	if err != nil || !slices.Contains(env, "FROM_PROFILE=yes") {
		t.Errorf("LoginEnv = %q, %v", env, err)
	}
}

func TestLoginEnvFallsBackToTheBase(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"a shell that fails":              "exit 3",
		"a shell that prints no mark":     "echo hello",
		"a shell that is cut short":       `printf '\0mate-env\0A=b'`,
		"a shell that prints nothing set": `printf '\0mate-env\0\0mate-env-end\0'`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			base, _ := shell(t, body)
			env, err := LoginEnv(context.Background(), base)
			if err == nil || !slices.Equal(env, base) {
				t.Errorf("LoginEnv = %q, %v; want the base and why", env, err)
			}
		})
	}
	for name, base := range map[string][]string{
		"no SHELL":                  {"HOME=/"},
		"a SHELL that is not there": {"SHELL=/no/such/shell"},
		"a printer that asks":       {"SHELL=/bin/sh", printerEnv + "=/x"},
	} {
		if env, err := LoginEnv(context.Background(), base); err == nil || !slices.Equal(env, base) {
			t.Errorf("%s: LoginEnv = %q, %v; want the base and why", name, env, err)
		}
	}
}

func TestLoginEnvLeavesNothingOfAShellThatHangs(t *testing.T) {
	t.Parallel()
	base, dir := shell(t, "trap '' TERM HUP\necho $$ > self\nsleep 120 & echo $! > child\nwait")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		// The bound itself is loginEnvWait; a test need not sit it out.
		for !exists(dir, "child") {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	var env []string
	var err error
	within(t, "LoginEnv", func() { env, err = LoginEnv(ctx, base) })
	if err == nil || !slices.Equal(env, base) {
		t.Errorf("LoginEnv = %q, %v; want the base and why", env, err)
	}
	wantNoPid(t, "the shell", pidIn(t, dir, "self"))
	wantNoPid(t, "its child", pidIn(t, dir, "child"))
}

func TestLaunchEnvSetsAndDropsOverTheBase(t *testing.T) {
	t.Parallel()
	got := launchEnv([]string{"A=1", "B=2", "C=3", "D=x=y"}, Launch{Env: []string{"A=9"}, UnsetEnv: []string{"B"}}, []harness.EnvVar{{Key: "C", Value: "7"}})
	if want := []string{"D=x=y", "A=9", "C=7"}; !slices.Equal(got, want) {
		t.Errorf("launchEnv = %q, want %q", got, want)
	}
}
