package main

import (
	"io"

	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// baseDeps are the live collaborators of spawn over this binary's harnesses.
func baseDeps() spawn.Deps { return spawn.LiveDeps(harnesses) }

// liveDeps is baseDeps for the commands that still name the workspace and
// where they report; neither is read.
func liveDeps(*store.Workspace, io.Writer) spawn.Deps { return baseDeps() }
