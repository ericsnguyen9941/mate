# Claude Code startup screens

Codex's are in `internal/harness/codex/testdata/startup`.

Captured 2026-09-14 through `herdr agent read <name> --source recent-unwrapped --lines 40`
against Herdr 0.8.2 panes in an isolated lab session, with isolated `CODEX_HOME` /
`CLAUDE_CONFIG_DIR` (the operator's real account files were never written).
The scratch repository paths inside the captures are the lab's, not a real project's.

- `claude-2.1.270-trust-dialog.txt` - Claude Code 2.1.270 directory-trust dialog. The
  cursor is on **No, exit** by default: a blind Enter exits the agent.
- `claude-2.1.270-ready.txt` - the same pane a few seconds after `down`, `enter`.

Synthesized from the captures above (the highlight marker moved by hand, nothing else
changed) so the selection check has a negative and a positive case:

- `claude-2.1.270-trust-dialog-accept-selected.txt` - what `down` produced live
  (the marker on **Yes, I trust this folder**), re-derived from the capture.

Captured 2026-09-25 the same way, against Claude Code 2.1.282 (auto-updated that
morning), in a Mate directory of a scratch workspace. Unlike the lab captures above it
ran with the operator's own Claude config, so its status line and plan name are theirs:

- `claude-2.1.282-ready.txt` - the empty composer. 2.1.282 draws a dim suggestion in
  it, `❯` NBSP `Try "edit <filepath> to..."`, where 2.1.270 drew `❯` NBSP alone; the
  suggestion's wording changes between launches (`Try "refactor <filepath>"` was also
  seen). Before the classifier knew this shape every Claude Mate start timed out with
  `startup screen not recognised`.

Captured 2026-10-06 through `herdr pane read`, against Claude Code 2.1.285, from a Mate
launch whose `~/.claude/settings.json` had never accepted Bypass Permissions mode
(the shell's long command line rejoined onto one row, nothing else changed):

- `claude-2.1.285-bypass-dialog.txt` - the one-time "Bypass Permissions mode" acceptance
  that `--dangerously-skip-permissions` raises until `skipDangerousModePermissionPrompt`
  is saved. The cursor is on **No, exit**. Before the classifier knew it every Claude
  Mate start sat on it for the full readiness budget and failed with
  `startup screen not recognised`.

Captured 2026-12-30 through `herdr pane read --source recent-unwrapped`, against Claude
Code 2.1.358 on a machine that had never run a Crew, in a scratch linked worktree and a
scratch plain directory (the shell prompt line replaced, nothing else changed):

- `claude-2.1.358-trust-repository.txt` - the directory-trust dialog inside a git
  repository: new question, **Yes, I trust this repository**, lower-case footer. It names
  the primary checkout, then the worktree it was opened from. The cursor is on
  **No, exit**. Before the classifier knew it every Crew in a repository Claude had not
  trusted failed with `startup screen not recognised`.
- `claude-2.1.358-trust-repository-accept-selected.txt` - the same pane after `down`.
- `claude-2.1.358-trust-folder.txt` - the same dialog outside a git repository.
- `claude-2.1.358-bypass-dialog.txt` - the Bypass Permissions acceptance, which follows
  the trust dialog; as 2.1.285 but for the lower-case footer. Named, never answered.

Captured 2026-12-30 the same way, against Claude Code 2.1.352, which draws 2.1.270's
question over the lower-case footer and, between the question and the options, lists what
the folder's settings configure. None of these was confirmed: each pane was left with
`esc`. In every one the cursor opens on **No, exit**:

- `claude-2.1.352-trust-folder-and-repository.txt` - the directory-trust dialog in a linked
  worktree: **Yes, I trust this folder and its repository**, and above the options the
  repository's path and what a yes covers. A folder inside a repository draws the same.
  Before the classifier knew it every Crew in a repository Claude had not trusted failed
  with `startup screen not recognised`.
- `claude-2.1.352-trust-folder-and-repository-accept-selected.txt` - the same pane after
  `down`.
- `claude-2.1.352-trust-folder-and-repository-configured.txt` - the same dialog in a
  repository whose `.claude/settings.json` has hooks, `env`, 32 allowed tools (Claude names
  eight, then "and 24 more") and two added directories, with an `.mcp.json`, a skill and an
  agent. The question is 18 non-empty lines above the options, against 7 without them.
- `claude-2.1.352-trust-folder-and-repository-configured-80-columns.txt` - the same in a
  pane 80 columns wide instead of 120: 23 lines. Claude breaks the text into rows itself, so
  `recent-unwrapped` does not join them. At 70 columns the question itself is broken in two
  and is not recognised, as 2.1.270's would not be.
- `claude-2.1.352-trust-folder.txt` - the same dialog outside a git repository: **Yes, I
  trust this folder**, no repository text. The root of a primary checkout draws the same.
- `claude-2.1.352-trust-folder-accept-selected.txt` - the same pane after `down`.
- `claude-2.1.352-trust-folder-mate.txt` - the same dialog in a Mate's directory, launched
  with its `--settings`: 10 lines. A pane-mode Mate failed on it as the Crews did.

2.1.358 draws its short dialogs unchanged in that repository and in that Mate's directory
(looked at the same day, not kept).
