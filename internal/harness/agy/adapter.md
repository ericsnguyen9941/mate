| Fact | Value |
| --- | --- |
| Instructions | the brief is the always-on rule `.agents/rules/mate-brief.md` in the worktree, excluded from git; the project's `AGENTS.md` and `GEMINI.md` load too |
| Model and effort | `--model` takes an id from `agy models` (`gemini-4-hydrogen-high`), and a model agy does not offer is a failed start; `--effort` low to max is passed, and one the model does not have is left out, which `peek` shows |
| Background work | a command, a timer or a sub-agent keeps the turn open, and the Crew goes on when it ends; only a command started as a daemon outlives the turn |

The Crew uses the operator's agy home, because the sign-in lives there: the operator's plugins and terminal sandbox apply to it.
mate reads an agy Crew's tokens from its conversation database (`conversations/<id>.db`). The database changes only when agy checkpoints it, so a running Crew's tokens arrive in steps and are complete once it exits.

A Mate cannot run on agy.
