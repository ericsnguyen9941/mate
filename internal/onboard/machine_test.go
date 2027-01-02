package onboard

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
	"github.com/nguyenngocanh94/mate/internal/platform"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// machine is a Service on a machine that has only the stand-in tools put
// there, and a home of its own.
type machine struct {
	*Service
	home, bin string
	opened    []string
}

func newMachine(t *testing.T) *machine {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{home: filepath.Join(dir, "home"), bin: filepath.Join(dir, "bin")}
	for _, d := range []string{m.home, m.bin} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", m.home)
	m.Service = New(t.Context(), Options{Harnesses: catalog.Default(),
		Place: filepath.Join(m.home, "workspace"),
		Env:   func(context.Context) []string { return []string{"HOME=" + m.home, "PATH=" + m.bin} },
		Open:  func(_ context.Context, root string) error { m.opened = append(m.opened, root); return nil }})
	t.Cleanup(m.Wait)
	return m
}

// has puts a tool on the machine, which runs script with its HOME.
func (m *machine) has(t *testing.T, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(m.bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// signs is a tool whose status says yes once file is in the home, which its
// sign-in puts there.
func signs(status, in, file string) string {
	return `case "$*" in
"` + status + `") [ -e "$HOME/` + file + `" ] && echo '{"loggedIn": true}' || { echo '{"loggedIn": false}'; exit 1; } ;;
"` + in + `") [ -t 0 ] || exit 9; echo "secret-token"; : > "$HOME/` + file + `" ;;
*) exit 7 ;;
esac`
}

func (m *machine) states() map[string]string {
	got := map[string]string{}
	for _, t := range m.Now().Tools {
		got[t.ID] = t.State
	}
	return got
}

// signedIn waits for the sign-in to end.
func (m *machine) signedIn(t *testing.T) SigningIn {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if in := m.Now().SigningIn; in != nil && in.Done {
			return *in
		}
		if time.Now().After(end) {
			t.Fatalf("it never ends: %+v", m.Now().SigningIn)
		}
	}
}

// The first two lines are the Mate's and the Crew's harness.
var mateID, crewID = func() (string, string) {
	reg := catalog.Default()
	mate, _ := reg.Default(harness.RoleMate)
	crew, _ := reg.Default(harness.RoleCrew)
	return string(mate), string(crew)
}()

func TestAnEmptyMachineIsToldWhatItLacks(t *testing.T) {
	m := newMachine(t)
	if got := m.Now(); got.Tools != nil || got.Workspace.Ready || got.Workspace.Path != "~/workspace" {
		t.Errorf("before the check: %+v", got)
	}
	m.Check()
	got := m.Now().Tools
	if len(got) != 4 || got[0].ID != mateID || got[1].ID != crewID || got[2].ID != "github" || got[3].ID != "git" {
		t.Fatalf("the lines are %+v", got)
	}
	for i, required := range []bool{true, false, false, true} {
		if got[i].State != Missing || got[i].Required != required || got[i].Says != "Chưa cài" || got[i].Help == "" && !got[i].Install {
			t.Errorf("%s: %+v", got[i].ID, got[i])
		}
	}
	if want := "Chưa cài. Crew tạm chạy bằng " + got[0].Name; got[1].Why != want {
		t.Errorf("the Crew's line says %q, want %q", got[1].Why, want)
	}
	if err := m.MakeWorkspace(""); err == nil || !strings.Contains(err.Error(), got[0].Name) {
		t.Errorf("a workspace without what is required = %v", err)
	}
	if err := m.SignIn(mateID); err == nil || !strings.Contains(err.Error(), "chưa cài") {
		t.Errorf("signing in to what is not there = %v", err)
	}
	if _, err := os.Stat(filepath.Join(m.home, "workspace")); !os.IsNotExist(err) {
		t.Errorf("a refused workspace was made: %v", err)
	}
}

func TestSigningInRunsTheToolsOwnCommandAtATerminal(t *testing.T) {
	m := newMachine(t)
	m.has(t, mateID, signs("auth status", "auth login", "mate-in"))
	m.has(t, crewID, signs("login status", "login", "crew-in"))
	m.has(t, "git", "exit 0")
	m.Check()
	if got := m.states(); got[mateID] != SignedOut || got[crewID] != SignedOut || got["git"] != Ready || got["github"] != Missing {
		t.Fatalf("before: %v", got)
	}
	for _, id := range []string{mateID, crewID} {
		if err := m.SignIn(id); err != nil {
			t.Fatal(err)
		}
		if got := m.signedIn(t); got.Tool != id || got.Error != "" {
			t.Errorf("signing in to %s ended as %+v", id, got)
		}
	}
	if got := m.states(); got[mateID] != Ready || got[crewID] != Ready {
		t.Errorf("after: %v", got)
	}
	if err := m.SignIn("git"); err == nil {
		t.Error("git has no sign-in, yet it began")
	}
}

func TestASignInThatFailsOrIsStoppedCanBeTriedAgain(t *testing.T) {
	m := newMachine(t)
	m.has(t, mateID, `[ "$2" = login ] && { echo secret-token; exit 1; }; echo '{"loggedIn": false}'`)
	if err := m.SignIn(mateID); err != nil {
		t.Fatal(err)
	}
	if got := m.signedIn(t); !strings.Contains(got.Error, "chưa đăng nhập được") || strings.Contains(got.Error, "secret") {
		t.Errorf("a failed sign-in ended as %+v", got)
	}
	// One that waits for the person, in a program its wrapper started.
	m.has(t, crewID, `[ "$1 $2" = "login status" ] && exit 1; /bin/sleep 60 & wait`)
	start := time.Now()
	if err := m.SignIn(crewID); err != nil {
		t.Fatal(err)
	}
	if err := m.SignIn(mateID); err == nil {
		t.Error("two sign-ins at once")
	}
	m.StopSignIn()
	if got := m.signedIn(t); got.Error != "" || time.Since(start) > 8*time.Second {
		t.Errorf("a stopped sign-in ended as %+v after %s", got, time.Since(start))
	}
}

func TestGitHubSignsInWithACodeOnTheClipboard(t *testing.T) {
	m := newMachine(t)
	opener, _ := platform.URLOpener()
	m.has(t, opener, `echo "$@" > "$HOME/opened"`)
	m.has(t, "gh", `case "$1 $2" in
"auth status") [ -e "$HOME/in" ] && echo '{"hosts":{"github.com":[{"state":"success","active":true,"login":"acme"}]}}' || echo '{"hosts":{}}' ;;
"auth login") echo "! One-time code (ABCD-1234) copied to clipboard" >&2; while [ ! -e "$HOME/opened" ]; do /bin/sleep 0.02; done; : > "$HOME/in" ;;
esac`)
	if err := m.SignIn("github"); err != nil {
		t.Fatal(err)
	}
	if got := m.signedIn(t); got.Error != "" {
		t.Errorf("it ended as %+v", got)
	}
	if url, _ := os.ReadFile(filepath.Join(m.home, "opened")); string(url) != "https://github.com/login/device\n" {
		t.Errorf("it opened %q", url)
	}
	i := slices.IndexFunc(m.Now().Tools, func(t Tool) bool { return t.ID == "github" })
	if got := m.Now().Tools[i]; got.State != Ready || got.Account != "acme" {
		t.Errorf("GitHub is %+v", got)
	}
}

func TestTheWorkspaceIsMadeWhereThePersonSays(t *testing.T) {
	m := newMachine(t)
	m.has(t, mateID, `echo '{"loggedIn": true}'`)
	m.has(t, "git", "exit 0")
	write(t, filepath.Join(m.home, "file"), "x")
	for path, says := range map[string]string{"~": "thư mục nhà", "/": "thư mục nhà", "mate": "đường dẫn đầy đủ", "~/file": "không phải là thư mục"} {
		if err := m.MakeWorkspace(path); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("a workspace at %q = %v, want %q", path, err, says)
		}
	}
	if err := m.MakeWorkspace("~/work/mate"); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(m.home, "work", "mate")
	if !slices.Equal(m.opened, []string{root}) {
		t.Errorf("opened %v", m.opened)
	}
	w, err := store.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	// Nobody is signed in to the Crew's harness here.
	if d := w.Defaults(); d.MateHarness != mateID || d.CrewHarness != mateID {
		t.Errorf("its defaults are %+v", d)
	}
	m.Use(root, nil)
	if err := m.MakeWorkspace(""); err == nil {
		t.Error("a second workspace was made")
	}

	// One inside another is refused, and one that is there is opened.
	other := newMachine(t)
	other.has(t, mateID, `echo '{"loggedIn": true}'`)
	other.has(t, crewID, "exit 0")
	other.has(t, "git", "exit 0")
	if err := other.MakeWorkspace(filepath.Join(root, "inside")); err == nil || !strings.Contains(err.Error(), "nằm trong") {
		t.Errorf("a workspace in a workspace = %v", err)
	}
	if err := other.MakeWorkspace(root); err != nil || !slices.Equal(other.opened, []string{root}) {
		t.Errorf("opening the one that is there = %v, opened %v", err, other.opened)
	}
	if err := other.MakeWorkspace(""); err != nil {
		t.Fatal(err)
	}
	if w, err = store.Open(filepath.Join(other.home, "workspace")); err != nil || w.Defaults().CrewHarness != crewID {
		t.Errorf("the usual place, with both signed in: %v", err)
	}
}
