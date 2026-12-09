//go:build darwin

package catalog

import (
	"strconv"
	"strings"
	"syscall"
)

// availableMemory reports physical memory in bytes. Total rather than free
// memory is deliberate: free memory at launch is not what a long local session
// has, and a ceiling that moved per process would make the client budget a
// moving target.
func availableMemory() uint64 {
	raw, err := syscall.Sysctl("hw.memsize")
	if err != nil {
		return 0
	}
	value, err := strconv.ParseUint(strings.TrimSpace(strings.TrimRight(raw, "\x00")), 10, 64)
	if err != nil {
		return 0
	}
	return value
}
