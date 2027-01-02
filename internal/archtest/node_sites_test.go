package archtest

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// nodeSites are the files that may ask which machine a crew runs on. A crew's
// life goes through spawn's crewPlace and what is said to it through
// spawn.TellNode or NodeCLI; the other files only read, and say here why the
// local answer would be wrong. A new site is a place where a missed branch
// takes a crew on a node for a dead or free one, so prefer the two above to a
// new line here.
var nodeSites = map[string]string{
	"cmd/mate/app.go":                  "this machine's files and compaction threshold are not that crew's",
	"cmd/mate/console_stage.go":        "the stage has no pane to show",
	"cmd/mate/node.go":                 "the commands about nodes",
	"cmd/mate/peek_follow.go":          "the log it follows is on the node",
	"internal/autopilot/budget.go":     "the node's core enforces the budget",
	"internal/core/act_force.go":       "a crew there is on even with no agent of its own here",
	"internal/core/assemble.go":        "tokens are in the node's database",
	"internal/dashboard/read.go":       "tokens are in the node's database",
	"internal/node/loop.go":            "the hub's streams",
	"internal/node/mirror.go":          "the hub's copy",
	"internal/query/load.go":           "says where the crew runs instead of its pane",
	"internal/spawn/crew.go":           "refuses an id in use on a node",
	"internal/spawn/crew_node.go":      "the node's crewPlace",
	"internal/spawn/crew_relaunch.go":  "picks the crewPlace",
	"internal/spawn/crew_stop.go":      "picks the crewPlace; keeps the key at close; ListCrews",
	"internal/spawn/merge.go":          "picks the crewPlace",
	"internal/spawn/project_remove.go": "nothing here can say the crew is gone",
	"internal/store/node.go":           "declares the key",
	"internal/timeline/noturn.go":      "the transcript is on the node",
	"internal/usage/why/why.go":        "tokens are in the node's database",
}

var nodeSite = regexp.MustCompile(`\bMetaNode\b|\bnode\.OpenOn\(`)

func TestOnlyKnownFilesAskWhichMachineACrewRunsOn(t *testing.T) {
	var found []string
	for _, dir := range scanned {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			data, err := os.ReadFile(path)
			if err != nil || !nodeSite.Match(data) {
				return err
			}
			rel, err := filepath.Rel(root, path)
			found = append(found, filepath.ToSlash(rel))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range found {
		if nodeSites[path] == "" {
			t.Errorf("%s asks which machine a crew runs on: go through spawn's crewPlace, TellNode or NodeCLI, or add it to nodeSites with the reason", path)
		}
	}
	for path := range nodeSites {
		if !slices.Contains(found, path) {
			t.Errorf("nodeSites lists %s, which no longer asks: drop it", path)
		}
	}
}
