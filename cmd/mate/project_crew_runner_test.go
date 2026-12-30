package main

import (
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/store"
)

// `mate project crew-runner` prints the setting, herdr when project.yaml
// says nothing, records herdr or direct, refuses anything else, and says so
// when the file holds a value nobody knows.
func TestProjectCrewRunnerRecordsTheCaptainsChoice(t *testing.T) {
	t.Parallel()
	w := wakeFixture(t)
	code, out, errOut := runMate(t, "project", "crew-runner", "shop", "--workspace", w.Root())
	if code != 0 || !strings.HasPrefix(out, "crew runner: herdr - ") || errOut != "" {
		t.Fatalf("unset: exit %d, %q, %q", code, out, errOut)
	}
	code, out, _ = runMate(t, "project", "crew-runner", "shop", "direct", "--workspace", w.Root())
	if code != 0 || !strings.HasPrefix(out, "crew runner: direct - ") {
		t.Fatalf("direct: exit %d, %q", code, out)
	}
	if cfg, err := w.LoadProject("shop"); err != nil || cfg.CrewRunner != store.CrewRunnerDirect {
		t.Fatalf("project.yaml crew_runner = %q, %v; want direct", cfg.CrewRunner, err)
	}
	if code, _, _ = runMate(t, "project", "crew-runner", "shop", "tmux", "--workspace", w.Root()); code == 0 {
		t.Fatal("a value other than herdr or direct was accepted")
	}
	cfg, err := w.LoadProject("shop")
	if err != nil || cfg.CrewRunner != store.CrewRunnerDirect {
		t.Fatalf("a refused value changed the setting to %q, %v", cfg.CrewRunner, err)
	}
	cfg.CrewRunner = "tmux"
	if err := w.SaveProject("shop", cfg); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runMate(t, "project", "crew-runner", "shop", "--workspace", w.Root())
	if code != 0 || !strings.HasPrefix(out, "crew runner: herdr - ") || !strings.Contains(errOut, `"tmux"`) {
		t.Fatalf("unknown value: exit %d, %q, %q", code, out, errOut)
	}
}
