package tui

import (
	"syscall"
	"testing"
	"time"
)

// SIGHUP must be routed to a graceful program quit so Bubble Tea restores the
// terminal instead of the process dying with raw mode and mouse modes set.
func TestWatchHangupQuitsGracefully(t *testing.T) {
	quit := make(chan struct{}, 1)
	stop, hit := watchHangup(func() {
		select {
		case quit <- struct{}{}:
		default:
		}
	})
	defer stop()

	if err := syscall.Kill(syscall.Getpid(), syscall.SIGHUP); err != nil {
		t.Fatalf("send SIGHUP: %v", err)
	}
	select {
	case <-quit:
	case <-time.After(2 * time.Second):
		t.Fatal("SIGHUP did not reach the graceful quit callback")
	}
	if !hit() {
		t.Fatal("SIGHUP was not recorded as observed")
	}
}
