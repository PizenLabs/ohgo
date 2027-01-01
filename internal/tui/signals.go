package tui

import (
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
)

// watchHangup turns SIGHUP into a graceful program quit so Bubble Tea restores
// the terminal (alt screen, raw mode, bracketed paste, mouse reporting) before
// the process exits. Bubble Tea itself handles SIGINT and SIGTERM; SIGHUP is
// the one signal a closed terminal sends that it would otherwise miss.
//
// stop must be called exactly once; it unregisters the signal and waits for the
// watcher goroutine to exit. hit reports whether SIGHUP was observed.
func watchHangup(quit func()) (stop func(), hit func() bool) {
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGHUP)
	done := make(chan struct{})
	var received atomic.Bool
	var once sync.Once
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		select {
		case <-sig:
			received.Store(true)
			quit()
		case <-done:
		}
	}()
	stop = func() {
		once.Do(func() {
			signal.Stop(sig)
			close(done)
			<-finished
		})
	}
	hit = received.Load
	return stop, hit
}
