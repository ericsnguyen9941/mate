package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nguyenngocanh94/mate/internal/harness"
)

const (
	// ClaudeSettingsFile is the name of the settings file a Claude launch
	// passes with --settings: `<mate>/.claude/settings.json` for a Mate,
	// `crews/<id>/settings.json` for a Crew.
	ClaudeSettingsFile = "settings.json"
)

// ClaudeSettingsPath is the settings file a Claude Mate in mateDir launches
// with.
func ClaudeSettingsPath(mateDir string) string {
	return filepath.Join(mateDir, Claude{}.Info().ConfigDir, ClaudeSettingsFile)
}

// AutoMemoryKey is the Claude Code setting that turns its auto-memory off
// for one session when false. Measured 2026-09-24 on Claude Code 2.1.281 in a
// Herdr 0.8.2 pane (docs/mvp.md section 7, task 35): with it false - in a
// file passed with --settings, whether or not that file is also the cwd's
// `.claude/settings.json` - Claude neither loads an existing
// `~/.claude/projects/<slug>/memory/MEMORY.md` nor writes to that directory
// when told to remember something; with it absent it does both.
// CLAUDE_CODE_DISABLE_AUTO_MEMORY=1 in the pane does the same, but a Mate's
// pane only takes env on its workspace's first create, so the setting is the
// one mechanism that reaches every Mate and every Crew.
const AutoMemoryKey = "autoMemoryEnabled"

// ClaudeSettings builds `.claude/settings.json` for a Mate: the two hooks
// that let `sent.log` capture the conversation and let the app know when the
// user is back (docs/mvp.md task 08), and auto-memory off, because the
// Mate's memory is `mate/memory.md` and nothing else (docs/mvp.md M8, B6).
// It is a pure function of the mate binary path, so it can be
// golden-tested without touching Herdr or the filesystem, and both a Mate
// launch and its tests build the same file this way.
//
// UserPromptSubmit invokes `mate hook mate-prompt`; Stop invokes `mate
// hook mate-stop`. Both read the hook's JSON payload from their own stdin,
// which Claude Code always supplies, so no `--` argument or extra flag is
// needed here.
//
// SessionStart invokes `mate hook mate-session` (docs/mvp.md task 37,
// B2): one hook with no matcher, which Claude Code 2.1.281 fires once each
// for startup, clear, compact and resume in a Herdr pane, its stdout reaching
// the model before the next turn (task 35, A2). It prints `mate recall`.
func ClaudeSettings(binary string) ([]byte, error) {
	settings := map[string]any{
		AutoMemoryKey: false,
		"hooks": map[string]any{
			"UserPromptSubmit": []any{hookMatcher(binary, "hook", "mate-prompt")},
			"Stop":             []any{hookMatcher(binary, "hook", "mate-stop")},
			"SessionStart":     []any{hookMatcher(binary, "hook", harness.SessionHookName)},
		},
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

const (
	// ClaudeSessionHookMaxBytes: Claude Code 2.1.281 replaces any hook
	// output over 10,000 characters, plain stdout and JSON
	// additionalContext alike, with a file path and a 2 KB preview, so the
	// model never reads the rest. A byte bound is a character bound from
	// above (UTF-8 never spends fewer bytes than UTF-16 code units), and
	// the margin keeps the cut notice inside it.
	ClaudeSessionHookMaxBytes = 9500
)

// hookMatcher builds one entry of a Claude Code hook array: an unconditional
// matcher (no "matcher" key) running a single command hook.
func hookMatcher(binary string, args ...string) map[string]any {
	command := harness.ShellQuote(binary)
	for _, a := range args {
		command += " " + a
	}
	return map[string]any{
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": command,
			},
		},
	}
}

// EnsureSessionHook adds mate's SessionStart hook to an existing settings
// file that has none, keeping every other key and every SessionStart entry
// already there (the captain's own included). A file that already runs
// `hook mate-session` from any SessionStart entry is left byte for byte
// (changed is false). This is the path EnsureAutoMemoryOff took for task 35,
// so a Mate directory made before task 37 gets its digest at the next start.
func EnsureSessionHook(data []byte, binary string) (out []byte, changed bool, err error) {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, false, fmt.Errorf("claude settings are not a JSON object: %w", err)
	}
	if settings == nil {
		settings = map[string]json.RawMessage{}
	}
	hooks := map[string]json.RawMessage{}
	if raw, ok := settings["hooks"]; ok {
		if err := json.Unmarshal(raw, &hooks); err != nil || hooks == nil {
			return nil, false, fmt.Errorf("claude settings: \"hooks\" is not a JSON object")
		}
	}
	var entries []json.RawMessage
	if raw, ok := hooks["SessionStart"]; ok {
		if err := json.Unmarshal(raw, &entries); err != nil {
			return nil, false, fmt.Errorf("claude settings: hooks.SessionStart is not a JSON array")
		}
	}
	for _, entry := range entries {
		var matcher struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		}
		if json.Unmarshal(entry, &matcher) != nil {
			continue
		}
		for _, h := range matcher.Hooks {
			if strings.HasSuffix(strings.TrimSpace(h.Command), " hook "+harness.SessionHookName) {
				return data, false, nil
			}
		}
	}
	ours, err := json.Marshal(hookMatcher(binary, "hook", harness.SessionHookName))
	if err != nil {
		return nil, false, err
	}
	entries = append(entries, ours)
	if hooks["SessionStart"], err = json.Marshal(entries); err != nil {
		return nil, false, err
	}
	if settings["hooks"], err = json.Marshal(hooks); err != nil {
		return nil, false, err
	}
	out, err = json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

// CrewInheritedSettings are the keys of the captain's own settings.json
// (the config dir's, `~/.claude` or CLAUDE_CONFIG_DIR) that a Crew's
// settings file carries over. A Crew launches with --setting-sources
// project, which drops the user settings file and with it these two:
// apiKeyHelper and env (ANTHROPIC_BASE_URL, ANTHROPIC_DEFAULT_*) are how the
// captain routes Claude through a proxy or another account, and without them
// a Crew falls back to the keychain login straight to api.anthropic.com
// (docs/evidence/claude-mcp-probe-2026-10-12.md, "Phát hiện phụ 2"). A file
// passed with --settings still loads under that flag, apiKeyHelper and env
// included (docs/evidence/crew-setting-sources-2026-10-14.md), so copying
// them keeps every Crew, and every Mate (EnsureCaptainSettings), on the
// captain's auth path while the rest of the user settings - hooks, plugins,
// skills - stays out. skipDangerousModePermissionPrompt is where Claude
// saves the captain's own "Yes, I accept" on the Bypass Permissions screen;
// since Claude Code 2.1.325 that choice is read only from the settings
// sources a launch loads, so without it every Crew stops on that screen.
// It is carried over only when the captain accepted it, never set by mate.
var CrewInheritedSettings = []string{"apiKeyHelper", "env", "skipDangerousModePermissionPrompt"}

// CrewDeniedTools are the built-in Claude Code tools a Crew's settings file
// denies outright (`permissions.deny`). A bare tool name in deny takes the
// tool out of the model's tool list, schema included, under
// --dangerously-skip-permissions too. Measured on hellovietnam 2026-10-15
// (CON-70): the default tool set was ~29k of a Crew's 63k baseline, Workflow
// alone ~8k, DesignSync 3k, Monitor 3k, and no Crew there used any of these.
// They are orchestration, scheduling, UI and session tools: a Crew is driven
// by its Mate through the pane, so asking the user, planning modes,
// worktrees, cron, notifications and messaging other agents are the Mate's.
// Agent stays (a project's AGENTS.md may require a reviewer subagent), and
// so do Bash, Read, Write, Edit, Glob, Grep, Skill, WebFetch, WebSearch,
// TodoWrite and TaskStop. A name this Claude version does not have is
// ignored.
var CrewDeniedTools = []string{
	"Workflow", "DesignSync", "Monitor",
	"CronCreate", "CronDelete", "CronList", "ScheduleWakeup",
	"PushNotification", "SendMessage", "ListAgents", "RemoteTrigger",
	"AskUserQuestion", "EnterPlanMode", "ExitPlanMode",
	"EnterWorktree", "ExitWorktree", "NotebookEdit",
	"Artifact", "ArtifactComments", "ArtifactData",
	"SendFeedback", "ShareOnboardingGuide", "EndConversation",
}

// CrewClaudeSettings is the settings file a Claude Crew launches with. It
// wires no hooks (the Mate's hooks are the Mate's) and turns auto-memory off
// for the same reason as the Mate's: what a Crew should know is in its brief,
// and what it learns goes back through its report and the Mate, never into a
// per-machine directory outside the workspace. It denies CrewDeniedTools.
// user is the captain's
// settings.json, or nil when there is none; only CrewInheritedSettings are
// taken from it.
func CrewClaudeSettings(user []byte) ([]byte, error) {
	settings := map[string]any{
		AutoMemoryKey: false,
		"permissions": map[string]any{"deny": CrewDeniedTools},
	}
	if len(user) > 0 {
		var all map[string]json.RawMessage
		if err := json.Unmarshal(user, &all); err != nil {
			return nil, fmt.Errorf("claude settings are not a JSON object: %w", err)
		}
		for _, key := range CrewInheritedSettings {
			if raw, ok := all[key]; ok {
				settings[key] = raw
			}
		}
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// EnsureCaptainSettings sets each CrewInheritedSettings key the captain's
// settings.json (user) has to the captain's value in a Mate's existing
// settings file, keeping every other key. A Mate launches with
// --setting-sources project too (M15), so without this it would leave the
// captain's proxy as a Crew would. A key the captain does not set is left as
// the file has it, so a Mate-only value the captain wrote there survives;
// nothing to change returns data byte for byte (changed is false).
func EnsureCaptainSettings(data, user []byte) (out []byte, changed bool, err error) {
	if len(user) == 0 {
		return data, false, nil
	}
	var captain map[string]json.RawMessage
	if err := json.Unmarshal(user, &captain); err != nil {
		return nil, false, fmt.Errorf("claude settings are not a JSON object: %w", err)
	}
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, false, fmt.Errorf("claude settings are not a JSON object: %w", err)
	}
	if settings == nil {
		settings = map[string]json.RawMessage{}
	}
	for _, key := range CrewInheritedSettings {
		raw, ok := captain[key]
		if !ok || jsonEqual(settings[key], raw) {
			continue
		}
		settings[key] = raw
		changed = true
	}
	if !changed {
		return data, false, nil
	}
	out, err = json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

// jsonEqual reports whether two JSON values are the same value, whatever
// their spacing.
func jsonEqual(a, b json.RawMessage) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return string(ja) == string(jb)
}

// ClaudeProxySettingsFile is the captain's proxy profile beside
// settings.json in the config dir: what `claude --settings
// ~/.claude/proxy-settings.json` (the captain's `claudeproxy`) adds to a
// plain `claude`. The captain keeps apiKeyHelper and env there so a plain
// `claude` runs on their subscription, while every Mate and Crew mate
// launches goes through the proxy (2026-12-16).
const ClaudeProxySettingsFile = "proxy-settings.json"

// captainSettings reads settings.json of the config dir a launch uses, with
// the top-level keys of proxy-settings.json beside it laid over it, as
// --settings lays that file over the user settings; nil when neither
// exists. The path returned names the file a parse error came from.
func captainSettings(configDir string) ([]byte, string, error) {
	dir, err := EffectiveClaudeConfigDir(configDir)
	if err != nil {
		return nil, "", err
	}
	path := filepath.Join(dir, ClaudeSettingsFile)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		data, err = nil, nil
	}
	if err != nil {
		return nil, path, err
	}
	proxyPath := filepath.Join(dir, ClaudeProxySettingsFile)
	proxy, err := os.ReadFile(proxyPath)
	if os.IsNotExist(err) {
		return data, path, nil
	}
	if err != nil {
		return nil, proxyPath, err
	}
	merged := map[string]json.RawMessage{}
	if len(data) > 0 {
		if err := json.Unmarshal(data, &merged); err != nil {
			return nil, path, fmt.Errorf("%s: claude settings are not a JSON object: %w", path, err)
		}
		if merged == nil {
			merged = map[string]json.RawMessage{}
		}
	}
	var over map[string]json.RawMessage
	if err := json.Unmarshal(proxy, &over); err != nil {
		return nil, proxyPath, fmt.Errorf("%s: claude settings are not a JSON object: %w", proxyPath, err)
	}
	for k, v := range over {
		merged[k] = v
	}
	out, err := json.Marshal(merged)
	if err != nil {
		return nil, proxyPath, err
	}
	return out, proxyPath, nil
}

// EnsureAutoMemoryOff adds `"autoMemoryEnabled": false` to an existing
// settings file that does not set the key, keeping every other key. A file
// that already sets it, either way, is the captain's decision and is left
// byte for byte (changed is false). The result is re-indented JSON; key
// order is not preserved, content is.
func EnsureAutoMemoryOff(data []byte) (out []byte, changed bool, err error) {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, false, fmt.Errorf("claude settings are not a JSON object: %w", err)
	}
	if settings == nil {
		settings = map[string]json.RawMessage{}
	}
	if _, ok := settings[AutoMemoryKey]; ok {
		return data, false, nil
	}
	settings[AutoMemoryKey] = json.RawMessage("false")
	out, err = json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

// RepointHooks rewrites the mate binary of every mate hook in an existing
// settings file whose binary no longer exists (exists reports it), keeping
// every other key and every hook that is not mate's. It is what a workspace
// copied to another machine needs: the file holds the old machine's absolute
// path. A hook whose binary exists, however it differs from binary, is left
// alone, and so is a file with nothing to repoint (changed is false).
func RepointHooks(data []byte, binary string, exists func(string) bool) (out []byte, changed bool, err error) {
	var settings map[string]json.RawMessage
	if err := json.Unmarshal(data, &settings); err != nil {
		return nil, false, fmt.Errorf("claude settings are not a JSON object: %w", err)
	}
	raw, ok := settings["hooks"]
	if !ok {
		return data, false, nil
	}
	var hooks map[string]any
	if err := json.Unmarshal(raw, &hooks); err != nil || hooks == nil {
		return nil, false, fmt.Errorf("claude settings: \"hooks\" is not a JSON object")
	}
	for _, entries := range hooks {
		list, _ := entries.([]any)
		for _, entry := range list {
			matcher, _ := entry.(map[string]any)
			inner, _ := matcher["hooks"].([]any)
			for _, h := range inner {
				hook, _ := h.(map[string]any)
				command, _ := hook["command"].(string)
				old, rest, ok := splitMateHook(command)
				if !ok || old == binary || exists(old) {
					continue
				}
				hook["command"] = harness.ShellQuote(binary) + rest
				changed = true
			}
		}
	}
	if !changed {
		return data, false, nil
	}
	if settings["hooks"], err = json.Marshal(hooks); err != nil {
		return nil, false, err
	}
	out, err = json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

// splitMateHook takes a hook command apart when it is one mate wrote:
// a shell-quoted binary path (harness.ShellQuote) followed by " hook <name>".
// rest is everything after the quoted path.
func splitMateHook(command string) (binary, rest string, ok bool) {
	command = strings.TrimSpace(command)
	if !strings.HasPrefix(command, "'") {
		return "", "", false
	}
	var b strings.Builder
	i := 1
	for i < len(command) {
		switch {
		case strings.HasPrefix(command[i:], `'\''`):
			b.WriteByte('\'')
			i += 4
		case command[i] == '\'':
			rest = command[i+1:]
			if !strings.HasPrefix(rest, " hook ") {
				return "", "", false
			}
			return b.String(), rest, true
		default:
			b.WriteByte(command[i])
			i++
		}
	}
	return "", "", false
}
