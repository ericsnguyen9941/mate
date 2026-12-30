package platform

import "runtime"

// System is the operating system and architecture mate was built for, as Go
// names them: "darwin/arm64".
func System() string { return runtime.GOOS + "/" + runtime.GOARCH }
