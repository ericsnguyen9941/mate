package main

import (
	"io"

	"github.com/nguyenngocanh94/mate/internal/spawn"
	"github.com/nguyenngocanh94/mate/internal/store"
)

// baseDeps supplies the runtime and harness registry for this binary.
func baseDeps(opts ...spawn.LiveOption) spawn.Deps { return spawn.LiveDeps(harnesses, opts...) }

// liveDeps is baseDeps for the commands that still name the workspace and
// where they report; neither is read.
func liveDeps(*store.Workspace, io.Writer) spawn.Deps { return baseDeps() }
