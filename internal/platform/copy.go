package platform

import "runtime"

// TreeCopier is TreeCopierFor the system mate runs on.
func TreeCopier() (name string, args []string) { return TreeCopierFor(runtime.GOOS) }

// TreeCopierFor is the program that copies what is in a folder into another
// on goos, and the arguments before the two: links, modes and times come
// along. On darwin it clones on a disk that can (-c), which takes no time
// and no room, and copies on any other.
func TreeCopierFor(goos string) (name string, args []string) {
	if goos == "darwin" {
		return "/bin/cp", []string{"-cpR"}
	}
	return "cp", []string{"-a"}
}
