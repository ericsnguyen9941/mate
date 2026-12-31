// Package spawn starts and stops the Mate of a project and its Crews.
//
// It is the composition point of the packages below it: store says where
// everything lives, mateassets renders the operating manual into the Mate's
// cwd, harness builds the launch argv for the chosen CLI, matehost and
// crewhost are the hosts it starts and asks, and runtime drives Herdr for a
// Crew in a pane. Nothing here talks to Herdr or to the filesystem format
// directly.
//
// The whole of a Mate's recorded state is `mate/mate.meta`. There is no
// database, no bindings table and no operation claim: `mate.meta` is a hint,
// and every decision that depends on an agent being alive asks its host
// again, or Herdr for a Crew in a pane (docs/mvp.md section 7, "a command
// that reports success must re-check the real system").
package spawn
