package main

import (
	"github.com/PizenLabs/ohgo/internal/history"
	"github.com/PizenLabs/ohgo/internal/tui"
)

// installPromptScratch wires ephemeral oversized-prompt storage into the live
// program and starts the asynchronous stale sweep.
//
// The sweep runs at boot so files orphaned by a crash or a killed terminal do
// not accumulate forever. Anything younger than the stale age is left alone:
// another ohgo process in the same project may still own it.
//
// Signal cleanup belongs to the terminal owner: Bubble Tea handles SIGINT and
// SIGTERM, Program.Run routes SIGHUP through a graceful quit, and
// Program.closeDone releases active scratch files on every shutdown path. A
// second signal handler that re-raises immediately would kill the process
// before the terminal modes were restored.
func installPromptScratch(program *tui.Program, root string) *history.Scratch {
	scratch := history.NewScratch(root)
	program.SetPromptScratch(scratch)
	go func() {
		_, _ = scratch.SweepStale(history.ScratchStaleAge)
	}()
	return scratch
}
