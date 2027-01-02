package main

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/nguyenngocanh94/mate/internal/coreapi"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/store"
	"github.com/nguyenngocanh94/mate/internal/ui/console"
)

// TestConsoleGalleryRendersRegisteredProjects is the end of the wire: two
// projects registered through internal/store on a real temporary directory,
// read back through query.Load, and drawn by the Console's own View - the
// same three pieces `mate console` puts together, with only the terminal
// left out.
//
// It asserts the frame contract as well as the content: View must return
// exactly h lines, or the gallery a person sees is not the one this test
// passed on.
// Not parallel: it sets MATE_ASCII in the process environment.
func TestConsoleGalleryRendersRegisteredProjects(t *testing.T) {
	root := t.TempDir()
	ws, err := store.Init(root, workspaceDefaults())
	if err != nil {
		t.Fatalf("init workspace: %v", err)
	}
	for _, name := range []string{"shop", "blog"} {
		if err := os.MkdirAll(filepath.Join(root, name, name, ".git"), 0o755); err != nil {
			t.Fatalf("create repo %s: %v", name, err)
		}
		if err := ws.AddProject(name, store.ProjectConfig{Repos: []store.RepoConfig{{Path: name + "/" + name}}}); err != nil {
			t.Fatalf("add project %s: %v", name, err)
		}
	}

	load := func(ctx context.Context) (query.Snapshot, error) {
		return query.Load(ctx, ws, consoleHarnesses(), nil)
	}
	// New picks the glyph set from the locale, and the assertions spell the
	// Unicode arrow; force that set so a shell without UTF-8 draws the same.
	t.Setenv("MATE_ASCII", "0")
	m := console.New(load, nil)
	// The Console is the left ~20% of the captain's terminal: 40 columns.
	model, _ := m.Update(tea.WindowSizeMsg{Width: 40, Height: 36})
	model, _ = model.Update(m.Init()())
	frame := model.View()

	if got := len(strings.Split(frame, "\n")); got != 36 {
		t.Fatalf("frame has %d lines, want 36:\n%s", got, frame)
	}
	for _, want := range []string{"shop", "blog", "!2", "→ next pane"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("gallery does not show %q:\n%s", want, frame)
		}
	}
	// Neither project has a Mate yet, and the gallery must say so rather
	// than leaving the Mate's status blank.
	if strings.Count(frame, "no mate") != 3 {
		t.Fatalf("want both rows and the selected project's detail to say no mate:\n%s", frame)
	}
}

// TestConsoleHarnessPickerOffersOnlyAMateHarness is the picker on the real
// wire: a workspace whose workspace.yaml says `mate_harness: codex`, read
// through query.Load, opens the create-a-Mate picker without codex, which
// cannot run a Mate (CON-236), so Enter alone creates a Claude Mate.
func TestConsoleHarnessPickerOffersOnlyAMateHarness(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ws, err := store.Init(root, workspaceDefaults())
	if err != nil {
		t.Fatalf("init workspace: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "shop", "shop", ".git"), 0o755); err != nil {
		t.Fatalf("create repo: %v", err)
	}
	if err := ws.AddProject("shop", store.ProjectConfig{Repos: []store.RepoConfig{{Path: "shop/shop"}}}); err != nil {
		t.Fatalf("add project: %v", err)
	}
	raw, err := os.ReadFile(ws.WorkspaceFile())
	if err != nil {
		t.Fatalf("read workspace.yaml: %v", err)
	}
	edited := strings.Replace(string(raw), "mate_harness: claude", "mate_harness: codex", 1)
	if edited == string(raw) {
		t.Fatalf("setup: workspace.yaml has no mate_harness line to edit:\n%s", raw)
	}
	if err := os.WriteFile(ws.WorkspaceFile(), []byte(edited), 0o644); err != nil {
		t.Fatalf("write workspace.yaml: %v", err)
	}

	var got []coreapi.ActionRequest
	load := func(ctx context.Context) (query.Snapshot, error) {
		return query.Load(ctx, ws, consoleHarnesses(), nil)
	}
	act := func(_ context.Context, req coreapi.ActionRequest) (string, error) {
		got = append(got, req)
		return "ok", nil
	}
	var model tea.Model = console.New(load, act)
	step := func(msg tea.Msg) tea.Cmd {
		t.Helper()
		var cmd tea.Cmd
		model, cmd = model.Update(msg)
		return cmd
	}
	step(tea.WindowSizeMsg{Width: 40, Height: 36})
	step(model.Init()())
	step(tea.KeyMsg{Type: tea.KeyEnter})                     // into shop; its Mate row
	step(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")}) // create: the harness picker
	frame := model.View()
	if strings.Contains(frame, "codex") || !strings.Contains(frame, "claude") {
		t.Fatalf("picker offers codex or no claude; want claude alone:\n%s", frame)
	}
	cmd := step(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("Enter on the picker dispatched nothing:\n%s", model.View())
	}
	cmd()
	if len(got) != 1 || got[0].Harness != query.HarnessKind("claude") {
		t.Fatalf("requests = %+v, want one create carrying claude", got)
	}
}

// TestConsoleRefusesANonTerminal: `mate console <dir> > file` must refuse with a
// usage error instead of starting Bubble Tea against a pipe.
func TestConsoleRefusesANonTerminal(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if _, err := store.Init(root, workspaceDefaults()); err != nil {
		t.Fatalf("init workspace: %v", err)
	}
	var stdout, stderr bytes.Buffer
	code := testCLI().mainRun([]string{"console", root}, &stdout, &stderr)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2 for a usage refusal; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "needs a real terminal") {
		t.Fatalf("stderr = %q, want it to say a terminal is required", stderr.String())
	}
}

// Every command takes the live dependencies from baseDeps.
func TestOnlyBaseDepsBuildsTheLiveDeps(t *testing.T) {
	t.Parallel()
	for fn, calls := range callersOf(t) {
		if calls["spawn.LiveDeps"] && fn != "baseDeps" {
			t.Errorf("%s builds spawn.LiveDeps directly; go through baseDeps", fn)
		}
	}
}

// The console is a client of the core (CON-214): it opens through
// openConsole - the console lock, then the core's socket - and runs no
// engine, loop, timeline, server or notification of its own. A quit in the
// middle of an action neither cancels nor waits for it: the core runs it.
func TestRunConsoleIsAClientOfTheCore(t *testing.T) {
	t.Parallel()
	calls := callersOf(t)["runConsole"]
	for _, want := range []string{"openConsole", "boundedLoad", "consoleLoad", "sayAbandoned"} {
		if !calls[want] {
			t.Errorf("runConsole does not call %s", want)
		}
	}
	for _, engine := range []string{"core.New", "core.Lock", "engineOptions", "consoleDashboard",
		"core.NativeNotifier", "baseDeps", "consoleNoticeClient", "engineWatcher", "consoleWatcherWithTimeline",
		"consolePilot", "consoleAutoPilot", "spawn.MateOutbox", "db.Open", "quitAbandoned", "waitAbandoned"} {
		if calls[engine] {
			t.Errorf("runConsole calls %s; the core runs the engine", engine)
		}
	}
	for call := range calls {
		if strings.HasSuffix(call, ".Start") || strings.HasSuffix(call, ".Stop") {
			t.Errorf("runConsole calls %s; the console starts and stops nothing of the core's", call)
		}
	}
	// CON-214's grep of the console's files for the engine's constructor:
	// no console file builds an engine, its tests included since CON-232
	// (they build theirs through testEngine). The word is put together so
	// that this file does not match the grep itself.
	newEngine := "core.New" + "("
	files, err := filepath.Glob("console*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), newEngine) {
			t.Errorf("%s builds an engine", name)
		}
	}
}

// callersOf maps each function in this package's non-test files to the
// package-level calls it makes, as "pkg.Name" or "Name".
func callersOf(t *testing.T) map[string]map[string]bool {
	t.Helper()
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			calls := map[string]bool{}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				switch f := call.Fun.(type) {
				case *ast.Ident:
					calls[f.Name] = true
				case *ast.SelectorExpr:
					if x, ok := f.X.(*ast.Ident); ok {
						calls[x.Name+"."+f.Sel.Name] = true
					}
				}
				return true
			})
			out[fn.Name.Name] = calls
		}
	}
	return out
}
