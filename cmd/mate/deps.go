package main

import "github.com/nguyenngocanh94/mate/internal/spawn"

// baseDeps are the live collaborators of spawn over this binary's harnesses.
func baseDeps() spawn.Deps { return spawn.LiveDeps(harnesses) }
