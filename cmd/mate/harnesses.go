package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/nguyenngocanh94/mate/internal/harness"
	"github.com/nguyenngocanh94/mate/internal/harness/catalog"
	"github.com/nguyenngocanh94/mate/internal/plugin"
	"github.com/nguyenngocanh94/mate/internal/query"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// harnesses are the harnesses this binary launches. cmd/mate is where the
// catalog is named; every package below it is handed this registry through
// its Deps (docs/plans/harness-registry-2026-09-30.md, section 3.4).
var harnesses = catalog.Default()

// harnessChoices spells the harnesses a role may launch for a usage line:
// the role's default first, then the others in registration order, joined
// with sep. A Mate's choices are only the harnesses that can run one.
func harnessChoices(role harness.AgentRole, sep string) string {
	var names []string
	if k, err := harnesses.Default(role); err == nil {
		names = append(names, string(k))
	}
	for _, k := range harnesses.Kinds() {
		if role == harness.RoleMate && !runsMate(k) {
			continue
		}
		if len(names) == 0 || string(k) != names[0] {
			names = append(names, string(k))
		}
	}
	return strings.Join(names, sep)
}

// runsMate reports whether a registered harness can run a Mate: the rules
// `mate mate-agent start` refuses by (spawn.StartMate), a verified Hooks
// capability, because a Mate's memory and inbox rest on its hooks, and
// headless turns, because a Mate runs only on such a harness (CON-236).
func runsMate(k harness.Kind) bool {
	p, err := harnesses.Lookup(k)
	if err != nil || !p.Capabilities().Hooks.Verified() {
		return false
	}
	_, ok := p.(harness.HeadlessTurns)
	return ok
}

// pluginHarness is the dashboard's Deps.PluginHarness: nil when a Mate on
// kind can be given its plugins' MCP servers, a verified MCPConfig
// capability; otherwise that capability's Reason, or that the kind is not
// one this binary has, or no longer.
func pluginHarness(kind string) error {
	k, err := harnesses.Parse(kind)
	if errors.Is(err, harness.ErrRetired) {
		return err
	}
	if err != nil {
		return fmt.Errorf("unknown harness %q: this binary has no such harness", kind)
	}
	p, err := harnesses.Lookup(k)
	if err != nil {
		return fmt.Errorf("unknown harness %q: %v", kind, err)
	}
	if c := p.Capabilities().MCPConfig; !c.Verified() {
		return fmt.Errorf("the %s harness cannot give a Mate MCP servers: %s", k, c.Reason)
	}
	return nil
}

// workspaceDefaults are the harnesses a new workspace.yaml records: the
// registry's default for each role, so the file says what the workspace
// runs. The store fills in nothing itself.
func workspaceDefaults() store.Defaults {
	var d store.Defaults
	if k, err := harnesses.Default(harness.RoleMate); err == nil {
		d.MateHarness = string(k)
	}
	if k, err := harnesses.Default(harness.RoleCrew); err == nil {
		d.CrewHarness = string(k)
	}
	return d
}

// consoleHarnesses is the harness catalog the read model carries, so the
// Console offers and draws the harnesses this binary launches without
// naming any of them.
func consoleHarnesses() query.Harnesses {
	var out query.Harnesses
	for _, k := range harnesses.Kinds() {
		p, err := harnesses.Lookup(k)
		if err != nil {
			continue
		}
		icon := p.Info().Icon
		out.List = append(out.List, query.Harness{
			Kind: query.HarnessKind(k),
			Icon: query.HarnessIcon{Nerd: icon.Nerd, Unicode: icon.Unicode, ASCII: icon.ASCII},
			Mate: runsMate(k),
		})
	}
	if k, err := harnesses.Default(harness.RoleMate); err == nil {
		out.MateDefault = query.HarnessKind(k)
	}
	return out
}

func pluginServerConfig(kind, name string, server plugin.MCP) error {
	if err := pluginHarness(kind); err != nil {
		return err
	}
	k, err := harnesses.Parse(kind)
	if err != nil {
		return err
	}
	p, err := harnesses.Lookup(k)
	if err != nil {
		return err
	}
	_, err = p.Capabilities().MCPConfig.Impl.MCPConfig([]harness.MCPServer{{Name: name, Type: server.Type, URL: server.URL, Command: server.Command, Cwd: server.Cwd}})
	return err
}
