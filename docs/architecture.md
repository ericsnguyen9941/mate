# Architecture

What mate is made of once the fourth wave of the core split
(`refactor/con-203-wave-4`, 42c6571, 2026-11-05) is on `main`. Domain terms
(Mate, Crew, outbox, hand-back...) are defined in
[GLOSSARY.md](../GLOSSARY.md). `docs/mvp.md` is the history of how this came
to be; this file is the current map. Installing and building:
[install.md](install.md).

mate is splitting its core into a process of its own (CON-203). Done so far:
`internal/coreapi` (CON-206); the engine in `internal/core` (CON-207) with the
shared snapshot, Office/City and notifications (CON-208), the one entry
for every UI's actions (CON-209), a stop within one fixed bound
(CON-210), `mate core run` with `core.lock` (CON-211), and its clients'
API on `.mate/core.sock` with `internal/coreclient` (CON-212); the Mate's
and the Project's actions (CON-231); `mate core start|stop|restart|status`
and plain `mate` running the core (CON-213); `internal/refresh`
(CON-170); `internal/platform` (CON-184, CON-185); `CrewIsScout` in `store`
(CON-165); the CLI command table (CON-171); `internal/wake` (CON-169);
`internal/usage` (CON-168) and `--why` out of it in `internal/usage/why`
(CON-234); `internal/recall` (CON-167). Every part marked **Target** below is
planned, not built; the issue named beside it owns the change. A PR that moves
a package or a process updates the paragraph it changes.

## 1. Packages by layer

Seven layers, lowest first. Every package with a non-test `.go` file under
`cmd/`, `internal/` and `assets/` belongs to exactly one, except the
test-only packages of rule 3. The Packages column decides: a package not
listed has no layer yet, and a subpackage does not inherit its parent's
layer (`harness` is read, `harness/claude` integration; `timeline/scene` and
`timeline/read` are read, `timeline` service). The "What belongs" column
describes the layer; it does not decide it. The same table is data in code,
`layers` in `internal/archtest/layers_test.go`, and the test keeps both
equal: a new package goes into both in one change, and the test's message
names the layers its imports and importers allow.

| Layer | What belongs | Packages |
| -- | -- | -- |
| 1 leaf (lá) | Types, rules, formats and OS shims that import no other layer | `assets`, `brief`, `capability`, `config`, `consolecmd`, `crewstate`, `deliver`, `fswatch`, `loopstat`, `memory`, `names`, `observability`, `platform`, `process`, `telemetry` |
| 2 storage (lưu trữ) | The workspace store and the database and config files beside it | `store`, `db`, `plugin`, `learnings` |
| 3 read (đọc) | Read models over stored state, and the ports they read through | `query`, `coreapi`, `box`, `timeline/scene`, `timeline/read`, `diagnostics`, `dispatch`, `harness` |
| 4 integration (tích hợp) | Adapters to something outside mate: harness CLIs, the terminal host, git, `gh`, Jev, OS notifications | `harness/catalog`, `harness/agy`, `harness/claude`, `harness/codex`, `notice`, `host`, `panerun`, `gitx`, `github`, `facts`, `quota`, `teardown`, `notifications`, `matehost`, `crewhost`, `coreclient`, `node`, `reposource` |
| 5 service (dịch vụ) | Application logic that combines the layers below, and the core that runs it | `spawn`, `outbox`, `autopilot`, `watch`, `timeline`, `recovery`, `refresh`, `prwatch`, `route`, `migrate`, `mateassets`, `hook`, `wake`, `recall`, `dashboard`, `onboard`, `webapp`, `usage`, `usage/why`, `core` |
| 6 UI (giao diện) | What the captain looks at; Office and City are web pages in `internal/dashboard/ui/`, served by `dashboard` (service) | `ui/console` |
| 7 binary | Wiring and CLI | `cmd/mate` |

Package paths are under `internal/` except `assets` and `cmd/mate`. Some
packages below storage still read or write a file under `.mate/` (section
3, Owner column); the layer follows the imports, not the file.

### Import rules

1. A package imports only packages of its own layer or a lower one. The rule
   reads non-test files, all build constraints included.
2. Placing a package (a guide for the table, not checked by itself): a port
   (an interface several layers use) sits at or below the lowest layer that
   imports it; its concrete adapters sit in integration. Today: `process` in
   leaf (it imports nothing of mate's); `harness` (the contract and Registry)
   in read, because `dispatch` imports it, and each harness in integration.
3. Outside the rules: `_test.go` files, the test-only packages
   `brief/brieftest`, `harness/harnesstest`, `harness/codex/codexlab`,
   `matehost/matehosttest` and `spawn/crewtest` (no non-test file imports
   them), and `scripts/`.
   `scripts/ptysmoke` is a module of its own (CON-183): `go list ./...` at
   the root does not reach it, and `make vet` vets it separately.
4. The boundary tests of section 4 add stricter local rules on top.

`internal/archtest/layers_test.go` checks rule 1 in `make check`: it fails
on a package with no layer, on an import that breaks the rule, and on a
line of `internal/archtest/violations.txt` that no longer happens. That
file is the list of today's violations, one import pair per line, each
either an exception (it stays; the design reason is on the line) or debt
(it must go, and `debtCeiling` in the test only goes down).

Packages that mix layers, until their issue splits them:

- `matehost` is the Mate's host, the Mate's REPL (`repl*.go`, UI
  code) and the owner of `news.jsonl` and `work.jsonl`. The REPL is a
  client of the host's socket (CON-223): it reaches the host only through
  `matehost.Conn` (`REPLConn` over `host.sock`), never a `*Host`, and runs
  in a process of its own.

`dashboard` is in service, not UI: it is the Office/City HTTP server the
engine runs (`internal/core/dashboard.go`), so `core` imports it, and it
reads `store`, `db`, `timeline` and `matehost` itself; its SQL is in
`timeline/read` (CON-166). The UI is the web
pages it serves. Since CON-165 it no longer imports `spawn`
(`store.Workspace.CrewIsScout`).

A package that uses the store without opening it takes an interface of its
own instead of `*store.Workspace`: `Workspace` in its `workspace.go`, the
methods it calls plus the interfaces of the packages it passes the
workspace to, and `var _ Workspace = (*store.Workspace)(nil)`
([plans/store-split-2026-11-06.md](plans/store-split-2026-11-06.md)
section 3, CON-238, CON-240, CON-241). `box`, `query`, `dashboard`,
`usage`, `usage/why`, `learnings`, `db` and `spawn`'s `CrewReader` (for
`ListCrews`) only read through theirs; `timeline`, `watch`, `autopilot`, `outbox`,
`prwatch` and `hook` name their writes in theirs. `cmd/mate`, the rest of
`spawn`, `core`, `recovery`, `refresh`, `migrate`, `wake` and `recall` keep
`*store.Workspace`. A store method writes when its name says so: a prefix
of `writePrefixes` in `internal/store/groups_test.go` (`Set`, `Append`,
`Write`...) followed by an upper-case letter or nothing, or an entry of
`writesWithoutPrefix` there (`TUIRunning`). Two tests of section 4 hold
this: the store's methods keep the naming rule, and the readers' interfaces
hold no write (CON-244).

`usage` (CON-168) builds the pages `mate usage` prints but `--why`: the
project's ledger, and a task's model calls per call or per session;
`cmd/mate/usage.go` only reads the flags. It is in service because the
ledger reads the crews through `spawn`. `usage/why` (CON-234) builds
`mate usage <p> <crew> --why` and writes the `## Usage (app)` section of a
crew's learning record when the crew closes (`why.RecordAtClose`,
CON-230), in the words of `--why`'s head. It reads through
`dashboard.Server`, so that page and the Task page cannot disagree. Their
reads of `mate.db` are in `timeline/read`; neither holds SQL. `usage`
imports nothing that reaches `dashboard` (`internal/usage/boundary_test.go`),
so `dashboard` can import `usage` to reuse the ledger; `usage/why` does not
import `usage`.

## 2. Processes and how they talk

| Process | Started by | Code | Runs |
| -- | -- | -- | -- |
| Console | `mate console` (plain `mate` and `mate <dir>` run the core since 2026-11-06) | `runConsole`, `cmd/mate/console.go`; reaching the core in `cmd/mate/console_core.go` | One per workspace (flock on `.mate/console.lock`, CON-162). A client of the core (CON-214): runs no engine, reads the snapshot and sends actions over `.mate/core.sock`; starts the core when none answers, never stops it ([core.md](core.md#the-console)) |
| Core | `mate`, `mate <dir>`, `mate core run` (foreground); `mate core start` (background, CON-213) | `cmdCoreHere`, `cmdCoreRun`, `runCore`, `cmd/mate/core.go`; start/stop/status in `cmd/mate/core_control.go`, stats in `cmd/mate/core_stats.go` | The engine, with or without a console: observer, timeline, outbox, auto daemon, recovery, Office/City and notifications, plus `.mate/core.sock` and the clients' routes on it (CON-212). Stops within the engine's bound on SIGINT, SIGTERM or SIGHUP. `start` runs `mate core run` in a session of its own with its output in `.mate/core.log`; `stop` sends SIGTERM, then SIGKILL after 60 s, only to the pid `core.lock`'s holder wrote ([core.md](core.md)). With `MATE_PPROF=127.0.0.1:6060` in its environment it serves Go's profiles on that address, loopback only (CON-257, `cmd/mate/core_pprof.go`). `mate core stats` asks it, over the socket, what each of its loops and the process have cost since it started (CON-263) |
| Pane runner | the console's host columns | `mate pane serve`, `internal/panerun` | One per sibling pane: the stage, and command tabs (a file review is a command tab); ends when the console's pid is gone. The stage runs the Mate REPL for a Mate (CON-224), and for a Crew `mate peek --follow`, which reads `agent.jsonl` as it grows (`stageArgv`, `cmd/mate/console_stage.go`). A Crew an older mate left in a pane has neither: Enter says so in one sentence |
| Mate | `spawn` (`startHost`, `internal/spawn/headless.go`; `ExecHosts`, `hostproc.go`) | `mate mate-agent host <project>`, `internal/matehost` (`Host.Live`) | One host per Mate, a background process of its own (CON-225): its own session (`platform.StartNewSession`), no terminal, stdout and stderr in `host.log`. Each turn is one `claude -p`, which calls `mate hook mate-prompt` / `mate-stop` (`internal/hook`); a harness without headless turns runs Crews only (CON-236). `mate.meta` records its `pid` and `socket`; whether it is alive is what `host.sock` answers (`spawn.HostLiveness`; a host that does not answer but still holds its host lock is alive and wedged). Runs until the `stop` op, SIGTERM or SIGHUP; a stop the op does not end sends SIGTERM, then SIGKILL, to the recorded pid, only while some process holds the host lock and no host answers under another pid. The escalation runs to its end even when the stop was cut short. The engine watches it (CON-226, `internal/core/hostwatch.go`): a host found dead in two looks 5 s apart, under the same `pid`, is started again on its session through `recovery.RestartHost`, at most 3 times in 10 minutes per Mate; the next death is left to the captain, with a notification and a notice. A stop drops `pid` from `mate.meta`, so a stopped Mate is not watched. Stopping the core sends the host nothing; recovery at the next engine start also brings back a host that died meanwhile. Each start also writes the `tui` script into the Mate's directory (CON-227, `internal/spawn/mate_tui.go`) and says where it is; failing that does not fail the start. See "A Mate an older mate ran in a pane" below |
| Mate TUI | the captain, in any terminal: `mate mate-agent tui <project>`, or the `tui` script in the Mate's directory | `cmdMateTUI`, `cmd/mate/mate_tui.go`; `matehost.RunTUI`, `internal/matehost/tui.go` | A Mate's session in the harness's own TUI, for a while (CON-227): `claude` with the Mate's launch (`host.launch.json`) and `--resume <mate.meta's session_id>`, in the foreground of that terminal. It takes `.mate/tui.lock` (one per workspace), waits for the turn in flight and holds the Mate's turn lock until the TUI ends, however it ends; then, when the Mate's hooks recorded another session meanwhile, it writes it into `host.launch.json` and moves the host to it (`set-session`). The host stays alive and runs no turn meanwhile (`matehost.Options.Paused`), and the outbox tries none of the Mate's lines; every UI only looks (section 2). A `mate mate-agent tui` killed outright leaves the flag up while the Claude its record names (`harness_pid`) still runs (`store.TUIRunning`, Orphaned). Needs no core |
| Mate REPL | the console's stage; the captain, in any terminal | `mate mate-agent repl <project>`, `matehost.RunREPL` | A client of `host.sock` (CON-223): `subscribe` for events, `history` on each connection, one op per action; connects again on its own when the host restarts. Any number per Mate; they share the chat and the draft |
| Crew | its Crew host | the harness, in `.worktrees/<project>-<crew>`, on the host's pipes | Appends status lines to its `.status` file; stops in `wait-mate` to hand back. It never has a terminal. See "A Crew without a terminal" below |
| Crew host | `spawn` (`hostRunner`, `internal/spawn/crew_direct.go`; `ExecHosts`, `hostproc.go`), for `mate crew spawn`, a relaunch, a fresh session or recovery | `mate crew host <project> <crew>`, `cmd/mate/crew_host.go`; `internal/crewhost` | One per Crew, on this machine and on a node, a background process in a session of its own (`platform.StartNewSession`), its output in the Crew's `host.log`. Holds the agent's stdin and stdout and answers on the Crew's `host.sock`. Outlives the core, the console and the command that started it; ends when its agent ends, on the socket's `stop`, or on SIGTERM, SIGINT or SIGHUP. The engine watches it. See "A Crew without a terminal" below |
| Environment reader | the Crew host, once, before it starts the agent | `mate __print-env`, run by the captain's login shell (`crewhost.LoginEnv`) | Prints the environment that shell gives a terminal, for the agent, and ends. After 20 s, or on a failure, the host uses its own environment and says so in `host.log` |
| PR watcher | `mate pr watch` (`cmd/mate/pr.go`); `prwatch.Sweep` from recovery and the auto daemon | `internal/prwatch`, detached by `prwatch.ExecStarter` | One per crew pull request; on merge or close, queues a line in the outbox and delivers it itself |
| Read-only dashboard | `mate dashboard` | `cmdDashboard`, `cmd/mate/dashboard.go` | Office/City over `db.OpenRead`; the port is busy while a console or a core serves it |
| App page | `mate app --ui <dir>` | `cmdApp`, `cmd/mate/app.go` | T3 Code's web app, built by `scripts/webui/build.sh` at a pinned commit with `patch.py`'s changes (mate's name and mark, its own side list with the Projects over the open Crews and no search, no control mate does not answer), over `internal/webapp`, which speaks that page's server protocol; 127.0.0.1 only, reads the core's snapshot, the Mates' and Crews' files and the Mates' events, asks git what an open Crew's worktree changed, reads files only under the folders its agents work in, and only with `--act`, through the core, sends and merges, restarts or closes a Crew (`MateCrewActions.tsx`), ticks a done piece of work off a Project's board or takes that back (`MateBoard.tsx`, the Mate's work and news logs in place of the chat), turns a Mate on (`MateStart.tsx`), adds a Project (`MateAddProject.tsx`) and, from a right click in the side list (`MateMenu.tsx`), starts a Project's agents again (`force_restart`), opens a chat such a restart put away, takes the Project out (`remove_project`) or puts it in the Trash as well (`delete_project`), and sets where a Crew compacts (`crew_context`); all of these are mate's own controls in that page. A file sent with a message is kept in `.mate/uploads/`, and the message names its path, as it names a folder's: an agent takes words only. Adding a Project is `internal/onboard`'s: it copies the folder into the workspace, or clones the GitHub repo `gh` lists or a link names, itself (`internal/reposource`, `internal/github`), then has the core add the Project, start its Mate and give it a first message. That message (`onboard.Greeting`) asks the Mate to greet; `internal/webapp` shows it as what had been done, not as the captain's words, and `MateStart.tsx` offers three first jobs until the captain writes. The steps before that are its too, on the page `MateOnboard.tsx` that shows while there is no Project: it looks at the Mate's and the Crew's harness, `gh` and `git` in the login shell's environment, runs a tool's own sign-in (`harness.SignIn`, `gh auth login --web`; what they write is dropped, never logged), and makes the workspace, whose core `cmdApp` then starts before the same address serves it. No call takes a command line |
| mate.app | `scripts/macapp/build.sh <page> <out.app>` | `scripts/macapp/main.swift` | a Mac window on the app page, with its own copy of mate and the page inside. It runs `mate app --window --act`, which starts the core when none runs, with the login shell's environment and the installed `mate`, and ends with the app; the core, Mates and Crews go on. Where there is no workspace it runs just the same, on `~/workspace` or a folder picked in the menu: the page makes one and the server writes `mate app workspace <dir>` on stdout, which the app keeps. The page can ask it for one thing, a folder's path from the system's panel (the `mate` message handler); the files of a message come through the same panel, as in a browser. Links open in the browser. Signed for the machine that built it only |
| Node request | a hub's mate, `ssh <node> mate node serve <op>` (`internal/node`, `cmd/mate/node_serve.go`) | On another machine, in a workspace of its own | One per request, and one long-lived `stream` per node with an open Crew, held by the hub's core. Runs the same `spawn` code as a local command, without the `SSH_*` variables of the connection. A spawn, a relaunch and a stream also start the node's core, in place of one that an older build of mate left running (`coreControl.startCurrent`). A node never calls its hub ([plans/cluster-2026-12-28.md](plans/cluster-2026-12-28.md)) |
| CLI commands | the Mate, a Crew or the captain | `commands()` table, `cmd/mate/dispatch.go` | Short-lived: `mate send`, `mate wake`, `mate news`, `mate merge`... Read and write `.mate/` directly, not through the console |

In `mate core run` (and in a console built before CON-214), `core.Engine`
(`internal/core/engine.go`, built by `engineOptions` in
`cmd/mate/console_auto.go`) first takes `.mate/core.lock` (CON-211): one
engine per workspace, wherever it runs; a second one gets
`core.RunningError` naming the holder's pid and owner (`core` or
`console`) and starts nothing. `mate core run` takes it
(`core.Lock`) before `engineOptions` builds the parts, whose observer opens
`mate.db`, and hand it in as `Options.Claim`. A core then binds `.mate/core.sock` (0600;
a socket left by a dead core is removed, a path too long or a filesystem
with no unix sockets stops it). It then starts, in order: the reading of
`workspace.yaml` (`internal/core/reload.go`: once at start, on a
`workspace` notice, and when a look every 30 s finds its size or
modification time changed, CON-270); the watch on the files written past
the change feed (`internal/core/filewatch.go`, CON-266, the file watch in
the list below); the observer
(`internal/watch`, a poll every 5 s, brought forward by a writer's notice,
CON-260) which records the timeline at the end of each poll
(`internal/timeline`; a poll skips every crew the ingest has sealed,
closed over an hour with every conclusion recorded, until its `.meta` or
`.status` moves: CON-259, `internal/timeline/seal.go`). A round examines
only the Projects that can change unheard - an open Crew, a live Mate
(`store.MateRecorded`) - those a notice named, and every Project once a
minute (`watch.DefaultSweepInterval`, the sweep); the ingest and the
budget, context and no-turn checks after it read the same Projects
(`watch.Round`, `timeline.Scope`), and within them skip a Mate whose
`mate.meta`, sessions and transcripts have not moved and git for a Crew
with no hint (`internal/timeline/memo.go`, CON-267/268); then the outbox sender (`internal/outbox`, every
2 s while a line is queued, otherwise on a wake or every minute, CON-270); the auto daemon (`internal/autopilot`, every 90 s); recovery
(`internal/recovery`); the watch over the Mates' hosts
(`internal/core/hostwatch.go`, every 5 s, CON-226), which also gives a Mate
that another mate started this one's launch between two turns, in the same host
and conversation (`spawn.RenewMate`), and compacts a session that an older
launch filled with every MCP tool in full (`harness.SessionSlimmer`); the one over the
Crews' (`internal/core/crewhostwatch.go`, every 5 s); the streams of the
nodes that run a Crew (`internal/node/loop.go`); the Office/City server (`internal/core/dashboard.go`);
the notification loop (`internal/core/notify.go`, on a change, the report's
deadline or every minute, CON-270). The observer, the outbox loop and the
auto daemon share the engine's own `*store.Workspace` (`engineOptions`)
and do not read `workspace.yaml` themselves (their `Deps.SharedConfig`):
the engine reads it for them (the timeline ingest and `query.Load` still
read it on the same handle). What wakes each loop is in
[core.md](core.md), "What wakes the loops". `Stop` returns within
`core.StopWait` (45 s) plus the closing of `mate.db` (CON-210): it refuses
every new action (`coreapi.ErrStopping`, "mate core is stopping · nothing
started"; a page gets it as a 409), cancels every part, the snapshot being
computed and every action in flight (the pages' too) at once, then waits for
them all together under that one bound; the server's own shutdown takes at
most 5 s of it. It closes `mate.db` only once everything has stopped; past
the bound it names what still runs on stderr and leaves `mate.db` to the
process exit. `core.lock` is released last, or, past the bound, also left to
the process exit. A console quit in the middle of an action neither cancels
nor waits for it: the core runs it to its end (CON-214).

`Options.ConsolePresent` says whether a console is open: for `mate core
run`, true while a request saying
`X-Mate-Client: console` (`coreapi.ClientHeader`) reached its socket in the
last 10 s (`core.ConsoleSeen`, CON-212). Only the outbox loop reads it
(`outbox.Deps.ConsolePresent`, wired by `engineOptions`): with no console it gives nothing to a Manual
project's Mate (a digest at the head is still withdrawn), while an Auto
project gets its lines, digests and refreshes as before; `Attempt` called
by itself (`assign`, `mate pr watch`) is not gated. The auto daemon does
not read it: `Sweep`, the budgets and M21's rearm run either way (CON-203,
decided 2026-11-05).

`Engine.Snapshot` (`internal/core/snapshot.go`) is the one `query.Snapshot`
every UI reads: `query.LoadLive` plus what the loops know, kept for up to
2 s, computed only when someone reads. `Engine.FreshSnapshot` skips the
cache (the button check of `POST /api/actions`); `Engine.Invalidate` drops
it after an action, and `Engine.Changed` on a writer's notice (CON-260,
the change feed in the list below). The console TUI (`internal/ui/console`) reads it every
2 s through `coreapi.LoadFunc` (`consoleLoad` adds the console's own keys)
and acts through `coreapi.ActionFunc`: `Engine.Act` (`internal/core/act.go`).

`Engine.Act` is the one entry for an action from any UI: the console's
keys (`coreclient.Client.Act`, over the socket) and every
`POST /api/actions` of Office and City. It runs every action itself. The
chat (`say`, `interrupt`, `answer`, `fork`, `fork_close`, `undo`) runs on
the Mate's host. Every other action has its body in
`internal/core` (`ownAction`), over `Options.Workspace` and
`Options.Spawn`: the Mate's and the Project's (`act_mate.go`,
`act_project.go`, CON-231: `start`, `resume`, `onboard`, `stop` of a
Mate, `repair`, `mode`, `restart_mate`, `clear_composer`,
`remove_project`, `open_news`, `open_work`, `okay_work`), a crew's
(`act_crew.go`: `stop` of a crew, `restart_crew`, `diff`, `merge`), the
box's (`act_box.go`: `resolve`, `reply`, `peek`) and Jev's
(`act_notice.go`: `explain_notice`, CON-232). `explain_notice` asks
`Options.Notice`, the Jev client `mate core` builds from `.mate/.env`
(`cmd/mate/jev.go`); with Jev off it is nil, the pages do not offer the
action, `GET /api/core` says `jev: false`, and `explain_notice` is refused
as "explain_notice is not wired in this build". For its actions `mate core`
passes the engine `Workspace`, `Spawn` and `Notice`, no action function;
`Options.Act` is only a test's stand-in for every action but the chat
and a tick the Mate's host takes.
A restart held for the captain's second press (`restartHolds`) is the
engine's, in memory only: any UI confirms it, and only a new engine
forgets it.

While a Mate's TUI is open (CON-227, `.mate/tui.lock` held) `Engine.Act`
refuses every action but `peek` and `close_tui` with a
`*coreapi.TUIError` ("Mate shop đang mở TUI (pid 4242, từ 09:30) ·
nothing started"; `coreapi.ErrTUI`, code `tui`), before it takes any
lock, whatever the Project: every UI only looks. The snapshot carries the
flag (`query.Snapshot.TUI`); Office and City turn every button but Peek
off with "Mate <p> đang mở TUI" (`dashboard`'s `viewOnly`), and the
console asks the captain whether to close the TUI when it opens and when
the flag goes up while it is open (`cmd/mate/console_tui.go`).
`close_tui` (`internal/core/act_tui.go`) sends SIGTERM to the pid the
lock's holder wrote, which passes it to the TUI (to the harness itself
when that holder is gone), and waits up to 10 s for the flag to go. The
engine's loops run on.

`Engine.Act` holds one lock per target while an action runs: the
Project, `project/crew` when the request names a crew, the workspace for
adding a Project; the chat,
`peek`, `explain_notice`, `okay_work`, `open_news` and `open_work` take
`<target>#<action>` instead, so they run beside a stop or a merge. A
second action on a held target, from any UI, is refused with
`coreapi.ErrBusy` ("Action refused: … is still running on … · nothing
started"; a page gets it as a 409). Each console still runs one action at
a time of its own. After every action `Act` calls `Invalidate`.

How processes exchange state:

- **Files under `.mate/`.** The main channel. mate's own log appends
  (`.status`, `sent.log`, `incidents.log`; a Crew's `echo` takes no lock)
  and the read-modify-writes of the outbox,
  news, work, backlog and notifications logs take an advisory `flock`
  through `internal/platform` (`platform.Lock`, `platform.TryLock`); every
  such lock fails where flock is missing (CON-177). `.meta` files and
  `workspace.yaml` are replaced whole (temp file, then rename) with no
  cross-process lock: `store.Workspace.UpdateCrewMeta` re-reads and
  rewrites, so two processes updating one meta can lose an update.
  Section 3 lists the files.
- **SQLite, one writer.** `.mate/mate.db` is derived from the files and can
  be rebuilt (`mate reindex`). `db.Open` takes `.mate/mate.db.lock`; a second
  writer gets `db.ErrLocked` (a console then observes without recording).
  Readers use `db.OpenRead`.
- **Unix sockets.** `.mate/projects/<p>/mate/host.sock`: one JSON request
  and one JSON response per connection (`matehost.Client`), except
  `subscribe`, which keeps the connection and streams every host event as
  one JSON line (CON-221); the outbox delivers to a Mate through
  it (`OpDeliver`), spawn, Office chat and City ask it for state,
  history and answers, and every Mate REPL is a client of it (CON-223).
  Its `ping` is the Mate's liveness (CON-225): the snapshot
  (`spawn.HostLiveness` into `query.Liveness.Hosts`), recovery, `mate
  project remove`, `mate migrate` and `mate mate-agent status` ask it.
  What the captain sends through it from any UI (`submit`, `answer`,
  `work-okay`) the host holds `matehost.UndoDelay` before it runs, and
  `undo` takes it back (`internal/matehost/hold.go`, CON-222); the state
  and every event list what it holds. The console drives
  each pane runner over its own socket in a temp directory
  (`panerun.SocketDir`: `stage.sock`, `pane.sock`), not under `.mate/`.
  `.mate/projects/<p>/crews/<c>/host.sock` is a Crew's: one JSON
  request and one answer per connection (`crewhost.Client`: `state`, `say`,
  `interrupt`, `stop`), asked by the snapshot, the observer, recovery, `mate
  send`, `mate peek`, `mate state`, relaunch and stop. It is 0600, a socket of this
  machine only, and nothing serves it over TCP: a page of Office or City
  reaches a Crew by the engine's actions
  (`peek`, `stop`, `restart_crew`...), and none of them carries the page's
  own text to the agent.
- **The process list.** A Crew an older mate left in a pane
  (`store.CrewInPane`) has no host to ask. `mate state`, `mate crew list` and
  the core's snapshot (`internal/core/panecrews.go`, one look for all of them
  every 30 s) say from the process list and its worktree whether its agent still
  runs (`spawn.PaneCrewHealth`); `mate peek` adds the end of its `.status`;
  whatever would tell it something is refused with `spawn.PaneCrewRefusal`
  before anything is written.
- **HTTP.** Office and City call the engine's server (`internal/dashboard`,
  default `127.0.0.1:7777`, LAN only with `allow_remote`). `mate core run`
  serves the same routes on `.mate/core.sock` too (`dashboard.ListenUnix`);
  a busy TCP port is said (and recorded as `tcp_error` in `core.lock`) and
  the core runs on the socket alone. The socket alone also serves the
  clients' routes (CON-212, `internal/dashboard/client.go`; over TCP each
  is a 404): `GET /api/core` (`coreapi.CoreStatus`: `core.lock`'s record,
  whether there is Jev, `Options.Notice` (CON-232), and the notices a console's
  status line shows), `GET /api/core/stats` (`coreapi.CoreStats`, CON-263:
  each loop's runs and wall time, recorded in one `loopstat.Recorder` that
  `engineOptions` hands to the observer, the ingest, the outbox, the auto
  daemon and the engine, and the process's memory, GC and CPU from
  `runtime/metrics` and `platform.ProcessUsage`; `mate core stats` prints
  it), `GET /api/snapshot`
  (`Engine.Snapshot` in Go's default JSON, without `Commands`) and `POST
  /api/act` (a `coreapi.ActionRequest` run by `Engine.Act` under
  `context.WithoutCancel`, so it finishes when the client goes away; no
  re-check against a fresh snapshot, as the console's keys have none). A
  refusal is `{"error", "code"}` (`coreapi.ErrorBody`: 409 `busy`, 409
  `stopping`, 409 `tui` with the flag in `tui`, 422 `no_mate_repl`, 422 with no code for an action that
  failed, 503 for a snapshot that could not be read). `internal/coreclient`
  is the client: `Dial`, then `Core`, `Stats`, `Snapshot` (a `coreapi.LoadFunc`) and
  `Act` (a `coreapi.ActionFunc`), whose errors are coreapi's again
  (`errors.Is` finds `ErrBusy`, `ErrNoMateREPL`, `ErrStopping`). The
  socket is 0600 and `/api/act` takes the client's own text (a resolve's
  `Input`), which `POST /api/actions` never takes from a page; that is why
  it is not on TCP. `POST /api/changed` is the change feed's (below).
- **The change feed (CON-260).** Every mate process but the core tells the
  workspace's core which record it just wrote under `.mate/`. Every write
  of `internal/store` (`writeFile`, `appendLine`, `WriteMeta`, a mode flag
  or a send attempt removed) ends in `store.NoteWrite(path)`, as do
  `internal/matehost`'s news and work logs; `store.ChangeOf` reads the
  Project, the Crew and a kind (`store.ChangeKind`: `workspace`,
  `project`, `sent`, `incident`, `mate`, `outbox`, `news`, `work`, `meta`,
  `status`, `crew`) from the path, and skips locks, temp files and the
  logs only the captain reads. The store imports nothing above it, so the
  sending is injected: `main` sets `store.SetChangeNotifier(notifyCore)`,
  which is `coreclient.Notify`: one `POST /api/changed` (a
  `coreapi.Change`) on `.mate/core.sock`, its answer not read, the dial
  and the write within `coreclient.NotifyWait` (100 ms). A socket that ran
  it out gets no notice from that process for 10 s; no core is a failed
  dial at once. The core's own process sets none (`runCoreForeground`):
  its writes are its own loops', and `Act` already drops the snapshot. In
  the core, `Engine.Changed` puts the notice in the feed (`core.Changes`:
  each subscriber has a dirty set keyed by Project and Crew with the kinds
  under each, a channel that wakes it, and `Take`), drops the shared
  snapshot and wakes the observer (`watch.Watcher.Wake`: its next round
  starts at once, no sooner than `watch.WakeGap`, 2.5 s, after the last one
  started). It also, CON-270: reads `workspace.yaml` back on a `workspace`
  notice, before it wakes anything; wakes the outbox loop on an `outbox`
  notice and nudges it on a `sent` or `mate` one (`core.OutboxWaker`; a
  nudge wakes it only while a line waits); and wakes the notifications on
  any but a transcript. The core's own enqueues send no notice: an `Enqueue` or `Offer` of
  any `outbox.Sender` wakes every loop of the process over the same
  workspace. The observer also reads the feed itself, once a round
  (`watch.Watcher.Hear`, wired by `core.New`; CON-267): it examines the
  Projects the notices named - a `transcript` one's included, though it
  does not wake it - besides the ones it examines every round, and a
  notice about the workspace's own files, or an action `Act` ran (whose
  writes, being the core's, tell no feed), makes its next round a sweep.
  A notice is a hint, never the record: what bypasses the feed
  is in a Project the observer examines every round (an open Crew, a
  live Mate) or is read by its once-a-minute sweep, and is found by
  the observer's 5 s poll, the outbox loop's and the
  notifications' one-minute safety nets and the 30 s look at
  `workspace.yaml`, and by the file watch below.
- **The file watch (CON-266).** What writes past the feed, the core
  watches: `workspace.yaml`, each Project's `PROJECT.md`, and what the
  timeline ingest's latest poll found live (`timeline.Ingester.LiveFiles`:
  each open Crew's `.status` and located transcript, the running Mate's
  transcript). `internal/core/filewatch.go` keeps that set, applies it
  again after every poll (`Ingester.Polled`) and on every notice about the
  workspace's own files, and puts each change in the feed through
  `Engine.Changed`, as a writer's notice, with the Project, the Crew and
  the kind (`status`, `transcript`, `workspace`, `project`). A
  `transcript` notice, from the watch or any writer, marks the Crew or the
  Mate dirty and drops the snapshot but wakes neither the observer nor the
  notifications
  (`wakesObserver`, `internal/core/changes.go`): an agent writes its
  transcript without a pause, and a round every `watch.WakeGap` while it
  works would double the observer's rounds when the core is busiest; the
  feed's subscribers read it on their next round. The watching
  is `internal/fswatch` over fsnotify (kqueue on macOS, inotify on Linux):
  exact files, never a directory (kqueue would open a descriptor for each
  file of one and report no append inside it); a burst on one file is one
  change per 300 ms window; a file replaced by a rename is watched again,
  and one missing is tried again at the next apply. Under 50 files on the
  largest workspace (15 Crews, 12 Mates). A system that gives no watch (or
  `MATE_FSWATCH=off`) leaves the engine running without it, and `mate core
  stats` says so; no poll is longer for it either. Without an ingest only
  `workspace.yaml` and the `PROJECT.md` files are watched; WSL2's `/mnt/c`
  gives no events at all.

  Who writes `.mate/`, and whether the feed hears it (2026-11-11):

  | Writer | Files | Feed |
  | -- | -- | -- |
  | CLI commands through `store`: `mate send`, `mate crew …`, `mate project …`, `mate merge`, `mate remember`, `mate backlog`, `mate wake`, `mate review`, `mate checkpoint`, `mate crew budget`... | `workspace.yaml`, `project.yaml`, `sent.log`, `incidents.log`, a crew's `.meta`, `.status` and records, `mate.meta`, `.manual`/`.auto`, `.outbox`, the cursors, memory, backlog, review and refresh records | yes |
  | `mate news`, `mate work`, `mate land` (through `matehost`) | `news.jsonl`, `work.jsonl` | yes |
  | `mate hook` (the harness's session hooks) | `sent.log`, `mate.meta` (session id) | yes |
  | The Mate's host (`mate mate-agent host`) | `news.jsonl` (answers), what it writes through `store` | yes |
  | `mate pr watch` (the detached watcher) | a crew's `.meta`, `.status`, the outbox; in auto mode everything `mate land` writes, and `app-notes.log` (CON-194) | yes; its pid file `<c>.prwatch` and `prwatch.log`, no |
  | `mate console` | through `store`; its tick on `work.jsonl` through `matehost` | yes; most of its actions run in the core |
  | `mate crew spawn` | the brief and launch files (`spawn.writeInside`), the empty `.status` | no, but the same spawn writes the crew's `.meta` through `store`, which is heard |
  | `learnings`, `usage/why`, `mate land`'s learning | `learnings/<c>.md` | no |
  | `matehost` | `host.jsonl` (the chat, read over `host.sock`), `host.launch.json`, `news.focus`, `work.focus` | no |
  | The Crew host (`internal/crewhost`), and `spawn` for its launch | `host.launch.json`, `agent.jsonl`, `messages.json`, `agent.json`, `host.log` in the crew's directory | no: its state is asked over `host.sock` |
  | `spawn`, `plugin`, `mateassets`, `recovery` | `tui`, `host.log`, `plugins.yaml`, the Mate's assets, links | no |
  | Every process | the locks, `core.log`, `gc.log`, `migrate.log` | no: no loop reads them for a change |
  | The core itself: observer, timeline, outbox sender, auto daemon, recovery, host watch, notifications, `Act` | `incidents.log`, `mate.db`, `sent.log`, `.outbox`, the cursors, `notifications.json`... | not told: they are its own, and `Act` calls `Invalidate` |
  | **Bypass**: a Crew's `echo "…" >> $MATE_STATUS` | a crew's `.status` | no; the core's file watch, while the crew is open (CON-266) |
  | **Bypass**: a Crew writing its own files with its harness's tools | `report.md`, `handback.md` in its crew directory | no |
  | **Bypass**: the Mate editing `PROJECT.md`; the captain's `.env`, `WORKSPACE.md`, `CREW.md`, `console.yaml`, `crew-dispatch.json`, or `workspace.yaml` by hand | | no; the core's file watch for `PROJECT.md` and `workspace.yaml` (CON-266) |
  | **Bypass**: the harnesses' transcripts (Claude, Codex, agy), outside `.mate/` | what the timeline ingest reads | no; the core's file watch, once the ingest located it, for an open Crew and a running Mate (CON-266) |
  | **Bypass**: the repositories and pull requests, outside `.mate/` | | no: the observer and the PR watcher ask them |

Names (2026-11-05, CON-216): **mate core** is the process that runs the
engine; **headless** is how a Mate runs, one `claude -p` per message
in its host, and it runs no other way. Neither word stands for the other.

**Target** (CON-203): the `mate core` process runs the engine whenever the
workspace is in use (`mate`, or `mate core start|stop|restart|status`,
CON-213). UIs on this
machine reach it over `.mate/core.sock` through `internal/coreclient`
(built in CON-212); the console is such a client since CON-214, and closing
it leaves the engine, Office/City and notifications running. CLI commands
keep writing files directly, and tell the core what they wrote (the change
feed, CON-260).

### A Mate an older mate ran in a pane

An older mate could run an agent's TUI in a pane of Herdr, a terminal
multiplexer, a Mate's too (`mate.mode: pane`, `--mode pane`). No Mate runs
there now, and nothing of mate reaches one that still does: UIs show it as
stopped, and the outbox keeps its lines. What must not happen is a second
agent on its session, so what decides is the process list (`agentIn`,
`internal/spawn/crew_pane.go`): an agent that works in the Mate's directory,
as `lsof` lists it (`process.WorkingDirs`), is that Mate's. No signal is sent.

| The record | `start` | `stop` | `status` |
| -- | -- | -- | -- |
| The agent still runs | refused, naming its process, its pid and `kill <pid>`; `--fresh` too | refused the same way; the record stays | `running`, with the pid |
| It runs no more | headless, on the recorded session; one line says so | clears the record | `stale` |
| Nobody can tell (`lsof` missing or failing) | refused: close the pane, then start with `--fresh`; `--fresh` starts a new conversation | not confirmed; the record stays | `stale`, saying so |
| A stop cleared it (`mode=pane`, no `agent`) | headless, on the recorded session; one line says so | already gone | `stopped` |

`mate.mode: pane` in `project.yaml` starts headless too, and each start says
so; `--mode pane` is refused. `mate migrate` refuses while a pane is on
record, and names the stop.

### A Crew without a terminal

Every Crew runs in a Crew host, on this machine and on a node. The host starts
the harness on its own pipes through the harness's Direct capability
(`harness.DirectAgent`); a harness that has none verified cannot run a Crew. A
spawn and a relaunch of one are refused with the reason before anything is made
or ended (`checkCrewHarness`, `internal/spawn/crew_runner.go`), for a node by
the hub before it calls and by the node (`checkNodeHarness`).

The Crew's `.meta` records `runner=direct`, which a stop keeps: a meta without
it is one an older mate wrote, and an older mate that reads a meta without it
takes the Crew for one in a pane. Ask `store.CrewRecorded` whether an agent was
started and not stopped. A running Crew's meta names `agent`, the host's `pid`
and its `socket`.

`crew.runner` in `workspace.yaml` and `crew_runner` in `project.yaml` still
load, with any value, and choose nothing. `mate crew runner [direct]` and `mate
project crew-runner <project> [direct|workspace]` answer that every Crew runs
without a terminal, and refuse any other word with the same sentence;
`workspace` takes the project's key out. They and a spawn say in one line that
a file still names something else (`store.Workspace.CrewRunnerNote`,
`store.ProjectCrewRunnerNote`).

**On a node** the host is in a session of its own and holds nothing of the ssh
that started it, so it outlives the connection, and it gets the environment of
the node's login shell like any other. The node's core watches it and starts it
again; the hub never speaks to it (section 3).

**A Crew an older mate left in a pane** (`store.CrewInPane`: its meta names a
`pane` and no runner) may still have its agent at work there, where nothing of
mate reaches it. The process list says whether something works in its worktree
(`internal/spawn/crew_pane.go`; `lsof`, as for such a Mate): a process there
that is no shell or editor, nor mate's or the multiplexer's own. The rule is
the same on a node, for the node's own list.

| | Something works there | Nothing does | Nobody can tell |
| -- | -- | -- | -- |
| `mate crew relaunch` | ends it (`teardown.Processes`: SIGTERM, then SIGKILL after 5 s), looks again, then a host on the recorded session | a host on the recorded session | refused, nothing changed |
| `mate crew stop`, a merge that closes it, a budget's halt, `mate project remove` | ends it the same way, after the stop's own refusals; the record is closed once a second look finds nothing | closes the record | refused, the record stays |
| `mate send`, `mate brief append`, a fresh session | refused, nothing written or queued | refused the same way | refused the same way |
| Recovery, the engine's watch | left as it is: nobody asked for its end | a host on the recorded session, like any lost Crew's; one more look comes right before the start | left as it is |

`mate migrate` refuses while such a Crew is open, and names the stop. What a
person reads of a stop or a relaunch adds once that its old tab may still be
open: nothing closes it. Recovery reads the list once for all such Crews and
the watch at most once a minute (`paneLooks`, `internal/core/crewhostwatch.go`),
neither when there is none.

**Files**, in `projects/<p>/crews/<c>/`. A *stop* is any end of the agent
(`crewhost.End`: `mate crew stop`, a budget's halt, a relaunch, a fresh
session, the Project's removal); a *close* is `mate crew stop` once its
teardown is done, or another Crew under the same id, which also withdraws the
messages (`crewhost.Forget`). A stop that drops messages the agent never took
prints them.

| File | What it holds | After a stop | After a relaunch | After a close |
| -- | -- | -- | -- | -- |
| `host.launch.json` | the program, arguments, environment and first line spawn prepared; a host runs only the launch that is there | removed | a new one | removed |
| `host.sock` | the control socket | removed; one a killed host left is removed by the next | a new one | removed |
| `host.lock` | flock, held as long as the host lives; JSON `pid`, `started`, `version` | the file stays, free | held by the new host | the file stays, free |
| `agent.json` | the agent's pid and start time and what ran below it, for whoever finds a host that was killed | removed once all of it is gone | a new one | removed |
| `messages.json` | the messages the agent has not taken, the ids of the last ones it took, and the launch's first message until it is taken | kept | kept: the new host gives them again, but not the first message: spawn asks for that one (`crewhost.UntakenPrompt`) and names it in the new one | removed |
| `agent.jsonl` | what the agent was told, said and ran, one JSON line each, over every session; `mate peek` prints its end, `--follow` what comes after | kept | appended to; a restart from a UI moves it to `chats/` first | kept |
| `chats/<ms>.jsonl` | the `agent.jsonl`s such restarts put away, by when (`store.PutChatAway`) | kept | kept | kept |
| `host.log`, `host.log.1` | the host's output and the agent's stderr; a start moves a log of `spawn.HostLogMax` (1 MiB) or more to `host.log.1` | kept | appended to | kept |

**A line, exactly once.** `mate send`, `mate brief append|revise` and the
engine's `reply` all go through `spawn.SayToCrew`. Under the Crew's send lock
(`crews/<c>.say.json.lock`) it adds the attempt with an id to
`crews/<c>.say.json`, then says the line to the host under that id. The host
writes it into `messages.json` before the agent sees it, gives it to a working
agent as to an idle one, and answers *taken*, or *kept* when the agent has
not taken it within 3 s. Then one line goes into `sent.log` and the attempt is
removed. An answer that was lost leaves the attempt, whatever is sent in
between. The same line sent again asks the host first (`Client.Find`): one it
still keeps, or that this conversation (`Launch.Conversation`) took within the
last 10 minutes, goes under the old id, which the host gives to the agent once
and `sent.log` holds once; any other is a new line. A fresh session, also one
a failed resume fell back to, is another conversation and has taken nothing.
A host that died with messages untaken
leaves them to the next one, which offers them marked `Again`, and the
harness's conn looks for each in the resumed session first. A line the agent
turned down after it was kept stays in the host's state until it is sent
again.

**The observer** (`internal/watch`) asks each Crew's host
(`watch.Deps.Direct`, `spawn.CrewHostWatch`): the hosts of a project all at
once, within `watch.DefaultHostTimeout`. `runtime_lost` is a host known to be
dead while the stop lock is free and the meta has not changed since it was
read; `stale` is an idle agent, one that needs a sign-in or quota, one that
works or waits on a background task and has said nothing past the working
limit, a line the agent refused after it was kept, and a host that does not
answer. Of a Crew an older mate left in a pane it reads the files alone: it
opens nothing, and a new status line resolves a `stale` that was open.

**One agent per Crew.** Two locks cover its life. `crews/<c>.stop.lock`
(`store.Workspace.LockCrewStop`) is held by the spawn, a stop, a halt, every
relaunch and the Project's removal until the meta is right again: the observer and the watch do not call the Crew lost meanwhile. A
command that is killed lets go of it, so the meta is right at every step: a
start records the Crew before it starts a host (`hostRunner.place`), and a
stop records that no agent runs before it tears down. The Project's removal
stops each Crew, then takes all their locks, ends what a relaunch started
meanwhile, and holds them until the Project is unregistered. `host.lock` is
the host's own; `crewhost.End`, which every start goes through first, ends the
host, takes the lock itself and under it ends whatever agent a killed host
left, so a nil error proves both gone.

**When the host dies**, the engine's watch finds it dead in two looks in a row
under the same `pid` and starts it again on its session through
`recovery.RestartCrewHost`, at most 3 times in 10 minutes and 6 in 2 hours per
Crew; after that `mate core status`, the Crew's row and a notification say so,
and it waits for a relaunch by hand. The agent is told to go on where it was,
not to follow the brief: Codex took the brief for a newer order and dropped
what the Mate had asked after it. A Crew whose last status line waits for
somebody is told to go on waiting. Where the session cannot be resumed, the
new one is pointed at the brief and at the `session-N.md` the lost one was
opened with. Recovery, at each start of the engine, brings back a Crew whose
host died meanwhile. Stopping the core sends the hosts nothing.

## 3. State files in `.mate/`

Paths are relative to `.mate/`; `<p>` is a project, `<c>` a crew. Path
helpers are methods of `store.Paths` in `internal/store/layout*.go`:
`layout.go` for the workspace's own files, `layout_project.go`,
`layout_mate.go` and `layout_crew.go` for the rest. Every other file of
`internal/store` holds one responsibility group, listed in
`internal/store/doc.go` (CON-239). What only `mate migrate` does
(`migrate.lock`, `migrate.log`, rewriting a brief, writing layout 2) is a
method of `store.Migration`, which `ws.Migration()` returns, not of
`store.Workspace` (CON-242). `internal/store` says it is the
only package that touches `.mate/`; the Owner column shows where that is not
true yet. Splitting `store.Workspace` by responsibility, with narrow
interfaces on the side of each reader, is planned in
[plans/store-split-2026-11-06.md](plans/store-split-2026-11-06.md) (CON-173).

| File | Owner | Written by | Read by |
| -- | -- | -- | -- |
| `workspace.yaml` | `store` | `mate init`, `mate project …`, `mate crew runner` | every process (`store.Open`); the engine reads it back on a `workspace` notice and when its size or mtime changed (a look every 30 s), for itself and the loops sharing its handle (CON-270) |
| `.env`, `WORKSPACE.md`, `CREW.md` | `store` | the captain | `store.LoadEnv`; brief and manual rendering |
| `uploads/<id>/<name>`, `uploads/unsent/` | `webapp` (path in `store`) | the app page: a file the captain attached, in `unsent/` until its message goes, and dropped from there after 14 days | the agent the message went to; the page |
| `console.yaml` | `consolecmd` | the captain | the console (`loadConsoleCommands`) |
| `plugins.yaml` | `plugin` | `mate plugin` | `spawn` at Mate start, console, dashboard |
| `crew-dispatch.json` | `dispatch` | the captain | `mate crew dispatch` |
| `tui.lock` | `store` | `mate mate-agent tui` (flock; JSON `project`, `pid`, `started`, `harness_pid`), CON-227 | the engine (snapshot, `Act`, `close_tui`), every Mate's host (`Options.Paused`, its own project only), a second `mate mate-agent tui`, which is refused |
| `console.lock` | `store` | the console (flock; `core_lock: true` since CON-211) | a second console, which asks to replace it; `mate core run`, which refuses beside a console that has no `core_lock` |
| `core.lock` | `store` | the engine, in `mate core` or a console (flock; JSON `pid`, `owner`, `started`, `version`, `binary`, `build`, `socket`, `url`, `lan_url`, `tcp_error`) | a second engine, which is refused; `mate reindex`, to name who holds `mate.db` |
| `core.sock` | `store` path, `core` serves | `mate core run` (unix socket, 0600) | `internal/coreclient` (`/api/core`, `/api/core/stats`, `/api/snapshot`, `/api/act`, CON-212; `/api/changed` from every other mate process, CON-260); the Office/City routes over HTTP |
| `core.log`, `core.log.1` | `store` path | every core's output: `mate core start` points the core's output there, a foreground core (`mate`, `mate core run`) appends what it prints; either moves a log over 10 MB to `core.log.1` before opening it | the captain |
| `mate.db`, `mate.db.lock` | `db` | the timeline ingest in the engine; `mate reindex` | the engine's snapshot (tokens), dashboard, `mate events`, `mate usage`, `mate state`, `mate recall`, refresh; every query outside `db` and `timeline` is in `timeline/read` |
| `notifications.json` | `notifications` | the engine's notification loop (`internal/core/notify.go`) | the same loop (flock on `notifications.json.lock`) |
| `projects/<p>/project.yaml`, `PROJECT.md` | `store` | `mate project …`; the Mate (`PROJECT.md`) | spawn, query, `mate recall` |
| `projects/<p>/sent.log` | `store` | outbox, `mate send`, hook, refresh, autopilot, the console | box, timeline |
| `projects/<p>/incidents.log` | `store` | watch, outbox, timeline, `mate crew budget` | box |
| `projects/<p>/crews/<c>.meta` | `store` | spawn, `mate crew …`, prwatch, autopilot | query, watch, timeline, recovery. `runner=direct`, with its host's `pid` and `socket` while it runs; a `pane` and no `runner` is a Crew an older mate left in a pane (`store.CrewInPane`); `autocompact` is the Crew's own compaction threshold, in place of `crew.autocompact` |
| `projects/<p>/crews/<c>.stop.lock` | `store` | the spawn, a stop, a halt, a relaunch and the Project's removal (flock) | the observer and the watch over Crew hosts, which leave the Crew alone meanwhile |
| `projects/<p>/crews/<c>.send.json`, `.send.json.lock` | `store` | nothing any more: an older mate, for a line it typed into a Crew's pane | nothing |
| `projects/<p>/crews/<c>.say.json`, `.say.json.lock` | `store` | `spawn.SayToCrew`, for `mate send` and what sends like it: the attempts whose end is not known yet | the next line to that Crew |
| `projects/<p>/crews/<c>/host.launch.json`, `host.sock`, `host.lock`, `agent.json`, `messages.json`, `agent.jsonl`, `host.log` | `crewhost` | spawn (`host.launch.json`); the Crew host | `crewhost.Client` and `crewhost.End` in `spawn`; `mate peek` (`agent.jsonl`). What survives a stop is in section 2 |
| `projects/<p>/crews/<c>/chats/<ms>.jsonl`, `projects/<p>/mate/chats/<ms>.jsonl` | `store` (`chats.go`); the lines are `crewhost`'s and `matehost`'s | the core's `restart_mate`, `restart_crew` and `force_restart`, between the stop and the start: the chat so far, so the UIs begin at the next one. The agent's own conversation is the harness's and is not touched | the app page, which opens one to read (`internal/webapp/chats.go`) |
| `projects/<p>/crews/<c>.node.json`, `.node.json.lock` | `store` | `internal/node` (`Apply`): how far this machine's copy of a Crew on a node has come | the same, in the core's stream and in a command's own pull |
| `nodes/<n>.json` | `store` | the core's stream and every pull: when a node was last heard, or why it cannot be | `mate node list`, `mate crew dispatch`, query |
| `projects/<p>/crews/<c>.status` | `store` | the Crew (`echo >> $MATE_STATUS`), prwatch, merge | box, watch, timeline, `mate wake` |
| `projects/<p>/crews/<c>/brief.md`, `report.md`, `handback.md` | `store` | spawn (brief); the Crew | the Mate, spawn, the console stage, dashboard |
| `projects/<p>/crews/<c>.prwatch` | `prwatch` | `prwatch.Ensure` (the watcher's pid, in whoever starts it); the watcher removes it | `prwatch.Ensure` and `prwatch.Sweep` |
| `projects/<p>/mate/mate.meta` | `store` | spawn, hook (session id) | query, watch, timeline, refresh. `mode=headless` with its host's `pid` and `socket` (`store.MateHosted`, CON-225); a record with a `pane` or an `agent` and no such mode is a Mate an older mate ran in a pane (`store.MateInPane`). `mate_version` is the mate that prepared its launch |
| `projects/<p>/mate/.manual`, `.auto` | `store` | the console's `m` key (`store.Workspace.SetMode`); autopilot releases `.manual` | autopilot, timeline; Auto means no `.manual` |
| `projects/<p>/mate/.outbox`, `.outbox.lock` | `store` | `assign` from the console, autopilot (digests), stow, prwatch | outbox sender, query |
| `projects/<p>/mate/.auto-cursor`, `.wake-cursor` | `store` | outbox (on a digest), `mate wake` (`internal/wake`) | autopilot, `mate wake` |
| `projects/<p>/mate/app-notes.log` | `store` | prwatch (a pull request merged on GitHub that it landed in auto mode, CON-194), route (a hand-back it landed or sent back) | autopilot (an `app did:` item of the next digest) |
| `projects/<p>/mate/route.jsonl` | `route` | route (`autoroute` shadow or on: each hand-back's decision, claim and outcome, CON-273, CON-274) | route |
| `projects/<p>/mate/memory.md`, `backlog.md` | `memory` format, `store` I/O | the Mate (`mate remember`, `mate backlog`) | `mate recall` |
| `projects/<p>/mate/news.jsonl` | `matehost` | `mate news`; the friction check of `mate wake`, `land` and `merge`; the host (answers) | query, dashboard, REPL, notifications |
| `projects/<p>/mate/work.jsonl` | `matehost` | `mate work`, `mate land`, the console (the captain's tick) | query, dashboard, REPL, notifications |
| `projects/<p>/mate/tui` | `matehost` (text), `spawn` | every start: `exec <mate> mate-agent tui <p> --workspace <root>` (CON-227) | the captain, in any terminal |
| `projects/<p>/mate/host.sock`, `host.jsonl`, `host.launch.json`, `topics/` | `matehost` | the Mate's host; spawn (`host.launch.json`); `mate mate-agent tui` (`host.launch.json`, when the TUI left another session) | outbox, spawn, `mate mate-agent …`, Office chat, City, notifications, the snapshot's liveness |
| `projects/<p>/mate/host.log`, `host.log.1` | `matehost` (path), `spawn` (rotation) | the Mate's host's stdout and stderr (CON-225); a start moves a log of `spawn.HostLogMax` (1 MiB) or more to `host.log.1` | the captain; a failed start quotes its last lines |
| `projects/<p>/mate/learnings/<c>.md` | `learnings` | the Mate; the app (`## Usage (app)` through `usage/why`, predictions) | `mate wake`, `mate learnings` |

A Crew with `node=` in its `.meta` runs on another machine. Its `.meta`,
`.status`, brief, report, hand-back, incidents and branch here are a copy
that `internal/node` keeps, so readers need no case for it; its meta names no
`runner=`, `agent=`, `pid=`, `socket=`, `pane=` or `worktree=`, which every
reader takes for this machine's. So the hub's recovery, observer, budget and
watch over Crew hosts leave it alone: the node's own core does all of that,
and what comes of it is in the copy. Whatever reaches a Crew's agent or
worktree must go to the node instead: `spawn`'s `crewPlace`
(`internal/spawn/crew_place.go`, one implementation for this machine and one
for a node) does for spawn, stop, merge and relaunch, `spawn.TellNode` for what
is said to the Crew, `spawn.NodeCLI` for the rest. `internal/archtest/node_sites_test.go` lists
every file that may ask which machine a Crew runs on. Its budget and
transcript are watched by the node's core, and its tokens are in the node's
`mate.db` only: every count here shows them as unknown, never as zero, and
leaves the Crew out of tokens per task. A Crew whose copy cannot be written
keeps the reason in its `.node.json` and is retried on its own, without
holding up the node's other Crews.

Crews work in `.worktrees/<project>-<crew>`, git worktrees that `spawn`
creates and removes; `teardown` first stops what the worktree started.

## 4. Boundary tests

Each test fails `make check` when its rule breaks. The first three are ones
CON-179 names; the next three came with CON-184, CON-206 and CON-207, then
one each with CON-239, CON-244 and CON-234.
They add local rules to the repo-wide layer rule, which
`internal/archtest/layers_test.go` checks (section 1).

| Test | Rule |
| -- | -- |
| `internal/harness/ratchet_test.go` | Outside `internal/harness/...`, no non-test file names a harness: no import of a harness package, no harness-named identifier of package `harness`, no string literal that carries, as a whole token, a harness name or a name its profile declares (config directory, instruction file, env keys: `.claude`, `CLAUDE.md`, `CODEX_HOME`). Ceiling 0; `ratchetAllow` lists three exceptions, each with a reason, and an entry that matches nothing fails |
| `internal/ui/console/boundary_test.go` | `internal/ui/console` imports none of `store`, `harness`, `process`, `box`, `deliver`, `spawn`, `watch`, `autopilot`, `outbox`, `host`, `core`, `coreclient`, `dashboard` (or their subpackages); test files included. It sees `query` types, the `coreapi` contract and closures from `cmd/mate` |
| `internal/ui/console/tool_keys_test.go` | Three lists are equal: `ownedKeys`, the keys the tree's handlers (`onKey`, `onListKey`, `onDetailKey`, `onBoxKey`) compare against in their source, and `consolecmd.ReservedKeys`; a key the console does not own reaches a configured tool from every pane |
| `internal/platform/ratchet_test.go` | Outside `internal/platform`, no `syscall.Flock`/`LOCK_*`/`O_NOFOLLOW`/`Kill`/`Getpgid`, `Setsid`/`Setpgid`, `runtime.GOOS`, import of `x/sys/unix` or `creack/pty`, or `"osascript"`, except the files in `platformAdapters` |
| `internal/coreapi/boundary_test.go` | `internal/coreapi` imports the standard library and `internal/query` only |
| `internal/core/boundary_test.go` | Nothing `internal/core` links, transitively, is under `cmd/` or `internal/ui/` |
| `internal/store/groups_test.go` | Every non-test file of `internal/store` that declares a method of `Workspace`, `Paths` or `Migration` is in one group of `methodGroups`; each method the table lists is in a file of its group; `workspace.go` declares no method; `Paths` methods are only in `layout*.go`, which hold no other method of these types and import only `fmt` and `path/filepath`. Since CON-244 each group has a kind (paths, records), and an exported method that writes the disk, directly or through the package's functions (calls matched by name), has a name that starts with a write prefix of `writePrefixes` followed by an upper-case letter, or is listed with a reason in `writesWithoutPrefix`; a path method has neither |
| `internal/archtest/store_readers_test.go` | For the readers of the store in `storeReaders` (`box`, `query`, `dashboard`, `usage`, `usage/why`, `learnings`, `db`, and `spawn.CrewReader`), type-checked against `go list -export` data: their interfaces, embedded ones included, have no method that writes by the store's rule, read from `internal/store/groups_test.go`; and, except in `spawn`, no non-test file holds a `*store.Workspace` outside `var _ Workspace = (*store.Workspace)(nil)` and the `noWorkspace` nil check, holds or calls through an interface that has a write of the store (a writer's `Workspace` included), or calls a function of `store` that writes or returns a `*store.Workspace` (`store.Open`, `store.Init`) |
| `internal/usage/boundary_test.go` | Nothing `internal/usage` links, transitively, is `internal/dashboard` or under it, so `dashboard` can import `usage` (CON-234); `--why`, which reads through `dashboard.Server`, is in `internal/usage/why` |

## 5. Where to make a change

**A harness.** Add `internal/harness/<name>` implementing `harness.Profile`
(`internal/harness/contract.go`: `Launcher`, and the optional interfaces such
as `MCPConfigurer` and `SessionIdentity`). Register it in
`catalog.Default` (`internal/harness/catalog/catalog.go`), the one list of
harnesses; in `cmd/` and `internal/`, only `cmd/mate` imports `catalog`. The contract suite in
`internal/harness/catalog/contract_test.go` then runs over it, and the
harness ratchet keeps its name out of every other package. Live tests use
`internal/harness/harnesstest`. Design: `docs/plans/harness-registry-2026-09-30.md`.

**Removing a harness.** Delete its package and its line in `catalog.Default`,
and add its name to `retired` in `internal/harness/retired.go`, the one list of
harnesses mate used to have (pi and grok, since 2026-12-31). Workspaces keep
such names in files nobody rewrites. A refusal of one wraps
`harness.ErrRetired`, says that the harness was removed and names the ones
there are; `Registry.Parse` still returns the name. So:

- `crew-dispatch.json` still loads. `internal/dispatch` passes over each entry
  on a retired harness, in `use`, `rotate`, `default` and the review lines, and
  `mate crew dispatch`, `mate crew spawn` and `mate review` say in one line
  which entries can be deleted. A rule left with no profile stays in the table,
  and a task of its kind takes the default. A name that was never a harness is
  still `dispatch.ErrInvalid`.
- A spawn, a Mate start and a relaunch on it are refused, also when only
  `workspace.yaml` names it.
- An old Crew or Mate whose meta names it is listed, drawn, stopped and
  counted. Its turns and prices stay in `mate.db`; its transcript has no reader
  any more, which the ingest records as `unknown_harness` and goes on.

**A harness that runs Crews.** Implement
`harness.DirectAgent` and its `DirectConn` (`internal/harness/direct.go`) in
`internal/harness/<name>/direct.go`. The conn is told the lines the agent
writes and returns the lines to write back; it does no I/O, starts no
goroutine and reads no clock, so `direct_test.go` replays recordings of the
real CLI (`testdata/direct-<version>*.jsonl`). What the channel cannot carry
goes in `DirectLaunch.Omitted`, which the spawn tells the captain. Declare it
in `Capabilities().Direct` as `CapVerified` with its evidence once a live test
ran it; until then give a `Reason`, which is what the captain reads when a
Crew on it is refused. `internal/crewhost` needs no change. Tests of
`spawn` and above play a host with `internal/spawn/crewtest`.

**A plugin.** No Go change: a directory with `mate-plugin.yaml`, installed in
`.mate/plugins.yaml` (`docs/plugins.md`). To change what a plugin can declare:
`internal/plugin` (`manifest.go`, `config.go`); it reaches the Mate at start
through `spawn` (`internal/spawn/plugins.go`), the console through
`cmd/mate/console_plugins.go`, Office through `internal/dashboard/plugins.go`,
and the CLI through `cmd/mate/plugin.go`.

**A terminal host.** Implement `host.Host` (`internal/host/target.go`) in a
new file beside `wezterm.go` and `ghostty.go`; add its `Kind` and detection
to `DetectFor` (`internal/host/detect.go`) and its case to `Open`
(`internal/host/open.go`). Code bound to one OS or one tool goes in
`platformAdapters` of `internal/platform/ratchet_test.go`, with a reason.
Panes it creates run `mate pane serve` (`cmd/mate/pane.go`).

**A CLI command.** Add one row to `commands()` in `cmd/mate/dispatch.go`
(names, one-line summary, handler, and `internal` for a command only mate
itself runs); dispatch and the usage text both come from that table, and
`cmd/mate/dispatch_test.go` checks every row is reachable and listed. A row's
`aliases` keep an old name working without usage showing it (`mate mate` for
`mate mate-agent`, CON-251). Put the
handler `cmdX` in `cmd/mate/<x>.go`, with only flag parsing and output there,
and the logic in an `internal/` package, as `internal/wake` does for
`mate wake` and `internal/recall` for `mate recall` (CON-164). A command the
Mate or a Crew uses must also be taught in its manual or skill under
`assets/mate/` or the brief template `assets/crew/brief.md.tmpl`. A console
key that runs a tool is not a CLI command: `.mate/console.yaml`,
`internal/consolecmd`, `docs/console-commands.md`.
