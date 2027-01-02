package harness

import (
	"errors"
	"slices"
)

// ErrRetired is wrapped by every refusal of a harness mate used to launch
// and no longer has. It tells an old name in a workspace's files from a
// typo: a reader passes the old name over, a launch refuses it.
var ErrRetired = errors.New("removed from mate")

// retired are the harnesses mate used to launch, removed on 2026-12-31 with
// their packages. Workspaces still name them: closed Crews' meta, the
// dispatch table, workspace.yaml's defaults. This is the one list of them,
// and a name in it is never registered again as another harness.
var retired = []Kind{"grok", "pi"}

// RetiredKinds are the harnesses mate used to launch and no longer has.
func RetiredKinds() []Kind { return slices.Clone(retired) }
