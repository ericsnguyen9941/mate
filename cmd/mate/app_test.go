package main

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// mate.app runs `mate app --window`: a core is started by the mate on PATH
// when none runs, a taken port does not stop the window, and the server ends
// with its stdin.
func TestAppServesAWindowAndEndsWithIt(t *testing.T) {
	w := coreWorkspace(t)
	bin, ui := t.TempDir(), t.TempDir()
	ran := filepath.Join(bin, "ran")
	if err := os.WriteFile(filepath.Join(bin, "mate"), []byte("#!/bin/sh\necho \"$@\" >> '"+ran+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ui, "index.html"), []byte("<title>page</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("SHELL", "")
	core, err := net.Listen("unix", w.CoreSocket()) // what the fake mate "started"
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	port := strconv.Itoa(taken.Addr().(*net.TCPAddr).Port)

	stdin, closeWindow := io.Pipe()
	out, said := io.Pipe()
	var errw bytes.Buffer
	ended := make(chan error, 1)
	go func() {
		err := cmdApp([]string{"--ui", ui, "--workspace", w.Root(), "--port", port, "--window"}, stdin, said, &errw)
		said.Close()
		ended <- err
	}()
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("it said %q, then %v; ended with %v: %s", line, err, <-ended, errw.String())
	}
	_, rest, _ := strings.Cut(line, "http://")
	addr, _, _ := strings.Cut(rest, " ")
	if strings.HasSuffix(addr, ":"+port) {
		t.Fatalf("it serves on the taken port: %s", line)
	}
	res, err := http.Get("http://" + addr + "/")
	if err != nil {
		t.Fatal(err)
	}
	page, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(page), "<title>page</title>") {
		t.Errorf("the page is %q", page)
	}
	if got, _ := os.ReadFile(ran); string(got) != "core start --workspace "+w.Root()+"\n" {
		t.Errorf("the installed mate ran with %q", got)
	}

	closeWindow.Close()
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("it ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("it outlives its window")
	}
}

// With no workspace yet mate.app gets the page that makes one: the app makes
// it, starts its core, and says where it is.
func TestAppMakesItsFirstWorkspace(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "ma") // short, for the socket's name
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	bin, ui := filepath.Join(home, "bin"), filepath.Join(home, "ui")
	place := filepath.Join(home, "workspace") // the usual place
	for _, dir := range []string{bin, ui, filepath.Join(place, ".mate")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := func(name, text string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+text+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mate, err := harnesses.Default(harness.RoleMate)
	if err != nil {
		t.Fatal(err)
	}
	script("mate", `echo "$@" >> "$HOME/ran"`)
	script(string(mate), `echo '{"loggedIn": true}'`)
	script("git", "exit 0")
	t.Setenv("HOME", home)
	t.Setenv("MATE_WORKSPACE", "")
	t.Chdir(home)
	t.Setenv("PATH", bin)
	t.Setenv("SHELL", "")
	core, err := net.Listen("unix", filepath.Join(place, ".mate", "core.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer core.Close()

	stdin, closeWindow := io.Pipe()
	out, said := io.Pipe()
	ended := make(chan error, 1)
	go func() {
		err := cmdApp([]string{"--ui", ui, "--port", "0", "--window", "--act"}, stdin, said, io.Discard)
		said.Close()
		ended <- err
	}()
	lines := bufio.NewReader(out)
	line, err := lines.ReadString('\n')
	if err != nil {
		t.Fatalf("it said %q, then ended with %v", line, <-ended)
	}
	_, rest, _ := strings.Cut(line, "http://")
	addr, _, _ := strings.Cut(rest, " ")
	setup := func(body string) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, "http://"+addr+"/api/mate/setup", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		text, _ := io.ReadAll(res.Body)
		return string(text)
	}
	if got := setup(`{"do":"check"}`); !strings.Contains(got, `"path":"~/workspace","ready":false`) {
		t.Errorf("before: %s", got)
	}
	told := make(chan string, 1)
	go func() { line, _ := lines.ReadString('\n'); told <- line }()
	if got := setup(`{"do":"workspace"}`); !strings.Contains(got, `"path":"~/workspace","ready":true`) {
		t.Errorf("after: %s", got)
	}
	w, err := store.Open(place)
	if err != nil {
		t.Fatal(err)
	}
	if got := <-told; got != "mate app workspace "+w.Root()+"\n" {
		t.Errorf("it said %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(home, "ran")); string(got) != "core start --workspace "+w.Root()+"\n" {
		t.Errorf("the installed mate ran with %q", got)
	}
	closeWindow.Close()
	if err := <-ended; err != nil {
		t.Errorf("it ended with %v", err)
	}

	// From a terminal a missing workspace is still an error.
	if err := cmdApp([]string{"--ui", ui, "--workspace", filepath.Join(home, "none")}, strings.NewReader(""), io.Discard, io.Discard); err == nil {
		t.Error("mate app served a page with no workspace")
	}
}
