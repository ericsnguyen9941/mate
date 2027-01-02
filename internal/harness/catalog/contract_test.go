package catalog_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nguyenngocanh94/mate/internal/capability"
	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
)

// The contract suite (docs/plans/harness-registry-2026-09-30.md, section 4)
// runs over every harness catalog.Default() registers. A harness is
// onboarded when this suite passes for it; nothing here names one.
//
// Items 1, 2 and 4 are here: every capability declared, a launch built for each
// role, and a verified transcript read against its fixture. The live conformance run (item 5) is not
// written yet.

func eachProfile(t *testing.T, run func(t *testing.T, p harness.Profile)) {
	t.Helper()
	reg := catalog.Default()
	kinds := reg.Kinds()
	if len(kinds) == 0 {
		t.Fatal("catalog.Default() registers no harness")
	}
	for _, k := range kinds {
		p, err := reg.Lookup(k)
		if err != nil {
			t.Fatalf("Lookup(%q) of a registered kind: %v", k, err)
		}
		t.Run(string(k), func(t *testing.T) { run(t, p) })
	}
}

// declarations reads every field of Capabilities by reflection
// (capability.Declarations), so a field added to the contract is checked
// here without anyone listing it.
func declarations(t *testing.T, c harness.Capabilities) []capability.Declaration {
	t.Helper()
	decls, err := capability.Declarations(c)
	if err != nil {
		t.Fatal(err)
	}
	return decls
}

// Item 1: no capability is undeclared; Impl is set exactly when verified;
// verified rests on evidence, unsupported and unknown on a reason. The rule
// is capability.Check, which the tool catalog's suite holds its tools to.
func TestContractCapabilitiesDeclared(t *testing.T) {
	eachProfile(t, func(t *testing.T, p harness.Profile) {
		if err := capability.Check(p.Capabilities()); err != nil {
			t.Error(err)
		}
	})
}

// The required part of the contract is there, and the kind a profile reports
// is the kind it is registered under.
func TestContractRequiredParts(t *testing.T) {
	eachProfile(t, func(t *testing.T, p harness.Profile) {
		reg := catalog.Default()
		if k, err := reg.Parse(string(p.Kind())); err != nil || k != p.Kind() {
			t.Errorf("Parse(%q) = %q, %v; want the profile's own kind", p.Kind(), k, err)
		}
		info := p.Info()
		if info.Program == "" {
			t.Error("Info().Program is empty: nothing could run it")
		}
		if p.Launcher() == nil {
			t.Error("Launcher() is nil")
		}
	})
}

// Item 2: Prepare lays out each role on fixture directories and Build turns
// that into a Crew spec, and a Mate spec or a refusal that names the
// capability it lacks. Every file Prepare names lands inside the agent's cwd
// or its state directory, and one to keep out of git sits inside the cwd,
// where spawn's local exclude rule can name it. Every env key a profile
// declares points at an empty directory so no file of the operator's
// reaches the launch.
func TestContractLauncherBuildsEachRole(t *testing.T) {
	eachProfile(t, func(t *testing.T, p harness.Profile) {
		info := p.Info()
		for _, key := range info.EnvKeys {
			t.Setenv(key, t.TempDir())
		}
		ctx := context.Background()
		launch := func(role harness.AgentRole) (harness.LaunchSpec, string, error) {
			t.Helper()
			cwd, state := t.TempDir(), t.TempDir()
			// A Mate's manual is in its cwd; a Crew's brief is in its state
			// directory, outside the worktree.
			instructions := filepath.Join(state, "brief.md")
			if role == harness.RoleMate {
				instructions = filepath.Join(cwd, "AGENTS.md")
			}
			if err := os.WriteFile(instructions, []byte("you are a contract fixture\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			prep, err := p.Launcher().Prepare(ctx, harness.PrepareRequest{
				Role: role, Cwd: cwd, StateDir: state, ContextPath: instructions, Binary: "/usr/local/bin/mate",
			})
			if err != nil {
				return harness.LaunchSpec{}, cwd, err
			}
			for _, f := range prep.Files {
				inside := func(dir string) bool {
					rel, err := filepath.Rel(dir, f.Path)
					return err == nil && filepath.IsAbs(f.Path) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
				}
				if !inside(cwd) && !inside(state) {
					t.Errorf("%s: Prepare names %s, outside the cwd %s and the state directory %s", role, f.Path, cwd, state)
				}
				if f.Exclude && !inside(cwd) {
					t.Errorf("%s: %s is to be kept out of git but is not inside the cwd %s", role, f.Path, cwd)
				}
				if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f.Path, f.Data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			spec, err := p.Launcher().Build(ctx, harness.AgentSpec{
				ID: "contract-" + string(role), Role: role, Kind: p.Kind(), Cwd: cwd,
				ContextPath: prep.ContextPath, Launch: prep.Launch,
			})
			return spec, cwd, err
		}

		crew, cwd, err := launch(harness.RoleCrew)
		if err != nil {
			t.Fatalf("Crew launch: %v", err)
		}
		if !crew.Startable() || crew.Kind() != info.Program || crew.Cwd() != cwd {
			t.Errorf("Crew launch: startable %v, kind %q (want %q), cwd %q (want %q)",
				crew.Startable(), crew.Kind(), info.Program, crew.Cwd(), cwd)
		}
		if err := crew.ValidateRequiredContext(); err != nil {
			t.Errorf("Crew launch fails the runtime's own context check: %v", err)
		}

		mate, _, err := launch(harness.RoleMate)
		if err != nil {
			var missing []string
			for _, d := range declarations(t, p.Capabilities()) {
				if d.Status != harness.CapVerified && strings.Contains(err.Error(), d.Name) {
					missing = append(missing, d.Name)
				}
			}
			if len(missing) == 0 {
				t.Fatalf("Mate launch refused without naming a capability the harness lacks: %v", err)
			}
			return
		}
		if !mate.Startable() || mate.Kind() != info.Program {
			t.Errorf("Mate launch: startable %v, kind %q (want %q)", mate.Startable(), mate.Kind(), info.Program)
		}
		if err := mate.ValidateRequiredContext(); err != nil {
			t.Errorf("Mate launch fails the runtime's own context check: %v", err)
		}
	})
}

// transcriptManifest is a harness's transcript fixture and what reading it
// must give: testdata/transcript/<kind>.json.
type transcriptManifest struct {
	Fixture string `json:"fixture"`
	Version string `json:"version"`
	Turns   int    `json:"turns"`
	Usage   struct {
		Input      int64 `json:"input"`
		CacheRead  int64 `json:"cache_read"`
		CacheWrite int64 `json:"cache_write"`
		Output     int64 `json:"output"`
		Reasoning  int64 `json:"reasoning"`
	} `json:"usage"`
}

// Item 4: a verified transcript reads its fixture with no malformed record,
// and its usage turns add up to the totals the manifest records. The
// totals were summed from the turns the timeline stored before the
// transcript became a capability, so they hold the normalisation to what it
// was.
func TestContractTranscriptReadsItsFixture(t *testing.T) {
	eachProfile(t, func(t *testing.T, p harness.Profile) {
		transcript := p.Capabilities().Transcript
		if !transcript.Verified() {
			// Nothing to read; item 1 already holds it to a reason.
			return
		}
		raw, err := os.ReadFile(filepath.Join("testdata", "transcript", string(p.Kind())+".json"))
		if err != nil {
			t.Fatalf("a verified Transcript needs a fixture manifest: %v", err)
		}
		var m transcriptManifest
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("manifest: %v", err)
		}
		if !strings.Contains(transcript.Evidence.Version, m.Version) {
			t.Errorf("the fixture is from %s, the evidence names %s", m.Version, transcript.Evidence.Version)
		}
		b, err := transcript.Impl.Read(harness.TranscriptReadRequest{Path: filepath.Join("testdata", "transcript", m.Fixture)})
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if b.Malformed != nil {
			t.Errorf("the fixture has a malformed record: %+v", *b.Malformed)
		}
		var sum harness.TokenUsage
		for _, turn := range b.UsageTurns {
			sum.Input += turn.Usage.Input
			sum.CacheRead += turn.Usage.CacheRead
			sum.CacheWrite += turn.Usage.CacheWrite
			sum.Output += turn.Usage.Output
			sum.Reasoning += turn.Usage.Reasoning
		}
		want := harness.TokenUsage{Input: m.Usage.Input, CacheRead: m.Usage.CacheRead, CacheWrite: m.Usage.CacheWrite, Output: m.Usage.Output, Reasoning: m.Usage.Reasoning}
		if len(b.UsageTurns) != m.Turns || sum != want {
			t.Errorf("%d usage turns summing to %+v, want %d summing to %+v", len(b.UsageTurns), sum, m.Turns, want)
		}
	})
}

// A Mate's plugin MCP servers reach it exactly when the profile declares
// MCPConfig verified: Prepare and Build of a Mate given one server succeed,
// and otherwise both refuse with ErrMCPUnsupported rather than start the
// Mate without them. Launch behaviour and the declaration the dashboard
// reads ("harness unsupported") cannot disagree.
func TestContractMCPServersReachAMateExactlyWhenDeclared(t *testing.T) {
	eachProfile(t, func(t *testing.T, p harness.Profile) {
		for _, key := range p.Info().EnvKeys {
			t.Setenv(key, t.TempDir())
		}
		ctx := context.Background()
		servers := []harness.MCPServer{{Name: "contract-mcp", Type: "http", URL: "https://mcp.example/mcp"}}
		cwd, state := t.TempDir(), t.TempDir()
		manual := filepath.Join(cwd, "AGENTS.md")
		if err := os.WriteFile(manual, []byte("you are a contract fixture\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		mcp := p.Capabilities().MCPConfig
		prep, prepErr := p.Launcher().Prepare(ctx, harness.PrepareRequest{
			Role: harness.RoleMate, Cwd: cwd, StateDir: state, ContextPath: manual,
			Binary: "/usr/local/bin/mate", MCPServers: servers,
		})
		if !mcp.Verified() {
			if !errors.Is(prepErr, harness.ErrMCPUnsupported) {
				t.Errorf("Prepare of a Mate with an MCP server = %v, want ErrMCPUnsupported (MCPConfig is %s)", prepErr, mcp.Status)
			}
			_, err := p.Launcher().Build(ctx, harness.AgentSpec{
				ID: "contract-mate", Role: harness.RoleMate, Kind: p.Kind(), Cwd: cwd,
				ContextPath: manual, MCPServers: servers,
			})
			if !errors.Is(err, harness.ErrMCPUnsupported) {
				t.Errorf("Build of a Mate with an MCP server = %v, want ErrMCPUnsupported (MCPConfig is %s)", err, mcp.Status)
			}
			return
		}
		if prepErr != nil {
			t.Fatalf("MCPConfig is verified, but Prepare of a Mate with an MCP server failed: %v", prepErr)
		}
		if doc, err := mcp.Impl.MCPConfig(servers); err != nil || len(doc) == 0 {
			t.Errorf("MCPConfig(%v) = %q, %v; want a document", servers, doc, err)
		}
		for _, f := range prep.Files {
			if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.Path, f.Data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := p.Launcher().Build(ctx, harness.AgentSpec{
			ID: "contract-mate", Role: harness.RoleMate, Kind: p.Kind(), Cwd: cwd,
			ContextPath: prep.ContextPath, Launch: prep.Launch, MCPServers: servers,
		}); err != nil {
			t.Errorf("MCPConfig is verified, but Build of a Mate with an MCP server failed: %v", err)
		}
	})
}
