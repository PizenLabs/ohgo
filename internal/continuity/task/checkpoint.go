package task

import (
	"fmt"
	"strings"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
)

// Bounds for the minimal runtime checkpoint. A checkpoint carries only what a
// resumed or compacted turn needs: which files changed, which verification
// commands ran, which runtime leases are still held, and which proof gaps are
// open. Raw tool output is never copied into it.
const (
	maxRuntimeCheckpointFiles = 32
	maxRuntimeCheckpointComm  = 16
	maxRuntimeCheckpointLease = 8
	maxRuntimeCheckpointGaps  = 8
)

// RuntimeLease is the checkpoint projection of one held runtime resource (a
// loopback port owned by a background job or a running service). It is
// ownership metadata, never authority.
type RuntimeLease struct {
	ID      string `json:"id,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Purpose string `json:"purpose,omitempty"`
	Port    int    `json:"port,omitempty"`
	Fixed   bool   `json:"fixed,omitempty"`
	JobID   string `json:"jobId,omitempty"`
}

// RuntimeCheckpoint is the minimal durable snapshot of runtime state carried
// across a pause, resume, or compaction.
type RuntimeCheckpoint struct {
	// ModifiedFiles are the workspace-relative files the run observed change.
	ModifiedFiles []string `json:"modifiedFiles,omitempty"`
	// VerificationCommands are the checks the run executed (or attempted).
	VerificationCommands []string `json:"verificationCommands,omitempty"`
	// ActiveLeases are the runtime resources still held by this task.
	ActiveLeases []RuntimeLease `json:"activeLeases,omitempty"`
	// OpenGaps are the classified proof gaps that remain open.
	OpenGaps []agent.ProofGap `json:"openGaps,omitempty"`
	// UpdatedAt is when the snapshot was recorded.
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
}

// Empty reports whether the snapshot holds no fact worth persisting.
func (c RuntimeCheckpoint) Empty() bool {
	return len(c.ModifiedFiles) == 0 && len(c.VerificationCommands) == 0 &&
		len(c.ActiveLeases) == 0 && len(c.OpenGaps) == 0
}

// normalized returns a bounded, deduplicated copy. now stamps an empty
// UpdatedAt so an old snapshot never appears newer than a new one.
func (c RuntimeCheckpoint) normalized(now time.Time) RuntimeCheckpoint {
	out := RuntimeCheckpoint{UpdatedAt: c.UpdatedAt}
	if out.UpdatedAt.IsZero() {
		out.UpdatedAt = now
	}
	out.ModifiedFiles = boundUniqueStrings(c.ModifiedFiles, maxRuntimeCheckpointFiles)
	out.VerificationCommands = boundUniqueStrings(c.VerificationCommands, maxRuntimeCheckpointComm)
	seenLeases := make(map[string]struct{}, len(c.ActiveLeases))
	for _, lease := range c.ActiveLeases {
		if len(out.ActiveLeases) >= maxRuntimeCheckpointLease {
			break
		}
		key := strings.TrimSpace(lease.Kind) + "|" + strings.TrimSpace(lease.ID) + "|" + fmt.Sprintf("%d", lease.Port) + "|" + strings.TrimSpace(lease.JobID)
		if _, duplicate := seenLeases[key]; duplicate {
			continue
		}
		seenLeases[key] = struct{}{}
		out.ActiveLeases = append(out.ActiveLeases, lease)
	}
	seenGaps := make(map[string]struct{}, len(c.OpenGaps))
	for _, gap := range c.OpenGaps {
		if gap.Class == "" || len(out.OpenGaps) >= maxRuntimeCheckpointGaps {
			continue
		}
		key := string(gap.Class) + "|" + gap.Tool + "|" + gap.Detail
		if _, duplicate := seenGaps[key]; duplicate {
			continue
		}
		seenGaps[key] = struct{}{}
		out.OpenGaps = append(out.OpenGaps, gap)
	}
	return out
}

func boundUniqueStrings(values []string, limit int) []string {
	if len(values) == 0 || limit <= 0 {
		return nil
	}
	out := make([]string, 0, min(len(values), limit))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, duplicate := seen[value]; duplicate {
			continue
		}
		if len(out) >= limit {
			break
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func cloneRuntimeCheckpoint(in *RuntimeCheckpoint) *RuntimeCheckpoint {
	if in == nil {
		return nil
	}
	out := *in
	out.ModifiedFiles = append([]string(nil), in.ModifiedFiles...)
	out.VerificationCommands = append([]string(nil), in.VerificationCommands...)
	out.ActiveLeases = append([]RuntimeLease(nil), in.ActiveLeases...)
	out.OpenGaps = append([]agent.ProofGap(nil), in.OpenGaps...)
	return &out
}

// runtimeLeaseLabel renders the held leases for a resume directive.
func runtimeLeaseLabel(leases []RuntimeLease) string {
	if len(leases) == 0 {
		return ""
	}
	parts := make([]string, 0, len(leases))
	for _, lease := range leases {
		desc := strings.TrimSpace(lease.Purpose)
		if desc == "" {
			desc = "runtime lease"
		}
		if lease.JobID != "" {
			desc = lease.JobID + " " + desc
		}
		if lease.Port > 0 {
			desc = fmt.Sprintf("%s (port %d)", desc, lease.Port)
		}
		parts = append(parts, desc)
	}
	return strings.Join(parts, ", ")
}
