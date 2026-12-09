//go:build linux

package catalog

import (
	"os"
	"strconv"
	"strings"
)

// availableMemory reports physical memory in bytes. Total rather than free
// memory is deliberate: free memory at launch is not what a long local session
// has, and a ceiling that moved per process would make the client budget a
// moving target.
func availableMemory() uint64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		rest, ok := strings.CutPrefix(line, "MemTotal:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return 0
		}
		kib, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0
		}
		return kib * 1024
	}
	return 0
}
