package agent

// TrajectoryStatus is the graduated control-plane verdict on whether a model
// trajectory is still making meaningful progress.
//
// It is derived from observed tool outcomes and state transitions, never from
// model identity, provider name, or generated wording. NORMAL permits ordinary
// work, SUSPICIOUS adds bounded feedback while keeping the surface open, and
// CONFIRMED_LOOP blocks autonomous continuation.
type TrajectoryStatus string

// Trajectory liveness statuses.
const (
	// TrajectoryNormal means meaningful progress is present or no repeated
	// non-progressing strategy has been established.
	TrajectoryNormal TrajectoryStatus = "NORMAL"
	// TrajectorySuspicious means repeated strategy, repeated failure, or an
	// oscillating pattern was observed without enough evidence to stop yet.
	TrajectorySuspicious TrajectoryStatus = "SUSPICIOUS"
	// TrajectoryConfirmedLoop means the trajectory repeatedly failed to make
	// meaningful progress and the control plane must stop autonomous
	// continuation.
	TrajectoryConfirmedLoop TrajectoryStatus = "CONFIRMED_LOOP"
)

// LivenessStopReason names why a confirmed non-progressing trajectory stopped.
type LivenessStopReason string

// Liveness stop reasons.
const (
	// LivenessStopNone means liveness did not own the stop.
	LivenessStopNone LivenessStopReason = ""
	// LivenessStopNoProgress means consecutive attempts made no meaningful
	// progress without a confirmed repeated-strategy loop.
	LivenessStopNoProgress LivenessStopReason = "NO_PROGRESS"
	// LivenessStopModelLoop means a repeated strategy or oscillation with no
	// meaningful progress was confirmed.
	LivenessStopModelLoop LivenessStopReason = "MODEL_LOOP"
)

// TrajectoryLiveness is the compact, explainable liveness record attached to
// one projection audit.
//
// It is audit/telemetry evidence, never authority: the terminal transition it
// explains is already carried by the projection's terminal verdict and the
// durable task review/conclusion. It deliberately contains no model or provider
// identity so identical trajectories classify identically across models.
type TrajectoryLiveness struct {
	// Status is the graduated verdict.
	Status TrajectoryStatus `json:"status"`
	// RepeatedStrategy reports the same normalized action strategy repeated
	// without meaningful progress.
	RepeatedStrategy bool `json:"repeated_strategy,omitempty"`
	// RepeatedFailure reports the same failure class repeated on that strategy.
	RepeatedFailure bool `json:"repeated_failure,omitempty"`
	// Oscillating reports an A/B (or bounded cyclic) strategy pattern without
	// meaningful progress.
	Oscillating bool `json:"oscillating,omitempty"`
	// MeaningfulProgress reports whether the latest completed observation
	// advanced the task boundary.
	MeaningfulProgress bool `json:"meaningful_progress"`
	// Attempts is the number of consecutive completed turns without meaningful
	// progress in the current window.
	Attempts int `json:"attempts,omitempty"`
	// LastProgressTurn is the 1-based completed-turn position of the last
	// meaningful progress, or zero before any was observed.
	LastProgressTurn int `json:"last_progress_turn,omitempty"`
	// StopReason is set only when liveness owns the stop decision.
	StopReason LivenessStopReason `json:"stop_reason,omitempty"`
	// Strategy is the bounded normalized strategy identity that repeated.
	Strategy string `json:"strategy,omitempty"`
	// FailureClass is the repeated failure category, if any.
	FailureClass string `json:"failure_class,omitempty"`
}
