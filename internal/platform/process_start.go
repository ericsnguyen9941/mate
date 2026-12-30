package platform

import (
	"bytes"
	"os"
	"runtime"
	"strconv"
	"sync"
)

// ProcessStart names the instant the process pid started, in the same words
// for as long as it runs: the boot and the ticks since it, on Linux, where ps
// works a start out from a clock that may step meanwhile. It is empty
// elsewhere, where the system keeps the time itself, and when no such process
// runs.
func ProcessStart(pid int) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	boot := bootID()
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil || boot == "" {
		return ""
	}
	ticks := statStart(data)
	if ticks == "" {
		return ""
	}
	return boot + "/" + ticks
}

var bootID = sync.OnceValue(func() string {
	data, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return string(bytes.TrimSpace(data))
})

// statStart is starttime, field 22 of /proc/<pid>/stat. The second field is
// the program's name in parentheses, and may hold spaces and parentheses.
func statStart(data []byte) string {
	fields := bytes.Fields(data[bytes.LastIndexByte(data, ')')+1:])
	if len(fields) < 20 {
		return ""
	}
	return string(fields[19])
}
