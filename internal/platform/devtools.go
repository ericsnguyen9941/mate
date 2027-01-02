package platform

import "runtime"

// DevTools is DevToolsFor the system mate runs on.
func DevTools() (program string, check, install []string) { return DevToolsFor(runtime.GOOS) }

// DevToolsFor names what stands behind /usr/bin/git on goos: a program, and
// its arguments to say whether git is there and to get it. On darwin that
// git is a stand-in until Apple's command line tools are installed, and
// running it then opens a window that asks; xcode-select -p asks nothing.
// Elsewhere git is a program like any other, and program is "".
func DevToolsFor(goos string) (program string, check, install []string) {
	if goos == "darwin" {
		return "/usr/bin/xcode-select", []string{"-p"}, []string{"--install"}
	}
	return "", nil, nil
}
