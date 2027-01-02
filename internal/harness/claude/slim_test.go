package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestASessionThatCarriesEveryToolIsCompacted(t *testing.T) {
	config := t.TempDir()
	t.Setenv(ClaudeConfigDirEnv, config)
	sent := func(n int, rest string) string {
		tools := []string{`{"name":"Bash"}`}
		for i := range n {
			tools = append(tools, fmt.Sprintf(`{"name":"mcp__big__t%d","description":%q%s}`, i, strings.Repeat("x", 1000), rest))
		}
		return `{"type":"api-request-shape","sessionId":"s","shape":{"system":[],"tools":[` + strings.Join(tools, ",") + `]}}`
	}
	said := `{"type":"user","message":{"content":"\"type\":\"api-request-shape\""}}`
	compacted := `{"parentUuid":null,"type":"system","subtype":"compact_boundary","content":"Conversation compacted"}`
	for name, c := range map[string]struct {
		lines []string
		want  string
	}{
		"every tool in full":      {[]string{sent(160, ""), said}, "/compact"},
		"compacted, then again":   {[]string{sent(160, ""), compacted, sent(160, "")}, "/compact"},
		"compacted since":         {[]string{sent(160, ""), compacted, said}, ""},
		"deferred since":          {[]string{sent(160, ""), compacted, sent(160, `,"defer_loading":true`)}, ""},
		"a server of a few tools": {[]string{sent(5, "")}, ""},
		"nothing said of it":      {[]string{said}, ""},
	} {
		path := ClaudeTranscriptPath(filepath.Join(config, "projects"), "/work/mate", "s")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Join(c.lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := (claudeSessions{}).Slim("/work/mate", "s"); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if got := (claudeSessions{}).Slim("/work/mate", "gone"); got != "" {
		t.Errorf("with no transcript: %q", got)
	}
}
