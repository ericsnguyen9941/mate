package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
)

// heavyTools is how many bytes of MCP tools in a session are worth a
// compaction: about 15k tokens.
const heavyTools = 50_000

// Slim implements harness.SessionSlimmer. Claude Code goes on sending a
// resumed session every MCP tool it was once sent in full, also when the
// launch has ToolSearch since; what follows a compaction starts from the
// launch (measured on 2.1.352, docs/evidence/claude-mcp-probe-2026-10-12.md).
// The transcript says what was sent last. One that does not, or cannot be
// read, needs nothing.
func (claudeSessions) Slim(cwd, id string) string {
	root, err := ClaudeProjectsDir()
	if err != nil || id == "" {
		return ""
	}
	f, err := os.Open(ClaudeTranscriptPath(root, cwd, id))
	if err != nil {
		return ""
	}
	defer f.Close()
	heavy := false
	for in := bufio.NewReaderSize(f, 1<<16); ; {
		line, err := in.ReadBytes('\n')
		switch head := line[:min(len(line), 400)]; {
		case bytes.Contains(head, []byte(`"subtype":"compact_boundary"`)):
			heavy = false
		case bytes.Contains(head, []byte(`"type":"api-request-shape"`)):
			heavy = inlineTools(line) >= heavyTools
		}
		if err != nil {
			if heavy && err == io.EOF {
				return "/compact"
			}
			return ""
		}
	}
}

// inlineTools is how many bytes of MCP tools a request had in full.
func inlineTools(line []byte) int {
	var r struct {
		Shape struct {
			Tools []json.RawMessage `json:"tools"`
		} `json:"shape"`
	}
	if json.Unmarshal(line, &r) != nil {
		return 0
	}
	size := 0
	for _, raw := range r.Shape.Tools {
		var tool struct {
			Name  string `json:"name"`
			Defer bool   `json:"defer_loading"`
		}
		if json.Unmarshal(raw, &tool) == nil && strings.HasPrefix(tool.Name, "mcp__") && !tool.Defer {
			size += len(raw)
		}
	}
	return size
}
