package platform

import "runtime"

// Trash is TrashFor the system mate runs on.
func Trash() string { return TrashFor(runtime.GOOS) }

// TrashFor is the program that puts the files it is given in the desktop's
// Trash on goos, "" where there is none to count on.
func TrashFor(goos string) string {
	if goos == "darwin" {
		return "/usr/bin/trash"
	}
	return ""
}
