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
