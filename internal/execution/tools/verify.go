package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/execution/agenttx"
	"github.com/PizenLabs/ohgo/internal/execution/sandbox"
)

// Verification defaults and hard bounds.
const (
	DefaultVerifyReadinessTimeout = 15 * time.Second
	MaxVerifyReadinessTimeout     = 60 * time.Second
	DefaultVerifyCheckTimeout     = 30 * time.Second
	MaxVerifyCheckTimeout         = 5 * time.Minute
	DefaultVerifyBodyBytes        = 1 << 20
	MaxVerifyBodyBytes            = 4 << 20
	DefaultVerifyOutputBytes      = 1 << 20
	MaxVerifyChecks               = 8
	MaxVerifyConcurrency          = 4
	verifyStopGrace               = 2 * time.Second
	verifyPollInterval            = 25 * time.Millisecond
	verifyEvidenceTailBytes       = 2000
)

// VerifyTool is the structured execution primitive for a verification plan.
//
// It owns the mechanical lifecycle the model should not orchestrate by hand:
// start a service in its own process group, wait for a declared readiness
// condition, run independent checks (HTTP, optional headless browser, command),
// collect bounded evidence, and stop the service on every exit path. It never
// marks an objective complete by itself: the result carries the same
// Executes/Finished/Verifies evidence every other capability uses, and the
// completion evaluator still decides.
type VerifyTool struct {
	Base
	// Root is the workspace the plan runs in.
	Root string
	// Now is the clock seam. Nil uses time.Now.
	Now func() time.Time
	// BrowserPath optionally overrides the headless browser binary. Empty
	// means discover one at call time; absence is an unsupported optional
	// capability, not a failure of the rest of the plan.
	BrowserPath string
	// GeometryProbe measures selectors at one viewport. Nil uses the headless
	// browser through the DevTools protocol. Tests substitute it to assert the
	// measurement contract without launching a browser.
	GeometryProbe func(ctx context.Context, rawURL string, viewport verifyViewport, selectors []string, motion *verifyMotionSpec, timeout time.Duration) (verifyGeometryProbeResult, error)
	// Transactions is the optional active workspace transaction shared by the
	// execution tools. While it holds a shadow, verification runs against
	// those staged bytes and the evidence is bound to the transaction id.
	Transactions *agenttx.Session
	// Leases is the shared runtime-resource registry. A service declared with
	// a {port} placeholder receives a runtime-owned loopback port from it and
	// releases the lease when the owned service stops. Nil keeps the plan on
	// explicit ports without a shared registry.
	Leases *RuntimeLeases
}

// RuntimeLeasesSnapshot returns a copy of the leases currently held by this
// verify tool, for a checkpoint snapshot.
func (t *VerifyTool) RuntimeLeasesSnapshot() []RuntimeLease {
	if t == nil || t.Leases == nil {
		return nil
	}
	return t.Leases.Snapshot()
}

// allocateServicePort returns a runtime-owned loopback port for a service
// command. With a shared registry the port is leased to the task; without one
// it is allocated directly so a {port} plan still works in isolation.
func (t *VerifyTool) allocateServicePort(taskID, purpose string) (RuntimeLease, error) {
	if t.Leases == nil {
		t.Leases = NewRuntimeLeases()
	}
	return t.Leases.AllocatePort(taskID, purpose, "")
}

// releaseServiceLease drops a service lease when it is not held by the shared
// registry (the nil-registry path) or releases it from the shared registry.
func (t *VerifyTool) releaseServiceLease(leaseID string) {
	if t == nil || strings.TrimSpace(leaseID) == "" {
		return
	}
	if t.Leases != nil {
		t.Leases.Release(leaseID)
	}
}

// workspace reports the root this verification call observes and, when an
// active transaction shadow is present, its identity.
func (t *VerifyTool) workspace() (root, txID string) {
	root = t.Root
	if t != nil && t.Transactions != nil {
		if active, ok := t.Transactions.Active(); ok {
			return active.ShadowRoot, active.TxID
		}
	}
	return root, ""
}

// NewVerifyTool returns the verification capability for one workspace.
func NewVerifyTool(root string) *VerifyTool {
	tool := &VerifyTool{Root: root, Now: time.Now, Leases: NewRuntimeLeases()}
	tool.Base = NewBase("verify",
		"Run a verification plan with deterministic lifecycle ownership: "+
			"optionally start a service, wait for HTTP/TCP/output/process "+
			"readiness, run HTTP, command, or headless-browser checks, then stop "+
			"the service and return structured evidence. Prefer this over starting "+
			"a server and polling it by hand; a page already served needs no "+
			"service block, so give each check its URL. Browser checks report "+
			"unsupported without a headless browser and can measure geometry, "+
			"motion presence or absence, and resolved appearance. measure reports box "+
			"values without asserting; browser checks emulate the default motion "+
			"preference. Derive the service command from the project's own run "+
			"configuration (manifest scripts, Makefile, README run instructions) "+
			"or from a build artifact the run observed; never guess a framework "+
			"default. A script check runs a deterministic Playwright/Node/shell "+
			"command; set assertion=interaction when the script performs an "+
			"explicit state-transition assertion and exits non-zero on failure, "+
			"which carries labeled scripted interaction evidence (the script "+
			"authored the assertion, not the runtime's browser observation). "+
			"An identical plan that already passed at the current "+
			"workspace state is not re-run: answer from that result.",
		map[string]any{
			"type":                 "object",
			"additionalProperties": false,
			"properties": map[string]any{
				"service": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					"required":             []string{"command"},
					"properties": map[string]any{
						"command": map[string]any{
							"type":        "string",
							"minLength":   1,
							"description": "Long-running service command, for example \"npx live-server\". A {port} placeholder receives a runtime-owned free loopback port (for example \"python3 -m http.server {port}\"); prefer it over a hardcoded port unless the user or the project requires a fixed one.",
						},
						"cwd": map[string]any{
							"type":        "string",
							"description": "Working directory, workspace-relative or an absolute path inside the workspace.",
						},
						"readiness": map[string]any{
							"type":                 "object",
							"additionalProperties": false,
							"properties": map[string]any{
								"kind": map[string]any{
									"type":        "string",
									"enum":        []any{"http", "tcp", "output", "process"},
									"description": "Readiness signal. Defaults to http; a missing URL is discovered from service output.",
								},
								"url": map[string]any{
									"type":        "string",
									"description": "Explicit loopback readiness URL. {url} and {port} expand from the service's advertised address; omit to discover the advertised URL.",
								},
								"expect": map[string]any{
									"type":        "string",
									"description": "Literal output text for output readiness.",
								},
								"timeout_ms": map[string]any{
									"type":    "integer",
									"minimum": 1.0,
									"maximum": float64(MaxVerifyReadinessTimeout.Milliseconds()),
								},
							},
						},
					},
				},
				"checks": map[string]any{
					"type":        "array",
					"maxItems":    float64(MaxVerifyChecks),
					"description": "Independent checks that run only after readiness. At least one check or a service is required.",
					"items": map[string]any{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"kind"},
						"properties": map[string]any{
							"kind": map[string]any{
								"type": "string",
								"enum": []any{"http", "browser", "command", "script"},
							},
							"assertion": map[string]any{
								"type": "string",
								"enum": []any{"interaction"},
								"description": "For script checks: declare that the command is an explicit state-transition assertion " +
									"(for example a Playwright or Node script that exits non-zero unless a click/press changed the expected state). " +
									"A passing script then carries labeled scripted interaction evidence. Use this when browser_live cannot complete the interaction.",
							},
							"name": map[string]any{
								"type": "string", "description": "Short label for this check.",
							},
							"url": map[string]any{
								"type": "string",
								"description": "Loopback URL. {url} expands to the service origin (scheme://host:port), " +
									"so {url}/index.html is always valid; {port} expands to its port. " +
									"An omitted URL defaults to the readiness page.",
							},
							"status": map[string]any{
								"type":        "integer",
								"description": "Exact HTTP status. Omit to accept any 2xx response.",
							},
							"contains": map[string]any{
								"description": "Literal strings the HTTP response body or extracted browser page text must contain. Browser text ignores markup and normalizes whitespace across element boundaries. A single string is accepted as a one-element list.",
								"anyOf": []any{
									map[string]any{"type": "string"},
									map[string]any{
										"type":     "array",
										"items":    map[string]any{"type": "string"},
										"maxItems": float64(16),
									},
								},
							},
							"viewports":  verifyViewportsSchema(),
							"geometry":   verifyGeometrySchema(),
							"motion":     verifyMotionSchema(),
							"measure":    verifyMeasureSchema(),
							"appearance": verifyAppearanceSchema(),
							"command": map[string]any{
								"type": "string",
								"description": "Command for a command or script check. For a script check, {url} and {port} " +
									"expand to the service origin and port (also exported as VERIFY_URL and VERIFY_PORT), so a " +
									"Playwright/Node script can open the live target and exit non-zero when its explicit assertion fails.",
							},
							"timeout_ms": map[string]any{
								"type":    "integer",
								"minimum": 1.0,
								"maximum": float64(MaxVerifyCheckTimeout.Milliseconds()),
							},
						},
					},
				},
				"parallel": map[string]any{
					"type":        "boolean",
					"description": "Run independent checks concurrently after readiness (default true, capped).",
				},
				"candidate": map[string]any{
					"type":        "string",
					"description": "Target candidate id from the targets tool. Binds this observation to the enumerated component.",
				},
				"reference": map[string]any{
					"type":        "string",
					"description": "Reference artifact the candidate was matched against, for example the @image name.",
				},
			},
		},
		agent.Approval{Tier: agent.TierExec, Reason: "starts a bounded service and runs verification checks"},
	)
	tool.SetActionClasses(agent.ActionExecute)
	// A service owns a port and a process group. Running two plans together
	// would make port readiness and cleanup nondeterministic, so verification
	// drains the batch like a foreground shell.
	tool.SetExclusive(true)
	return tool
}

// Capability refines the invocation tier from the commands it will run. A
// mutating service or check is a write so FUZZ cannot use verification as a
// back door; an HTTP-only plan remains execution.
func (t *VerifyTool) Capability(args map[string]any) agent.Tier {
	for _, command := range verifyCommands(args) {
		if commandCapabilityInRoot(command, t.Root) == agent.TierWrite {
			return agent.TierWrite
		}
	}
	return agent.TierExec
}

// ReadOnlyExecution implements agent.ReadOnlyExecutionReporter. A plan whose
// checks are browser/HTTP assertions only samples the served result; the
// service it launches is not an opaque mutation. A command check is an
// arbitrary process: the classifier may not name its write (an inline script),
// so the journal must cover it. Treating the whole plan as read-only made a
// shell rewrite performed by a check invisible to completion.
func (t *VerifyTool) ReadOnlyExecution(args map[string]any) bool {
	return len(verifyCheckCommands(args)) == 0
}

// VerificationSignature identifies one plan's semantic arguments. Two calls
// that assert the same propositions with a different check label or a
// restarted service port are the same plan; the loop binds this identity to a
// content hash so an unchanged workspace replays the recorded pass.
func (t *VerifyTool) VerificationSignature(args map[string]any) (string, bool) {
	if t == nil {
		return "", false
	}
	signature := agent.CallSignature(t.Name(), normalizeVerifyReplayArgs(args))
	if _, txID := t.workspace(); txID != "" {
		signature += "|tx:" + txID
	}
	return signature, true
}

// verifyCheckCommands returns the command checks in a verify plan. Service
// commands are excluded: the service is the observation fixture, not a check.
func verifyCheckCommands(args map[string]any) []string {
	checks, ok := args["checks"].([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, raw := range checks {
		check, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if command, ok := check["command"].(string); ok && strings.TrimSpace(command) != "" {
			out = append(out, command)
		}
	}
	return out
}

// verifyCommands collects every command the plan could execute.
func verifyCommands(args map[string]any) []string {
	var out []string
	if service, ok := args["service"].(map[string]any); ok {
		if command, ok := service["command"].(string); ok && strings.TrimSpace(command) != "" {
			out = append(out, command)
		}
	}
	if checks, ok := args["checks"].([]any); ok {
		for _, raw := range checks {
			check, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if command, ok := check["command"].(string); ok && strings.TrimSpace(command) != "" {
				out = append(out, command)
			}
		}
	}
	return out
}

// Execute implements agent.Tool.
func (t *VerifyTool) Execute(ctx agent.Context, args map[string]any) agent.Result {
	return t.execute(ctx, args)
}

// ValidateArguments gives the model one actionable plan-repair hint before
// generic schema validation. Verify arguments are structured control data, so
// a missing kind or empty plan should name the field to fix rather than
// produce a pointer-heavy schema error that invites another blind retry.
func (t *VerifyTool) ValidateArguments(args map[string]any) error {
	if _, err := parseVerifyPlan(args); err != nil {
		return fmt.Errorf("%v; nothing executed. Correct the plan fields and retry", err)
	}
	return nil
}

func (t *VerifyTool) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// verifyPlan is the validated internal form of one plan.
type verifyPlan struct {
	Service   *verifyServicePlan
	Checks    []verifyCheckPlan
	Parallel  bool
	Candidate string
	Reference string
}

type verifyServicePlan struct {
	Command   string
	Dir       string
	Readiness verifyReadiness
}

type verifyReadiness struct {
	Kind    string
	URL     string
	Expect  string
	Timeout time.Duration
}

type verifyCheckPlan struct {
	Kind       string
	Name       string
	URL        string
	Status     int
	Contains   []string
	Viewports  []verifyViewport
	Geometry   []verifyGeometryAssertion
	Motion     *verifyMotionSpec
	Measure    []string
	Appearance []verifyAppearanceAssertion
	Command    string
	// Assertion is the explicit claim a script check makes: "interaction"
	// means the script's exit status asserts a state transition. Empty means
	// the script is a plain command check.
	Assertion string
	Timeout   time.Duration
	// Notes are plan-normalization warnings the check must surface in its
	// result, so a narrowed plan is visible instead of looking fully satisfied.
	Notes []string
}

type verifyServiceState string

const (
	verifyStarting verifyServiceState = "STARTING"
	verifyRunning  verifyServiceState = "RUNNING"
	verifyReady    verifyServiceState = "READY"
	verifyFailed   verifyServiceState = "FAILED"
	verifyStopping verifyServiceState = "STOPPING"
	verifyStopped  verifyServiceState = "STOPPED"
	verifyTimedOut verifyServiceState = "TIMED_OUT"
)

// verifyService is one owned process and its bounded output.
type verifyService struct {
	command string
	dir     string
	cmd     *exec.Cmd
	output  *boundedOutput
	done    chan struct{}
	waitErr error

	mu          sync.Mutex
	state       verifyServiceState
	baseURL     string
	startedAt   time.Time
	readyAt     time.Time
	stoppedAt   time.Time
	termination string
	// onStop releases the runtime lease this service was given (a dynamic
	// {port}). It runs once at the first terminal stop, including failure
	// paths before readiness.
	onStop func()
}

// boundedOutput is a thread-safe, byte-bounded combined output buffer.
type boundedOutput struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func newBoundedOutput(limit int) *boundedOutput {
	if limit <= 0 {
		limit = DefaultVerifyOutputBytes
	}
	return &boundedOutput{limit: limit}
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len()+len(p) > b.limit {
		overflow := b.buf.Len() + len(p) - b.limit
		kept := b.buf.Bytes()
		if overflow > len(kept) {
			overflow = len(kept)
		}
		rest := append([]byte(nil), kept[overflow:]...)
		b.buf.Reset()
		b.buf.Write(rest)
		b.truncated = true
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *boundedOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *boundedOutput) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}

// Tail returns the last n bytes without mutating the retained evidence.
func (b *boundedOutput) Tail(n int) string {
	text := b.String()
	if n <= 0 || len(text) <= n {
		return text
	}
	return text[len(text)-n:]
}

func (t *VerifyTool) execute(ctx agent.Context, args map[string]any) agent.Result {
	if ctx.Ctx == nil {
		ctx.Ctx = context.Background()
	}
	if err := checkCancelled(ctx.Ctx); err != nil {
		return verifyFailure(agent.ToolFailureCancelled, "verification cancelled", false, false, nil)
	}
	plan, err := parseVerifyPlan(args)
	if err != nil {
		return agent.Result{
			Text:         "invalid verification plan: " + err.Error(),
			IsError:      true,
			FailureClass: agent.ToolFailureInvalidArgument,
		}
	}
	started := t.now()
	_, txID := t.workspace()
	details := map[string]any{
		"verification": map[string]any{
			"status": "STARTING",
		},
	}
	if txID != "" {
		details["transaction_id"] = txID
	}
	var service *verifyService
	if plan.Service != nil {
		running, startErr := t.startService(ctx, *plan.Service)
		if startErr != nil {
			details["verification"] = map[string]any{
				"status":  "FAILED",
				"service": startErr.details,
			}
			class := agent.ToolFailureStart
			if startErr.refused {
				class = ""
				if endpoint := detailText(startErr.details, "endpoint"); endpoint != "" {
					if retry, ok := verifyRetryWithoutService(args, endpoint); ok {
						startErr.text += "\nretry without the service block:\n" + retry
					}
				}
			}
			return agent.Result{
				Text:         startErr.text,
				IsError:      true,
				Executes:     startErr.executed,
				Finished:     startErr.executed,
				FailureClass: class,
				Refused:      startErr.refused,
				Details:      details,
			}
		}
		service = running
		defer service.stop(verifyStopped)
	}

	results := t.runChecks(ctx, plan, service, details)
	verdict := verificationVerdict(results)
	if service != nil && service.exited() && verdict.Status == "PASS" {
		// A declared long-running service that exited while checks were running
		// did not provide a stable observation, even when its exit code was 0
		// and a fast check happened to pass first. Cleanup had not started yet,
		// so this is a runtime failure, not a normal stop.
		verdict = verificationOutcome{
			Status:       "FAIL",
			FailureClass: agent.ToolFailureRuntime,
			Detail:       fmt.Sprintf("service exited during verification with code %d", service.exitCode()),
		}
	}
	cleanup := "no service"
	if service != nil {
		before := service.stateValue()
		service.stop(verifyStopped)
		cleanup = fmt.Sprintf("stopped pid %d", service.pid())
		if before == verifyTimedOut {
			cleanup = "timed out and killed"
		}
	}
	elapsed := t.now().Sub(started)
	text := renderVerification(plan, service, results, verdict, cleanup, elapsed)
	if verdict.Status == "PASS" && !anyCheckAsserts(results) {
		// The measurement is a legitimate observation, but it is not a
		// verification. Saying only PASS made a model repeat the same
		// measurement while the control plane correctly refused to count it.
		text += "\nreview: this plan only measured the page; a measurement is an observation, not verification evidence. " +
			"Add an expected value (contains, geometry min/max, or motion) and rerun.\n"
	}
	verification := verificationEvidence(plan, results)
	if verification != nil {
		verification.CandidateID = plan.Candidate
		verification.Reference = plan.Reference
		if txID != "" {
			verification.TransactionID = txID
		}
	}

	base := agent.Result{
		Text:          text,
		Details:       details,
		Executes:      service != nil || anyCommandCheck(results),
		Finished:      true,
		Verifies:      verdict.Status == "PASS" && anyCheckAsserts(results),
		Verification:  verification,
		Mutates:       anyCheckMutated(results) && txID == "",
		TransactionID: txID,
	}
	if service != nil && verdict.Status == "PASS" && anyCheckAsserts(results) {
		// A passing plan with a service is the observation a runtime objective
		// needs: the process reached readiness, checks ran against it while it
		// was alive, and it did not exit mid-verification (a PASS whose service
		// exited is downgraded above). A finished command without this is not
		// the same evidence. A measurement-only plan asserts nothing, so it
		// cannot establish a runtime objective either.
		if passed := passedChecks(results); passed > 0 {
			base.Runtime = &agent.RuntimeEvidence{
				Command: plan.Service.Command,
				URL:     observedRuntimeURL(service, results),
				PID:     service.pid(),
				Checks:  passed,
			}
		}
	}
	if verdict.Status == "PASS" {
		details["verification"] = verificationDetails(plan, service, results, verdict, cleanup, elapsed)
		return base
	}
	base.IsError = true
	base.FailureClass = verdict.FailureClass
	if verdict.Status == "FAIL" && verdict.FailureClass == agent.ToolFailureVerification {
		// A failed assertion is a successful diagnosis of the target's
		// condition. Keeping it separate from Verification makes the
		// pre-change observation usable without letting it satisfy the
		// post-change obligation.
		base.Diagnosis = verification
	}
	details["verification"] = verificationDetails(plan, service, results, verdict, cleanup, elapsed)
	return base
}

// verifyStartError carries the truth of a failed start without pretending a
// process executed when it never did.
type verifyStartError struct {
	text     string
	details  map[string]any
	executed bool
	// refused marks a control decision about this plan rather than a failed
	// capability. The workspace cannot perform the invocation as written, and
	// the capability re-probes the precondition on the next call, so the
	// failure ledger must not remember the invocation and refuse an identical
	// retry after the environment changed.
	refused bool
}

func (t *VerifyTool) startService(ctx agent.Context, plan verifyServicePlan) (*verifyService, *verifyStartError) {
	root, txID := t.workspace()
	dir, err := t.resolveDir(plan.Dir)
	if err != nil {
		return nil, &verifyStartError{text: "invalid service directory: " + err.Error(), details: map[string]any{"state": string(verifyFailed)}}
	}
	// A service command is arbitrary shell text supplied by the model. It
	// crosses the same workspace boundary as a bash call: a relative path is
	// resolved in the service directory, and a target outside the workspace is
	// refused before the process exists. Authorization is checked against the
	// host workspace root even when the process runs in a transaction shadow;
	// absolute workspace references are then rebased into that shadow.
	if target, outside := OutsideWorkspaceMutation(plan.Command, t.Root); outside {
		return nil, &verifyStartError{
			text:    fmt.Sprintf("service refused: %q is outside the workspace and outside the temporary execution area", target),
			details: map[string]any{"state": string(verifyFailed), "command": plan.Command},
		}
	}
	if target, outside := OutsideWorkspaceRead(plan.Command, t.Root); outside {
		return nil, &verifyStartError{
			text:    fmt.Sprintf("service refused: %q is outside the workspace and cannot be read from this session", target),
			details: map[string]any{"state": string(verifyFailed), "command": plan.Command},
		}
	}
	readiness := plan.Readiness
	serviceCommand := plan.Command
	if txID != "" {
		if rebased, _, changed := agenttx.RebaseWorkspaceCommand(plan.Command, t.Root, t.Root, root); changed {
			serviceCommand = rebased
		}
	}
	// A {port} placeholder in the service command asks the runtime to pick a
	// free loopback port and lease it to the task. Hardcoded ports collide
	// with stale servers and other projects; the lease is released when the
	// owned service stops, so the next plan sees a clean registry.
	leaseID := ""
	releaseLease := func() {
		if leaseID != "" {
			t.releaseServiceLease(leaseID)
			leaseID = ""
		}
	}
	if strings.Contains(serviceCommand, "{port}") {
		lease, allocateErr := t.allocateServicePort(strings.TrimSpace(ctx.TaskID), "verify service")
		if allocateErr != nil {
			return nil, &verifyStartError{
				text:    fmt.Sprintf("service refused: %v", allocateErr),
				details: map[string]any{"state": string(verifyFailed), "command": plan.Command, "environmentBlocked": true, "blocker": "port_unavailable"},
			}
		}
		leaseID = lease.ID
		port := strconv.Itoa(lease.Port)
		serviceCommand = strings.ReplaceAll(serviceCommand, "{port}", port)
		readiness.URL = strings.ReplaceAll(readiness.URL, "{port}", port)
	}
	// A declared service owns its readiness endpoint. Record whether
	// something already accepts connections there before the service starts.
	// If it does, readiness and every check would observe that process instead
	// of the one this plan starts: a stale server or another project's port
	// would become a false pass for this workspace. The decision waits until
	// readiness because a service may legitimately advertise an endpoint that
	// a harness already serves for it.
	endpoint := readinessEndpoint(readiness)
	endpointPreexisting := endpoint != "" && probeTCP(ctx.Ctx, endpoint) == nil
	cmd, err := sandbox.Command(ctx.Ctx, sandbox.Spec{
		Argv:     []string{"sh", "-c", serviceCommand},
		Dir:      dir,
		Root:     root,
		ReadOnly: ctx.ReadOnly,
	})
	if err != nil {
		releaseLease()
		return nil, &verifyStartError{
			text:    "service refused: " + err.Error(),
			details: map[string]any{"state": string(verifyFailed), "command": plan.Command},
		}
	}
	sandbox.Configure(cmd)
	output := newBoundedOutput(DefaultVerifyOutputBytes)
	cmd.Stdout = output
	cmd.Stderr = output
	service := &verifyService{
		command: serviceCommand,
		dir:     dir,
		cmd:     cmd,
		output:  output,
		done:    make(chan struct{}),
		state:   verifyStarting,
		onStop:  releaseLease,
	}
	if err := cmd.Start(); err != nil {
		releaseLease()
		return nil, &verifyStartError{
			text:    fmt.Sprintf("service failed to start: %v\n$ %s", err, plan.Command),
			details: map[string]any{"state": string(verifyFailed), "command": plan.Command, "error": err.Error()},
		}
	}
	service.startedAt = t.now()
	t.setServiceState(service, verifyRunning)
	go func() {
		service.waitErr = cmd.Wait()
		close(service.done)
	}()

	if err := t.waitReady(ctx, service, readiness); err != nil {
		executed := true
		stderr := service.output.Tail(verifyEvidenceTailBytes)
		state := verifyFailed
		if service.stateValue() == verifyTimedOut {
			state = verifyTimedOut
		}
		detail := map[string]any{
			"state":     string(state),
			"command":   plan.Command,
			"pid":       service.pid(),
			"stderr":    stderr,
			"truncated": service.output.Truncated(),
		}
		if portInUseOutput(service.output.String()) {
			// A socket collision is an infrastructure bottleneck, not a logic
			// or contract defect. Mark it so the evidence ledger separates it
			// from a failed assertion and directs the model to an ephemeral
			// {port} instead of rewriting the check.
			detail["environmentBlocked"] = true
			detail["blocker"] = "port_occupied"
		}
		service.stop(state)
		text := fmt.Sprintf("service did not become ready: %v\n$ %s", err, plan.Command)
		if service.exited() {
			text = fmt.Sprintf("service exited before readiness: %v\n$ %s", err, plan.Command)
			detail["exitCode"] = service.exitCode()
		}
		if stderr != "" {
			text += "\n\ncaptured output:\n" + stderr
		}
		return nil, &verifyStartError{text: text, details: detail, executed: executed}
	}
	service.mu.Lock()
	service.state = verifyReady
	service.readyAt = t.now()
	service.mu.Unlock()
	if endpointPreexisting && !waitServiceEndpoint(service, endpoint, verifyAdvertiseGrace) {
		service.stop(verifyFailed)
		endpointURL := "http://" + endpoint
		return nil, &verifyStartError{
			// The endpoint was already served when this plan started, so a
			// PASS would observe a process this run does not own. Name both
			// recoveries: a model that started that server itself (common when
			// it serves a page by hand before checking it) otherwise cannot
			// tell that a service block is optional or which process holds
			// the port, and repeats the same plan until the run gives up.
			text: fmt.Sprintf("service refused: readiness endpoint %s was already accepting connections before the service started "+
				"and the service did not advertise it; refusing to observe a process this plan does not own. "+
				"Stop the process on %s and retry, omit the service block and name %s in each check to verify the endpoint that is already running, "+
				"or declare the service command with {port} so the runtime assigns a free loopback port. "+
				"verify remains available: call it again without a service block; do not use bash to probe the endpoint.",
				endpoint, endpointURL, endpointURL),
			details: map[string]any{
				"state":              string(verifyFailed),
				"command":            plan.Command,
				"endpoint":           endpoint,
				"environmentBlocked": true,
				"blocker":            "port_occupied",
			},
			executed: true,
			// The plan named an endpoint it cannot own. Nothing about the
			// verify capability is unavailable, and the ownership probe runs
			// again on the next call, so a model that stops the holder or
			// drops the service block must be allowed to replay the same plan.
			// Recording an execution failure would refuse that identical plan
			// forever and leave the change unverifiable.
			refused: true,
		}
	}
	return service, nil
}

// verifyAdvertiseGrace bounds how long a service gets to name the endpoint it
// owns after readiness. It is paid only when the endpoint was already
// accepting connections before the service started, so the common case adds no
// latency.
const verifyAdvertiseGrace = time.Second

// portInUseOutput reports whether captured service output names a socket
// collision. It is a narrow infrastructure classification: only the standard
// bind-failure phrases count, never arbitrary text that happens to mention a
// port.
func portInUseOutput(output string) bool {
	lower := strings.ToLower(output)
	return strings.Contains(lower, "address already in use") ||
		strings.Contains(lower, "eaddrinuse") ||
		strings.Contains(lower, "only one usage of each socket address")
}

// detailText returns a trimmed string detail from a start error.
func detailText(details map[string]any, key string) string {
	value, _ := details[key].(string)
	return strings.TrimSpace(value)
}

// verifyRetryWithoutService converts a refused service plan into the checks it
// already carried, targeting the endpoint that is already accepting. It never
// claims the endpoint: the caller only suggests the same assertions without a
// service block, which is the documented safe way to verify a server the plan
// did not start.
//
// The JSON is returned only when it fits the compact evidence budget. A plan
// with many checks already got the textual recovery in the refusal; repeating
// a truncated JSON document would be less usable than the endpoint alone.
func verifyRetryWithoutService(args map[string]any, endpoint string) (string, bool) {
	raw, ok := args["checks"].([]any)
	if !ok || len(raw) == 0 {
		return "", false
	}
	base := "http://" + endpoint
	checks := make([]any, 0, len(raw))
	for _, item := range raw {
		check, ok := item.(map[string]any)
		if !ok {
			return "", false
		}
		copied := make(map[string]any, len(check))
		for key, value := range check {
			copied[key] = value
		}
		kind, _ := copied["kind"].(string)
		if kind != "command" {
			url, _ := copied["url"].(string)
			copied["url"] = absoluteVerifyRetryURL(url, base)
		}
		if kind == "script" {
			if command, ok := copied["command"].(string); ok {
				copied["command"] = absoluteVerifyRetryCommand(command, base)
			}
		}
		checks = append(checks, copied)
	}
	encoded, err := json.Marshal(map[string]any{"checks": checks})
	if err != nil || len(encoded) > 1200 {
		return "", false
	}
	return string(encoded), true
}

// absoluteVerifyRetryCommand folds the service placeholders in a script check
// command to the endpoint that is already accepting, so the retry JSON works
// without a service block.
func absoluteVerifyRetryCommand(command, base string) string {
	command = strings.ReplaceAll(command, "{url}", strings.TrimSuffix(base, "/"))
	if parsed, err := url.Parse(base); err == nil {
		if port := parsed.Port(); port != "" {
			command = strings.ReplaceAll(command, "{port}", port)
		}
	}
	return command
}

// absoluteVerifyRetryURL rewrites a service-relative check URL against the
// endpoint that is already accepting. An absolute URL is left untouched; the
// caller's assertions, not this rewrite, decide what the endpoint must serve.
func absoluteVerifyRetryURL(raw, base string) string {
	value := strings.TrimSpace(strings.ReplaceAll(raw, "{url}", base))
	switch {
	case value == "":
		return base + "/"
	case strings.HasPrefix(value, "http://"), strings.HasPrefix(value, "https://"):
		return value
	case strings.HasPrefix(value, "/"):
		return base + value
	default:
		return base + "/" + value
	}
}

// waitServiceEndpoint reports whether the service advertises endpoint within
// timeout. A service that advertises the endpoint is asserting ownership; one
// that does not may be failing to bind while readiness observed a stale
// process.
func waitServiceEndpoint(service *verifyService, endpoint string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if serviceAdvertisesEndpoint(service.output.String(), endpoint) {
			return true
		}
		if service.exited() || time.Now().After(deadline) {
			return false
		}
		time.Sleep(verifyPollInterval)
	}
}

// serviceAdvertisesEndpoint matches every advertised URL against the
// normalized endpoint, so a service that names localhost, 0.0.0.0, or an IPv6
// loopback still matches the endpoint readiness will probe. A bare port
// mention is deliberately not ownership: an error such as "port 8080 is
// already in use" names the same port without the service having bound it.
func serviceAdvertisesEndpoint(output, endpoint string) bool {
	for _, match := range advertisedURL.FindAllString(output, -1) {
		if parsed, err := loopbackURL(match); err == nil && parsed.Host == endpoint {
			return true
		}
	}
	return false
}

func (t *VerifyTool) resolveDir(raw string) (string, error) {
	root, _ := t.workspace()
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return root, nil
	}
	// A model may name the workspace by its absolute path. The boundary is
	// containment, not spelling: resolveWorkspacePath rebases an absolute host
	// path into the active transaction shadow and rejects anything that
	// escapes the workspace.
	path, err := resolveWorkspacePath(t.Root, root, raw)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is not a directory", raw)
	}
	return path, nil
}

func (t *VerifyTool) setServiceState(service *verifyService, state verifyServiceState) {
	service.mu.Lock()
	service.state = state
	service.mu.Unlock()
}

func (s *verifyService) stateValue() verifyServiceState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

func (s *verifyService) setBaseURL(raw string) {
	s.mu.Lock()
	s.baseURL = raw
	s.mu.Unlock()
}

func (s *verifyService) base() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.baseURL
}

func (s *verifyService) pid() int {
	if s == nil || s.cmd == nil || s.cmd.Process == nil {
		return 0
	}
	return s.cmd.Process.Pid
}

func (s *verifyService) exited() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *verifyService) exitCode() int {
	if !s.exited() || s.waitErr == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(s.waitErr, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

// stop terminates the owned process group. It is idempotent and safe after a
// natural exit; the deferred call in execute is the cleanup guarantee.
func (s *verifyService) stop(state verifyServiceState) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.state == verifyStopped {
		s.mu.Unlock()
		return
	}
	previous := s.state
	s.state = verifyStopping
	release := s.onStop
	s.onStop = nil
	s.mu.Unlock()

	if s.cmd != nil && s.cmd.Process != nil {
		_ = sandbox.Kill(s.cmd)
	}
	select {
	case <-s.done:
	case <-time.After(verifyStopGrace):
	}
	if release != nil {
		release()
	}
	s.mu.Lock()
	s.stoppedAt = time.Now()
	s.state = state
	switch {
	case previous == verifyTimedOut:
		s.termination = "readiness timeout"
	case s.exited():
		s.termination = "process exited before runtime cleanup"
	default:
		s.termination = "stopped by runtime"
	}
	s.mu.Unlock()
}

func (t *VerifyTool) waitReady(ctx agent.Context, service *verifyService, readiness verifyReadiness) error {
	timeout := readiness.Timeout
	if timeout <= 0 {
		timeout = DefaultVerifyReadinessTimeout
	}
	deadline := time.Now().Add(timeout)
	kind := strings.ToLower(strings.TrimSpace(readiness.Kind))
	if kind == "" {
		kind = "http"
	}
	var lastErr error
	for {
		if err := ctx.Ctx.Err(); err != nil {
			return err
		}
		if service.exited() {
			return fmt.Errorf("process exited with code %d", service.exitCode())
		}
		switch kind {
		case "process":
			if time.Since(service.startedAt) >= 100*time.Millisecond {
				return nil
			}
		case "output":
			if strings.TrimSpace(readiness.Expect) == "" {
				return fmt.Errorf("output readiness requires expect")
			}
			if strings.Contains(strings.ToLower(service.output.String()), strings.ToLower(readiness.Expect)) {
				return nil
			}
		case "tcp", "http":
			target := strings.TrimSpace(readiness.URL)
			discovered, advertised := discoverServiceURL(service.output.String())
			if target != "" && (strings.Contains(target, "{url}") || strings.Contains(target, "{port}")) {
				// The readiness URL may use the same service placeholders as a
				// check URL. Without expansion, a model that follows
				// {port}/index.html gets "invalid port :{port}" and never
				// observes the page it was about to test.
				if advertised {
					port := ""
					if parsed, err := url.Parse(discovered); err == nil {
						port = parsed.Port()
					}
					target = expandVerifyURL(target, discovered, port)
				} else {
					target = ""
				}
			}
			if target == "" && advertised {
				target = discovered
			}
			if target == "" {
				// A server can buffer its startup line (Python does when its
				// stdout is not a TTY), so discovery depends on output that
				// never arrives. A port named by the command itself is a
				// deterministic fallback: probe the loopback address the
				// process was asked to bind.
				target = readinessURLFromCommand(service.command)
			}
			if target != "" {
				if kind == "tcp" {
					parsed, err := url.Parse(target)
					if err != nil {
						return fmt.Errorf("readiness URL: %w", err)
					}
					service.setBaseURL(target)
					if err := probeTCP(ctx.Ctx, parsed.Host); err == nil {
						return nil
					} else {
						lastErr = err
					}
				} else if normalized, err := loopbackURL(target); err != nil {
					return err
				} else {
					service.setBaseURL(normalized.String())
					if _, err := probeHTTP(ctx.Ctx, target, DefaultVerifyBodyBytes, time.Second); err == nil {
						return nil
					} else {
						lastErr = err
					}
				}
			}
		default:
			return fmt.Errorf("unknown readiness kind %q", kind)
		}
		if time.Now().After(deadline) {
			detail := "readiness timed out"
			if lastErr != nil {
				detail += ": " + lastErr.Error()
			}
			if (kind == "http" || kind == "tcp") && strings.TrimSpace(readiness.URL) == "" {
				// The hint is only true when the plan had no explicit target.
				// Appending it after an explicit URL failed sent the model to
				// change a URL that was already set.
				detail += " (no loopback service URL was advertised; set readiness.url explicitly)"
			}
			t.setServiceState(service, verifyTimedOut)
			return errors.New(detail)
		}
		select {
		case <-ctx.Ctx.Done():
			return ctx.Ctx.Err()
		case <-service.done:
			return fmt.Errorf("process exited with code %d", service.exitCode())
		case <-time.After(verifyPollInterval):
		}
	}
}

// discoverServiceURL finds the first loopback URL a service advertised.
var advertisedURL = regexp.MustCompile(`(?i)https?://(?:localhost|127\.0\.0\.1|0\.0\.0\.0|\[::1\]):[0-9]{2,5}(?:/[^\s"']*)?`)
var advertisedPort = regexp.MustCompile(`(?i)(?:\bport\s+|\blistening(?:\s+(?:on|at))?\s+|\bserving(?:\s+(?:at|on))?\s+)(?:[a-z]+://)?(?:[^\s:/]+:)?([0-9]{2,5})`)

func discoverServiceURL(output string) (string, bool) {
	if match := advertisedURL.FindString(output); match != "" {
		return match, true
	}
	if match := advertisedPort.FindStringSubmatch(output); len(match) == 2 {
		return "http://127.0.0.1:" + match[1], true
	}
	return "", false
}

// commandPortPatterns read a port the service command itself names. They are
// the deterministic fallback for a process that buffers its startup output:
// the command line already says where it was asked to listen.
//
// There is deliberately no generic ":PORT" form. A command that merely prints
// a URL ("... printf 'serving at http://host:1234' ...") must still wait for
// its own advertisement; treating that URL as readiness would run dependent
// checks before the service finished starting.
var commandPortPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bhttp\.server\s+([0-9]{2,5})\b`),
	regexp.MustCompile(`(?i)\bPORT=([0-9]{2,5})\b`),
	regexp.MustCompile(`(?i)(?:--port(?:=|\s+)|-p(?:=|\s+)|--listen(?:=|\s+)|-l(?:=|\s+))([0-9]{2,5})\b`),
}

// readinessURLFromCommand returns a loopback URL for a port named by the
// command, or "" when the command names no usable port. Port 0 is ephemeral,
// so the actual address is only knowable from the process output.
func readinessURLFromCommand(command string) string {
	for _, pattern := range commandPortPatterns {
		match := pattern.FindStringSubmatch(command)
		if len(match) != 2 {
			continue
		}
		port, err := strconv.Atoi(match[1])
		if err != nil || port <= 0 || port > 65535 {
			continue
		}
		return "http://127.0.0.1:" + match[1]
	}
	return ""
}

// probeHTTP performs one bounded loopback request.
func probeHTTP(ctx context.Context, rawURL string, maxBytes int, timeout time.Duration) (*verifyHTTPObservation, error) {
	target, err := loopbackURL(rawURL)
	if err != nil {
		return nil, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "ohgo-verifier/1")
	response, err := verificationClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if maxBytes <= 0 || maxBytes > MaxVerifyBodyBytes {
		maxBytes = DefaultVerifyBodyBytes
	}
	body, readErr := readBounded(response.Body, maxBytes)
	if readErr != nil {
		return nil, readErr
	}
	return &verifyHTTPObservation{
		URL:         target.String(),
		Status:      response.StatusCode,
		ContentType: response.Header.Get("Content-Type"),
		Body:        body,
		Bytes:       len(body),
	}, nil
}

type verifyHTTPObservation struct {
	URL         string
	Status      int
	ContentType string
	Body        string
	Bytes       int
}

// verificationClient has no proxy and dials only loopback addresses. A
// verification plan is a local observation, never a way to reach the network.
var verificationHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if err := requireLoopbackHost(host); err != nil {
				return nil, err
			}
			dialer := &net.Dialer{Timeout: 5 * time.Second}
			return dialer.DialContext(ctx, network, address)
		},
	},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if _, err := loopbackURL(req.URL.String()); err != nil {
			return err
		}
		return nil
	},
	Timeout: 0,
}

func verificationClient() *http.Client { return verificationHTTPClient }

// loopbackURL validates and normalizes a local verification target.
func loopbackURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty URL")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("URL scheme must be http or https")
	}
	if parsed.User != nil {
		return nil, fmt.Errorf("URL must not carry credentials")
	}
	host := parsed.Hostname()
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	switch strings.ToLower(host) {
	case "localhost":
		host = "127.0.0.1"
	case "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	if err := requireLoopbackHost(host); err != nil {
		return nil, err
	}
	parsed.Host = net.JoinHostPort(host, port)
	parsed.User = nil
	return parsed, nil
}

func requireLoopbackHost(host string) error {
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("verification target %q is not loopback", host)
	}
	return nil
}

// readinessEndpoint returns the explicit loopback TCP endpoint a plan expects
// the service to own. It is empty when the plan cannot name one before the
// process starts: a discovered URL, a placeholder, or output/process
// readiness. Only an explicit host and non-zero port can be preflighted.
func readinessEndpoint(readiness verifyReadiness) string {
	kind := strings.ToLower(strings.TrimSpace(readiness.Kind))
	if kind == "" {
		kind = "http"
	}
	raw := strings.TrimSpace(readiness.URL)
	if raw == "" || strings.Contains(raw, "{") {
		return ""
	}
	var host, port string
	switch kind {
	case "http":
		parsed, err := loopbackURL(raw)
		if err != nil {
			return ""
		}
		host, port = parsed.Hostname(), parsed.Port()
	case "tcp":
		if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" {
			host, port, _ = net.SplitHostPort(parsed.Host)
		}
		if host == "" {
			host, port, _ = net.SplitHostPort(raw)
		}
	default:
		return ""
	}
	if host == "" || port == "" || port == "0" {
		return ""
	}
	if err := requireLoopbackHost(host); err != nil {
		return ""
	}
	return net.JoinHostPort(host, port)
}

func probeTCP(ctx context.Context, address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		// A URL without a port is not a TCP readiness target.
		return err
	}
	if err := requireLoopbackHost(host); err != nil {
		return err
	}
	dialer := &net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return err
	}
	return conn.Close()
}

func (t *VerifyTool) runChecks(ctx agent.Context, plan verifyPlan, service *verifyService, details map[string]any) []verifyCheckResult {
	results := make([]verifyCheckResult, len(plan.Checks))
	if len(plan.Checks) == 0 {
		return results
	}
	baseURL := ""
	port := ""
	if service != nil {
		baseURL = service.base()
		if discovered, ok := discoverServiceURL(service.output.String()); ok {
			if baseURL == "" {
				baseURL = discovered
			}
		}
		if parsed, err := loopbackURL(baseURL); err == nil {
			baseURL = parsed.String()
			port = parsed.Port()
		}
	}
	run := func(index int) {
		check := plan.Checks[index]
		check.URL = expandVerifyURL(check.URL, baseURL, port)
		if check.Kind != "command" && baseURL != "" {
			// A page path is the natural way to name a check on the service the
			// plan just started; it must not fail on a missing scheme after the
			// runtime already knows the origin. Treat it as relative to the
			// service, so "index.html" and "{url}/index.html" mean the same.
			check.URL = resolveCheckURL(check.URL, baseURL)
		}
		if check.Kind != "command" && check.URL == "" && baseURL != "" {
			check.URL = baseURL
		}
		if check.Kind == "script" {
			// A scripted browser check needs the live origin without baking a
			// port into the plan; the same placeholders the URL field accepts
			// expand in the command and are exported to the script as
			// VERIFY_URL / VERIFY_PORT. With no service, the check's own URL
			// supplies the origin.
			scriptBase, scriptPort := baseURL, port
			if scriptBase == "" {
				scriptBase = verifyOrigin(check.URL)
				if parsed, err := url.Parse(scriptBase); err == nil {
					scriptPort = parsed.Port()
				}
			}
			check.Command = expandVerifyURL(check.Command, scriptBase, scriptPort)
		}
		results[index] = t.runCheck(ctx, check)
	}
	if !plan.Parallel {
		for index := range plan.Checks {
			run(index)
		}
		stampCheckTransactionIdentity(results, t)
		return results
	}
	sem := make(chan struct{}, MaxVerifyConcurrency)
	var wg sync.WaitGroup
	for index := range plan.Checks {
		index := index
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Ctx.Done():
				results[index] = verifyCheckResult{
					Kind: plan.Checks[index].Kind, Name: plan.Checks[index].Name,
					Status: "FAIL", FailureClass: agent.ToolFailureCancelled,
					Detail: "verification cancelled before the check started",
				}
				return
			}
			run(index)
		}()
	}
	wg.Wait()
	stampCheckTransactionIdentity(results, t)
	return results
}

// stampCheckTransactionIdentity binds every produced check evidence to the
// transaction shadow the verification observed. Empty on the host path.
func stampCheckTransactionIdentity(results []verifyCheckResult, t *VerifyTool) {
	_, txID := t.workspace()
	if txID == "" {
		return
	}
	for index := range results {
		if results[index].Verification != nil {
			results[index].Verification.TransactionID = txID
		}
	}
}

func expandVerifyURL(raw, baseURL, port string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, "{url}", verifyOrigin(baseURL))
	raw = strings.ReplaceAll(raw, "{port}", port)
	return raw
}

// verifyOrigin returns the scheme and host of a service URL.
//
// {url} used to expand to the whole readiness URL, so {url}/index.html became
// /index.html/index.html when readiness named a page. The origin is the part a
// path can always be appended to, and the readiness page remains the default
// when a check omits its URL.
func verifyOrigin(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return strings.TrimSuffix(strings.TrimSpace(rawURL), "/")
	}
	return parsed.Scheme + "://" + parsed.Host
}

// resolveCheckURL joins a scheme-less check target to the service origin.
//
// A model that names the page it just served as "index.html" or "/index.html"
// means that page of the running service. Before this join the browser path
// reported "URL scheme must be http or https" as an unsupported browser, which
// read as "no browser is available" and taught the model not to try again.
func resolveCheckURL(raw, baseURL string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || baseURL == "" {
		return raw
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" {
		return raw
	}
	origin := verifyOrigin(baseURL)
	if origin == "" {
		return raw
	}
	path := parsed.Path
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	out := origin + path
	if parsed.RawQuery != "" {
		out += "?" + parsed.RawQuery
	}
	if parsed.Fragment != "" {
		out += "#" + parsed.Fragment
	}
	return out
}

type verifyCheckResult struct {
	Kind         string
	Name         string
	Target       string
	Status       string
	FailureClass string
	Detail       string
	Duration     time.Duration
	HTTPStatus   int
	Bytes        int
	Command      string
	// Assertion records the declared claim of a script check ("interaction").
	Assertion  string
	ExitCode   int
	Output     string
	Geometry   []verifyGeometryMeasurement
	Motion     []verifyMotionMeasurement
	Appearance []verifyAppearanceMeasurement
	// Asserts reports whether the check made a claim that can pass or fail.
	// A measure-only browser check observes values but proves nothing.
	Asserts      bool
	Verification *agent.VerificationEvidence
	Mutated      bool
	// Notes are plan-normalization warnings this check surfaced (for example
	// viewports dropped without a paired assertion).
	Notes []string
}

func (t *VerifyTool) runCheck(ctx agent.Context, check verifyCheckPlan) verifyCheckResult {
	timeout := check.Timeout
	if timeout <= 0 {
		timeout = DefaultVerifyCheckTimeout
	}
	started := time.Now()
	result := verifyCheckResult{Kind: check.Kind, Name: check.Name, Command: check.Command, Asserts: true, Notes: append([]string(nil), check.Notes...)}
	switch check.Kind {
	case "http":
		if strings.TrimSpace(check.URL) == "" {
			result.Status = "FAIL"
			result.FailureClass = agent.ToolFailureVerification
			result.Detail = "HTTP check requires a URL or a service with a discovered URL"
			return result
		}
		result.Verification = &agent.VerificationEvidence{
			Command: check.URL,
			Check:   contract.CheckAny,
			Class:   agent.VerificationBehavioral,
			Target:  verifyURLTarget(check.URL),
		}
		observation, err := probeHTTP(ctx.Ctx, check.URL, DefaultVerifyBodyBytes, timeout)
		result.Duration = time.Since(started)
		if err != nil {
			result.Status = "FAIL"
			result.FailureClass = agent.ToolFailureVerification
			result.Detail = err.Error()
			result.Target = check.URL
			return result
		}
		result.Target = observation.URL
		result.HTTPStatus = observation.Status
		result.Bytes = observation.Bytes
		if check.Status != 0 {
			if observation.Status != check.Status {
				result.Status = "FAIL"
				result.FailureClass = agent.ToolFailureVerification
				result.Detail = fmt.Sprintf("status %d, want %d", observation.Status, check.Status)
				return result
			}
		} else if observation.Status < 200 || observation.Status >= 300 {
			result.Status = "FAIL"
			result.FailureClass = agent.ToolFailureVerification
			result.Detail = fmt.Sprintf("status %d is not 2xx", observation.Status)
			return result
		}
		for _, want := range check.Contains {
			if !strings.Contains(observation.Body, want) {
				result.Status = "FAIL"
				result.FailureClass = agent.ToolFailureVerification
				result.Detail = fmt.Sprintf("response does not contain %q", want)
				return result
			}
		}
		result.Status = "PASS"
		result.Detail = fmt.Sprintf("status %d, %d bytes", observation.Status, observation.Bytes)
		return result
	case "browser":
		if strings.TrimSpace(check.URL) == "" {
			result.Status = "UNSUPPORTED"
			result.FailureClass = agent.ToolFailureInsufficient
			result.Detail = "browser check requires a URL or a service with a discovered URL"
			return result
		}
		// A malformed target is a plan error, not an unavailable browser. The
		// two used to share UNSUPPORTED, so a check on "index.html" made the
		// browser look unsupported and the model stopped trying to measure the
		// page at all. Keep the capability available for a corrected plan.
		if _, urlErr := loopbackURL(check.URL); urlErr != nil {
			result.Status = "FAIL"
			result.FailureClass = agent.ToolFailureInvalidArgument
			result.Detail = fmt.Sprintf("browser check target %q is not a loopback http(s) URL: %v; name an absolute URL or a path such as {url}/index.html with a declared service", check.URL, urlErr)
			return result
		}
		if len(check.Geometry) > 0 || check.Motion != nil || len(check.Measure) > 0 || len(check.Appearance) > 0 {
			geometry := t.runGeometryCheck(ctx, check, timeout)
			geometry.Duration = time.Since(started)
			return geometry
		}
		dom, err := t.runBrowser(ctx.Ctx, check.URL, timeout)
		result.Duration = time.Since(started)
		result.Target = check.URL
		if err != nil {
			result.Status = "UNSUPPORTED"
			result.FailureClass = agent.ToolFailureInsufficient
			result.Detail = err.Error()
			return result
		}
		result.Verification = &agent.VerificationEvidence{
			Command: check.URL,
			Check:   contract.CheckAny,
			Class:   agent.VerificationBehavioral,
			Target:  verifyURLTarget(check.URL),
		}
		result.Bytes = len(dom)
		pageText := browserCheckText(dom)
		for _, want := range check.Contains {
			if !strings.Contains(pageText, normalizeBrowserCheckText(want)) {
				result.Status = "FAIL"
				result.FailureClass = agent.ToolFailureVerification
				result.Detail = fmt.Sprintf("rendered page text does not contain %q; browser contains matches visible text only (markup and <head> attributes are excluded) — use an http check for source content", want)
				return result
			}
		}
		result.Status = "PASS"
		result.Detail = fmt.Sprintf("rendered page text %d characters", len(pageText))
		return result
	case "command":
		if strings.TrimSpace(check.Command) == "" {
			result.Status = "FAIL"
			result.FailureClass = agent.ToolFailureInvalidArgument
			result.Detail = "command check requires command"
			return result
		}
		result.Target = check.Command
		outcome, commandForRun, root, txID := t.executeCheckCommand(ctx, check, timeout)
		result.Duration = time.Since(started)
		result.ExitCode = verificationExitCode(outcome)
		result.Output = outcome.Text
		// A command inside the transaction shadow changes staged bytes, not
		// the host workspace.
		result.Mutated = outcome.Mutates && txID == ""
		result.Verification = VerificationForIn(root, commandForRun)
		if result.Verification == nil {
			result.Verification = &agent.VerificationEvidence{
				Command: check.Command,
				Check:   contract.CheckAny,
				Class:   agent.VerificationStatic,
			}
		}
		if result.Verification.Target.Empty() {
			result.Verification.Target = verifyCommandTarget(check.Command)
		}
		result.Verification.TransactionID = txID
		if outcome.IsError {
			result.Status = "FAIL"
			result.FailureClass = outcome.FailureClass
			if result.FailureClass == "" {
				result.FailureClass = agent.ToolFailureVerification
			}
			result.Detail = "command failed"
			return result
		}
		result.Status = "PASS"
		result.Detail = "command exited 0"
		return result
	case "script":
		if strings.TrimSpace(check.Command) == "" {
			result.Status = "FAIL"
			result.FailureClass = agent.ToolFailureInvalidArgument
			result.Detail = "script check requires command"
			return result
		}
		if strings.TrimSpace(check.URL) != "" {
			if _, err := loopbackURL(check.URL); err != nil {
				result.Status = "FAIL"
				result.FailureClass = agent.ToolFailureInvalidArgument
				result.Detail = fmt.Sprintf("script check target %q is not a loopback http(s) URL: %v", check.URL, err)
				return result
			}
		}
		if check.Assertion == "interaction" && strings.TrimSpace(check.URL) == "" {
			result.Status = "FAIL"
			result.FailureClass = agent.ToolFailureInvalidArgument
			result.Detail = "script check with assertion=interaction requires a live URL (a url field or a declared service)"
			return result
		}
		result.Assertion = check.Assertion
		result.Target = scriptTargetPrimary(check)
		outcome, commandForRun, root, txID := t.executeCheckCommand(ctx, check, timeout)
		result.Duration = time.Since(started)
		result.ExitCode = verificationExitCode(outcome)
		result.Output = outcome.Text
		// A script inside the transaction shadow changes staged bytes, not the
		// host workspace.
		result.Mutated = outcome.Mutates && txID == ""
		if check.Assertion == "interaction" {
			result.Verification = &agent.VerificationEvidence{
				Command: check.Command,
				Check:   contract.CheckAny,
				Class:   agent.VerificationBehavioral,
				Target: agent.TargetIdentity{
					Kind:       "script",
					Primary:    result.Target,
					Modality:   "interaction",
					Supporting: "scripted interaction assertion (script exit status)",
				},
				TransactionID: txID,
			}
		} else {
			result.Verification = VerificationForIn(root, commandForRun)
			if result.Verification == nil {
				result.Verification = &agent.VerificationEvidence{
					Command: check.Command,
					Check:   contract.CheckAny,
					Class:   agent.VerificationStatic,
				}
			}
			if result.Verification.Target.Empty() {
				result.Verification.Target = verifyCommandTarget(check.Command)
			}
			result.Verification.TransactionID = txID
		}
		if outcome.IsError {
			result.Status = "FAIL"
			switch {
			case check.Assertion == "interaction" && (outcome.FailureClass == "" || outcome.FailureClass == agent.ToolFailureCommand || outcome.FailureClass == agent.ToolFailureVerification):
				result.FailureClass = agent.ToolFailureVerification
				result.Detail = "scripted interaction assertion failed: the script must exit 0 only when its state-transition assertion holds"
			case outcome.FailureClass != "":
				result.FailureClass = outcome.FailureClass
				result.Detail = "script failed: " + firstNonEmptyLine(outcome.Text, 200)
			default:
				result.FailureClass = agent.ToolFailureVerification
				result.Detail = "script failed"
			}
			return result
		}
		result.Status = "PASS"
		if check.Assertion == "interaction" {
			result.Detail = "scripted interaction assertion passed (exit 0); script-authored evidence, not a runtime-observed DOM transition"
		} else {
			result.Detail = "script exited 0"
		}
		return result
	default:
		result.Status = "UNSUPPORTED"
		result.FailureClass = agent.ToolFailureUnsupported
		result.Detail = fmt.Sprintf("unknown check kind %q", check.Kind)
		return result
	}
}

// browserCheckText projects Chromium's serialized DOM into readable page text.
//
// Text split across adjacent elements is common in styled interfaces. Those
// element boundaries act as word separators for a contains assertion, while
// markup, attributes, and non-visible head/script/style content do not count.
func browserCheckText(dom string) string {
	// --dump-dom serializes adjacent elements without the layout whitespace a
	// browser presents between many styled labels and values. Add a separator
	// before extracting text so a check for "OSS first" matches sibling spans.
	withBoundaries := strings.ReplaceAll(dom, "><", "> <")
	return normalizeBrowserCheckText(htmlToText(withBoundaries))
}

// normalizeBrowserCheckText makes source whitespace and line wrapping
// irrelevant without changing the asserted words.
func normalizeBrowserCheckText(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func (t *VerifyTool) runBrowser(ctx context.Context, rawURL string, timeout time.Duration) (string, error) {
	target, err := loopbackURL(rawURL)
	if err != nil {
		return "", err
	}
	binary, err := t.browserBinary()
	if err != nil {
		return "", err
	}
	return t.runBrowserDocument(ctx, binary, target.String(), timeout)
}

// runBrowserDocument runs the optional headless browser once and returns its
// serialized DOM for the text-only check path.
func (t *VerifyTool) runBrowserDocument(ctx context.Context, binary, rawURL string, timeout time.Duration) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "ohgo-browser-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	args := []string{
		"--headless",
		"--disable-gpu",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-background-networking",
		// A fresh profile plus zero-sized caches means a text check cannot
		// read a previous run's stale asset.
		"--disk-cache-size=0",
		"--media-cache-size=0",
		"--user-data-dir=" + dir,
		"--virtual-time-budget=5000",
		"--dump-dom",
	}
	args = append(args, rawURL)
	if os.Getenv("OHGO_BROWSER_NO_SANDBOX") == "1" {
		args = append([]string{"--no-sandbox"}, args...)
	}
	cmd := exec.CommandContext(runCtx, binary, args...)
	sandbox.Configure(cmd)
	stdout := newBoundedOutput(MaxVerifyBodyBytes)
	stderr := newBoundedOutput(verifyEvidenceTailBytes * 2)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if runCtx.Err() != nil {
			return "", fmt.Errorf("browser timed out: %w", runCtx.Err())
		}
		return "", fmt.Errorf("browser failed: %v: %s", err, stderr.Tail(verifyEvidenceTailBytes))
	}
	dom := stdout.String()
	if strings.TrimSpace(dom) == "" {
		return "", errors.New("browser produced no DOM")
	}
	return dom, nil
}

func (t *VerifyTool) browserBinary() (string, error) {
	return browserBinaryPath(t.BrowserPath)
}

// browserBinaryPath resolves the headless browser binary: explicit override,
// then OHGO_CHROMIUM/OHGO_BROWSER env, then PATH candidates. One lookup for
// verify probes and the live browser provider.
func browserBinaryPath(override string) (string, error) {
	if override = strings.TrimSpace(override); override != "" {
		return override, nil
	}
	for _, env := range []string{"OHGO_CHROMIUM", "OHGO_BROWSER"} {
		if value := strings.TrimSpace(os.Getenv(env)); value != "" {
			return value, nil
		}
	}
	candidates := []string{
		"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome", "msedge",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	}
	for _, candidate := range candidates {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", errors.New("no headless browser is available; browser verification is optional and was not run")
}

// verificationExitCode reads the exit code BashTool attached to a command
// result.
func verificationExitCode(result agent.Result) int {
	details, ok := result.Details.(map[string]any)
	if !ok {
		return 0
	}
	switch value := details["exitCode"].(type) {
	case int:
		return value
	case float64:
		return int(value)
	}
	return 0
}

type verificationOutcome struct {
	Status       string
	FailureClass string
	Detail       string
}

func verificationVerdict(results []verifyCheckResult) verificationOutcome {
	outcome := verificationOutcome{Status: "PASS"}
	for _, result := range results {
		switch result.Status {
		case "FAIL":
			outcome.Status = "FAIL"
			outcome.FailureClass = result.FailureClass
			if outcome.FailureClass == "" {
				outcome.FailureClass = agent.ToolFailureVerification
			}
			outcome.Detail = fmt.Sprintf("%s check failed: %s", result.Kind, result.Detail)
			return outcome
		case "UNSUPPORTED":
			if outcome.Status == "PASS" {
				outcome.Status = "INSUFFICIENT"
				outcome.FailureClass = result.FailureClass
				if outcome.FailureClass == "" {
					outcome.FailureClass = agent.ToolFailureInsufficient
				}
				outcome.Detail = fmt.Sprintf("%s check was not run: %s", result.Kind, result.Detail)
			}
		}
	}
	return outcome
}

func anyCommandCheck(results []verifyCheckResult) bool {
	for _, result := range results {
		if result.Kind == "command" || result.Kind == "script" {
			return true
		}
	}
	return false
}

func anyCheckMutated(results []verifyCheckResult) bool {
	for _, result := range results {
		if result.Mutated {
			return true
		}
	}
	return false
}

// passedChecks counts the checks that passed while the service was alive.
func passedChecks(results []verifyCheckResult) int {
	passed := 0
	for _, result := range results {
		if result.Status == "PASS" {
			passed++
		}
	}
	return passed
}

// observedRuntimeURL returns the address the runtime actually served: the
// service's own advertised URL when it printed one, otherwise the first HTTP
// target a check exercised. Empty means the observation had no address.
func observedRuntimeURL(service *verifyService, results []verifyCheckResult) string {
	if service != nil {
		if base := service.base(); base != "" {
			return base
		}
		if discovered, ok := discoverServiceURL(service.output.String()); ok {
			return discovered
		}
	}
	for _, result := range results {
		if strings.HasPrefix(result.Target, "http") {
			return result.Target
		}
	}
	return ""
}

func verificationEvidence(plan verifyPlan, results []verifyCheckResult) *agent.VerificationEvidence {
	evidence := &agent.VerificationEvidence{
		Check: contract.CheckAny,
		Class: agent.VerificationStatic,
	}
	if plan.Service != nil {
		evidence.Command = plan.Service.Command
	}
	bestClass := -1
	bestRank := -1
	found := false
	for _, result := range results {
		candidate := result.Verification
		if candidate == nil {
			continue
		}
		found = true
		class := candidate.Class.Rank()
		rank := verificationCheckRank(candidate.EffectiveCheck())
		prefer := false
		switch {
		case candidate.Target.ProvesInteraction() && !evidence.Target.ProvesInteraction():
			// A plan that asserts an interaction must emit that evidence: a
			// single result carries one verification target, and selecting a
			// higher-class rendering check would drop the transition proof.
			prefer = true
		case evidence.Target.ProvesInteraction() && !candidate.Target.ProvesInteraction():
			prefer = false
		default:
			prefer = class > bestClass || (class == bestClass && rank > bestRank)
		}
		if prefer {
			bestClass = class
			bestRank = rank
			evidence = candidate
		}
	}
	// A measure-only browser check makes no claim, so it carries no evidence.
	// Reporting a default static class would let a pure observation satisfy a
	// verification requirement it never asserted.
	if !found && len(results) > 0 {
		return nil
	}
	if layout := mergedLayoutEvidence(results); layout != nil {
		evidence.Layout = layout
	}
	if evidence.Target.Modality == "geometry" {
		evidence.Target.Primary = mergedGeometryPrimary(evidence.Target, results)
	}
	// A service that reached readiness is live-runtime evidence, but it does
	// not upgrade a shell assertion into a behavioral observation. HTTP and
	// browser checks carry Behavioral class themselves; a service plus grep is
	// still static evidence about the source. RuntimeEvidence remains the
	// separate proof for a runtime execution objective.
	return evidence
}

// mergedGeometryPrimary unions the selectors of every geometry check that
// shares the selected evidence's family, modality, and viewport set. The
// resulting observation names all the surfaces the passing plan measured, so a
// recovery check split across several browser checks still covers the
// diagnosed target.
func mergedGeometryPrimary(selected agent.TargetIdentity, results []verifyCheckResult) string {
	seen := map[string]bool{}
	var selectors []string
	add := func(list string) {
		for _, selector := range strings.Split(list, ",") {
			trimmed := strings.TrimSpace(selector)
			if trimmed == "" || seen[trimmed] {
				continue
			}
			seen[trimmed] = true
			selectors = append(selectors, trimmed)
		}
	}
	add(selected.Primary)
	for _, result := range results {
		candidate := result.Verification
		if candidate == nil || candidate.Target.Modality != selected.Modality ||
			candidate.Target.Kind != selected.Kind || candidate.Target.Viewport != selected.Viewport {
			continue
		}
		add(candidate.Target.Primary)
	}
	sort.Strings(selectors)
	return strings.Join(selectors, ",")
}

// mergedLayoutEvidence collects the measured geometry of every browser check
// in the plan. A model may split size, fit, and target checks across multiple
// browser checks; completion must read the measurements from all of them, not
// only the single check that supplied the strongest evidence class.
func mergedLayoutEvidence(results []verifyCheckResult) *agent.LayoutEvidence {
	var merged *agent.LayoutEvidence
	seenViewport := map[string]bool{}
	seenRect := map[string]bool{}
	for _, result := range results {
		if result.Verification == nil || result.Verification.Layout == nil {
			continue
		}
		layout := result.Verification.Layout
		if merged == nil {
			merged = &agent.LayoutEvidence{}
		}
		for _, viewport := range layout.Viewports {
			if !seenViewport[viewport] {
				seenViewport[viewport] = true
				merged.Viewports = append(merged.Viewports, viewport)
			}
		}
		merged.Assertions = append(merged.Assertions, layout.Assertions...)
		for _, rect := range layout.Rects {
			key := rect.Viewport + "\x00" + rect.Selector
			if !seenRect[key] {
				seenRect[key] = true
				merged.Rects = append(merged.Rects, rect)
			}
		}
	}
	return merged
}

// verificationCheckRank prefers the strongest check a plan produced. A test is
// stronger than a build, which is stronger than an untyped behavioural check.
// anyCheckAsserts reports whether the plan made at least one claim. A plan of
// pure measurements is an observation, not verification evidence.
func anyCheckAsserts(results []verifyCheckResult) bool {
	for _, result := range results {
		if result.Asserts {
			return true
		}
	}
	return false
}

func verificationCheckRank(check contract.VerificationCheck) int {
	switch check {
	case contract.CheckTest:
		return 3
	case contract.CheckBuild:
		return 2
	case contract.CheckVet:
		return 1
	default:
		return 0
	}
}

func renderVerification(plan verifyPlan, service *verifyService, results []verifyCheckResult, verdict verificationOutcome, cleanup string, elapsed time.Duration) string {
	var sb strings.Builder
	status := verdict.Status
	if status == "PASS" && !anyCheckAsserts(results) {
		status = "PASS (observation only; no assertion)"
	}
	fmt.Fprintf(&sb, "verification: %s (%s)\n", status, elapsed.Round(time.Millisecond))
	if service != nil {
		state := service.stateValue()
		fmt.Fprintf(&sb, "service: %s (pid %d, state %s", plan.Service.Command, service.pid(), state)
		if discovered, ok := discoverServiceURL(service.output.String()); ok {
			fmt.Fprintf(&sb, ", advertised %s", discovered)
		}
		sb.WriteString(")\n")
	}
	for _, result := range results {
		label := result.Name
		if strings.TrimSpace(label) == "" {
			label = result.Kind
		}
		fmt.Fprintf(&sb, "- %s: %s", label, result.Status)
		if result.Target != "" && result.Target != result.Kind {
			fmt.Fprintf(&sb, " %s", result.Target)
		}
		if result.Detail != "" {
			fmt.Fprintf(&sb, " — %s", result.Detail)
		}
		if result.Duration > 0 {
			fmt.Fprintf(&sb, " (%s)", result.Duration.Round(time.Millisecond))
		}
		sb.WriteByte('\n')
		if result.Status == "FAIL" && result.Output != "" {
			fmt.Fprintf(&sb, "  output: %s\n", firstNonEmptyLine(result.Output, 400))
		}
		for _, note := range result.Notes {
			fmt.Fprintf(&sb, "  note: %s\n", note)
		}
	}
	fmt.Fprintf(&sb, "cleanup: %s\n", cleanup)
	if verdict.Status != "PASS" && verdict.Detail != "" {
		fmt.Fprintf(&sb, "review: %s\n", verdict.Detail)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func verificationDetails(plan verifyPlan, service *verifyService, results []verifyCheckResult, verdict verificationOutcome, cleanup string, elapsed time.Duration) map[string]any {
	out := map[string]any{
		"status":      verdict.Status,
		"cleanup":     cleanup,
		"duration":    elapsed.String(),
		"checks":      len(results),
		"passed":      0,
		"failed":      0,
		"unsupported": 0,
	}
	for _, result := range results {
		switch result.Status {
		case "PASS":
			out["passed"] = out["passed"].(int) + 1
		case "FAIL":
			out["failed"] = out["failed"].(int) + 1
		case "UNSUPPORTED":
			out["unsupported"] = out["unsupported"].(int) + 1
		}
	}
	if verdict.Detail != "" {
		out["reason"] = verdict.Detail
	}
	if service != nil {
		service.mu.Lock()
		serviceDetails := map[string]any{
			"command":     plan.Service.Command,
			"workspace":   service.dir,
			"pid":         service.pid(),
			"state":       string(service.state),
			"startedAt":   service.startedAt.Format(time.RFC3339Nano),
			"termination": service.termination,
		}
		if !service.readyAt.IsZero() {
			serviceDetails["readyAt"] = service.readyAt.Format(time.RFC3339Nano)
		}
		if !service.stoppedAt.IsZero() {
			serviceDetails["stoppedAt"] = service.stoppedAt.Format(time.RFC3339Nano)
		}
		if service.exited() {
			serviceDetails["exitCode"] = service.exitCode()
		}
		if tail := service.output.Tail(500); tail != "" {
			serviceDetails["outputTail"] = tail
		}
		service.mu.Unlock()
		if discovered, ok := discoverServiceURL(service.output.String()); ok {
			serviceDetails["url"] = discovered
		}
		out["service"] = serviceDetails
	}
	checkDetails := make([]map[string]any, 0, len(results))
	for _, result := range results {
		item := map[string]any{
			"kind":   result.Kind,
			"status": result.Status,
			"detail": result.Detail,
		}
		if result.Verification != nil {
			item["class"] = string(result.Verification.Class.EffectiveClass())
			item["check"] = string(result.Verification.EffectiveCheck())
		}
		if result.Name != "" {
			item["name"] = result.Name
		}
		if result.Target != "" {
			item["target"] = result.Target
		}
		if result.HTTPStatus != 0 {
			item["httpStatus"] = result.HTTPStatus
		}
		if result.Bytes != 0 {
			item["bytes"] = result.Bytes
		}
		if result.Duration > 0 {
			item["duration"] = result.Duration.String()
		}
		if result.FailureClass != "" {
			item["failureClass"] = result.FailureClass
		}
		if result.ExitCode != 0 {
			item["exitCode"] = result.ExitCode
		}
		if result.Command != "" {
			item["command"] = result.Command
		}
		if result.Assertion != "" {
			item["assertion"] = result.Assertion
		}
		if result.Output != "" && result.Status == "FAIL" {
			item["output"] = result.Output
		}
		if len(result.Notes) > 0 {
			item["notes"] = append([]string(nil), result.Notes...)
		}
		if len(result.Geometry) > 0 {
			measurements := make([]map[string]any, 0, len(result.Geometry))
			for _, measurement := range result.Geometry {
				measurements = append(measurements, map[string]any{
					"viewport": measurement.Viewport.String(),
					"selector": measurement.Selector,
					"rect": map[string]float64{
						"x":      measurement.Rect.X,
						"y":      measurement.Rect.Y,
						"left":   measurement.Rect.Left,
						"top":    measurement.Rect.Top,
						"right":  measurement.Rect.Right,
						"bottom": measurement.Rect.Bottom,
						"width":  measurement.Rect.Width,
						"height": measurement.Rect.Height,
					},
				})
			}
			item["geometry"] = measurements
		}
		if len(result.Motion) > 0 {
			samples := make([]map[string]any, 0, len(result.Motion))
			for _, measurement := range result.Motion {
				phases := make([]map[string]any, 0, len(measurement.Observation.Samples))
				for _, phase := range measurement.Observation.Samples {
					phases = append(phases, map[string]any{
						"progress": phase.Progress,
						"value":    phase.Value,
					})
				}
				samples = append(samples, map[string]any{
					"viewport": measurement.Viewport.String(),
					"exists":   measurement.Observation.Exists,
					"found":    measurement.Observation.Found,
					"infinite": measurement.Observation.Infinite,
					"duration": measurement.Observation.Duration,
					"samples":  phases,
				})
			}
			item["motion"] = samples
		}
		if len(result.Appearance) > 0 {
			measurements := make([]map[string]any, 0, len(result.Appearance))
			for _, measurement := range result.Appearance {
				measurements = append(measurements, map[string]any{
					"viewport":        measurement.Viewport.String(),
					"selector":        measurement.Selector,
					"effect":          measurement.Effect,
					"leftTransition":  measurement.LeftTransition,
					"rightTransition": measurement.RightTransition,
					"centerAlpha":     measurement.CenterAlpha,
				})
			}
			item["appearance"] = measurements
		}
		checkDetails = append(checkDetails, item)
	}
	out["evidence"] = checkDetails
	return out
}

// verifyFailure builds an early cancellation/failure result with truthful
// execution flags.
func verifyFailure(class, text string, executed, finished bool, details map[string]any) agent.Result {
	return agent.Result{
		Text:         text,
		IsError:      true,
		Executes:     executed,
		Finished:     finished,
		FailureClass: class,
		Details:      details,
	}
}

func parseVerifyPlan(args map[string]any) (verifyPlan, error) {
	var plan verifyPlan
	plan.Parallel = true
	if raw, ok := args["candidate"]; ok {
		value, ok := raw.(string)
		if !ok {
			return plan, fmt.Errorf("candidate must be a string")
		}
		plan.Candidate = strings.TrimSpace(value)
	}
	if raw, ok := args["reference"]; ok {
		value, ok := raw.(string)
		if !ok {
			return plan, fmt.Errorf("reference must be a string")
		}
		plan.Reference = strings.TrimSpace(value)
	}
	if raw, ok := args["parallel"]; ok {
		value, ok := raw.(bool)
		if !ok {
			return plan, fmt.Errorf("parallel must be a boolean")
		}
		plan.Parallel = value
	}
	if raw, ok := args["service"]; ok && raw != nil {
		service, ok := raw.(map[string]any)
		if !ok {
			return plan, fmt.Errorf("service must be an object")
		}
		parsed, err := parseServicePlan(service)
		if err != nil {
			return plan, err
		}
		plan.Service = &parsed
	}
	if raw, ok := args["checks"]; ok && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return plan, fmt.Errorf("checks must be an array")
		}
		if len(list) > MaxVerifyChecks {
			return plan, fmt.Errorf("at most %d checks are allowed", MaxVerifyChecks)
		}
		for index, item := range list {
			check, ok := item.(map[string]any)
			if !ok {
				return plan, fmt.Errorf("check %d must be an object", index+1)
			}
			parsed, err := parseCheckPlan(check)
			if err != nil {
				return plan, fmt.Errorf("check %d: %w", index+1, err)
			}
			plan.Checks = append(plan.Checks, parsed)
		}
	}
	if plan.Service == nil && len(plan.Checks) == 0 {
		return plan, fmt.Errorf("a verification plan needs a service or at least one check")
	}
	if len(plan.Checks) == 0 {
		// A service-only plan observes readiness and immediately stops the
		// process. That is not verification evidence, and treating it as one
		// would let "start the server" complete without checking anything.
		return plan, fmt.Errorf("a service plan needs at least one check")
	}
	if plan.Service == nil {
		for _, check := range plan.Checks {
			if check.Kind == "command" {
				continue
			}
			if check.Kind == "script" {
				// A script can open its own target, but a declared interaction
				// assertion must still name the live URL it asserted against so
				// the evidence target is anchored to a concrete document.
				if check.Assertion == "interaction" && strings.TrimSpace(check.URL) == "" {
					return plan, fmt.Errorf("script check with assertion=interaction requires a url or a declared service")
				}
				continue
			}
			if strings.TrimSpace(check.URL) == "" {
				return plan, fmt.Errorf("%s check requires a URL when no service is declared", check.Kind)
			}
		}
	}
	return plan, nil
}

func parseServicePlan(raw map[string]any) (verifyServicePlan, error) {
	var plan verifyServicePlan
	command, _ := raw["command"].(string)
	command = strings.TrimSpace(command)
	if command == "" {
		return plan, fmt.Errorf("service.command is required")
	}
	if len(command) > 8192 {
		return plan, fmt.Errorf("service.command exceeds 8192 characters")
	}
	plan.Command = command
	if cwd, ok := raw["cwd"].(string); ok {
		plan.Dir = cwd
	}
	plan.Readiness = verifyReadiness{Kind: "http", Timeout: DefaultVerifyReadinessTimeout}
	if rawReadiness, ok := raw["readiness"].(map[string]any); ok {
		if kind, ok := rawReadiness["kind"].(string); ok && strings.TrimSpace(kind) != "" {
			plan.Readiness.Kind = strings.ToLower(strings.TrimSpace(kind))
		}
		if u, ok := rawReadiness["url"].(string); ok {
			plan.Readiness.URL = strings.TrimSpace(u)
		}
		if expect, ok := rawReadiness["expect"].(string); ok {
			plan.Readiness.Expect = expect
		}
		if timeout, ok := rawReadiness["timeout_ms"]; ok {
			parsed, err := milliseconds(timeout)
			if err != nil {
				return plan, fmt.Errorf("service.readiness.timeout_ms: %w", err)
			}
			plan.Readiness.Timeout = parsed
		}
	}
	if plan.Readiness.Timeout > MaxVerifyReadinessTimeout {
		plan.Readiness.Timeout = MaxVerifyReadinessTimeout
	}
	switch plan.Readiness.Kind {
	case "http", "tcp", "output", "process":
	default:
		return plan, fmt.Errorf("unknown readiness kind %q", plan.Readiness.Kind)
	}
	if plan.Readiness.Kind == "output" && strings.TrimSpace(plan.Readiness.Expect) == "" {
		return plan, fmt.Errorf("output readiness requires expect")
	}
	return plan, nil
}

func parseCheckPlan(raw map[string]any) (verifyCheckPlan, error) {
	var plan verifyCheckPlan
	kind, _ := raw["kind"].(string)
	plan.Kind = strings.ToLower(strings.TrimSpace(kind))
	if plan.Kind == "" {
		return plan, fmt.Errorf("kind is required (http, browser, command, or script)")
	}
	switch plan.Kind {
	case "http", "browser", "command", "script":
	default:
		return plan, fmt.Errorf("unknown kind %q; use http, browser, command, or script", plan.Kind)
	}
	if rawAssertion, ok := raw["assertion"]; ok && rawAssertion != nil {
		assertion, ok := rawAssertion.(string)
		if !ok {
			return plan, fmt.Errorf("assertion must be a string")
		}
		plan.Assertion = strings.ToLower(strings.TrimSpace(assertion))
	}
	if plan.Assertion != "" {
		if plan.Kind != "script" {
			return plan, fmt.Errorf("assertion applies only to script checks")
		}
		switch plan.Assertion {
		case "interaction":
		default:
			return plan, fmt.Errorf("unknown script assertion %q; use interaction", plan.Assertion)
		}
	}
	if name, ok := raw["name"].(string); ok {
		plan.Name = name
	}
	if u, ok := raw["url"].(string); ok {
		plan.URL = strings.TrimSpace(u)
	}
	if status, ok := raw["status"]; ok {
		value, err := integer(status)
		if err != nil || value < 100 || value > 599 {
			return plan, fmt.Errorf("status must be a valid HTTP status")
		}
		plan.Status = value
	}
	if contains, ok := raw["contains"]; ok {
		// A single literal is the same assertion as a one-element list. Models
		// emit the scalar form routinely, and rejecting it spent a turn on a
		// shape difference that says nothing about the project.
		switch value := contains.(type) {
		case string:
			if strings.TrimSpace(value) != "" {
				plan.Contains = []string{value}
			}
		case []any:
			if len(value) > 16 {
				return plan, fmt.Errorf("contains has more than 16 entries")
			}
			for _, entry := range value {
				literal, ok := entry.(string)
				if !ok {
					return plan, fmt.Errorf("contains entries must be strings")
				}
				plan.Contains = append(plan.Contains, literal)
			}
		default:
			return plan, fmt.Errorf("contains must be a string or an array of strings")
		}
	}
	if command, ok := raw["command"].(string); ok {
		plan.Command = command
	}
	viewports, err := parseViewports(raw["viewports"])
	if err != nil {
		return plan, err
	}
	plan.Viewports = viewports
	geometry, err := parseGeometry(raw["geometry"])
	if err != nil {
		return plan, err
	}
	plan.Geometry = geometry
	motion, err := parseMotion(raw["motion"])
	if err != nil {
		return plan, err
	}
	plan.Motion = motion
	measure, err := parseMeasure(raw["measure"])
	if err != nil {
		return plan, err
	}
	plan.Measure = measure
	appearance, err := parseAppearance(raw["appearance"])
	if err != nil {
		return plan, err
	}
	plan.Appearance = appearance
	if len(plan.Viewports) > 0 && len(plan.Geometry) == 0 && plan.Motion == nil &&
		len(plan.Measure) == 0 && len(plan.Appearance) == 0 {
		// Viewports only select the sizes a layout assertion is measured at.
		// With no paired assertion they select nothing, so the check falls
		// back to the default single viewport instead of rejecting the whole
		// plan before any check runs. A model that added viewports to an
		// otherwise valid rendering check lost the entire verification turn
		// to this argument mismatch. The note keeps the narrowing visible:
		// the check did not measure the requested viewport set.
		plan.Viewports = nil
		if plan.Kind == "browser" {
			plan.Notes = append(plan.Notes, fmt.Sprintf(
				"viewports were ignored because no geometry, motion, measure, or appearance assertion used them; check ran at the default %dx%d viewport",
				DefaultVerifyViewportWidth, DefaultVerifyViewportHeight))
		} else {
			plan.Notes = append(plan.Notes, "viewports apply only to browser checks and were ignored")
		}
	}
	if (len(plan.Geometry) > 0 || plan.Motion != nil || len(plan.Measure) > 0 || len(plan.Appearance) > 0) && plan.Kind != "browser" {
		return plan, fmt.Errorf("geometry, motion, measure, and appearance require the browser check kind")
	}
	if timeout, ok := raw["timeout_ms"]; ok {
		parsed, err := milliseconds(timeout)
		if err != nil {
			return plan, fmt.Errorf("timeout_ms: %w", err)
		}
		plan.Timeout = parsed
	}
	if plan.Timeout <= 0 {
		plan.Timeout = DefaultVerifyCheckTimeout
	}
	if plan.Timeout > MaxVerifyCheckTimeout {
		plan.Timeout = MaxVerifyCheckTimeout
	}
	if (plan.Kind == "command" || plan.Kind == "script") && strings.TrimSpace(plan.Command) == "" {
		return plan, fmt.Errorf("%s check requires command", plan.Kind)
	}
	return plan, nil
}

func milliseconds(raw any) (time.Duration, error) {
	value, err := integer(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("must be a positive integer")
	}
	return time.Duration(value) * time.Millisecond, nil
}

func integer(raw any) (int, error) {
	switch value := raw.(type) {
	case float64:
		if value != float64(int(value)) {
			return 0, fmt.Errorf("must be an integer")
		}
		return int(value), nil
	case int:
		return value, nil
	case int64:
		return int(value), nil
	default:
		return 0, fmt.Errorf("must be a number")
	}
}

// readBounded reads at most limit bytes. The caller only needs bounded
// evidence, so a larger response is truncated rather than rejected.
func readBounded(r interface{ Read([]byte) (int, error) }, limit int) (string, error) {
	var buf bytes.Buffer
	chunk := make([]byte, 32*1024)
	remaining := limit
	for remaining > 0 {
		n, err := r.Read(chunk)
		if n > 0 {
			take := n
			if take > remaining {
				take = remaining
			}
			buf.Write(chunk[:take])
			remaining -= take
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return buf.String(), err
		}
	}
	return buf.String(), nil
}

func firstNonEmptyLine(text string, max int) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "$ ") {
			continue
		}
		if len(line) > max {
			return line[:max] + "…"
		}
		return line
	}
	return ""
}

// verifyURLTarget identifies an HTTP or rendered-page target by its URL path.
// The origin is excluded because a verification run may restart the service on
// a different port; the path is the stable object the user asked about.
func verifyURLTarget(raw string) agent.TargetIdentity {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return agent.TargetIdentity{}
	}
	if parsed, err := url.Parse(raw); err == nil && parsed.Path != "" {
		return agent.TargetIdentity{Kind: "http", Primary: parsed.Path}
	}
	return agent.TargetIdentity{Kind: "http", Primary: raw}
}

// verificationCommandIdentity reduces a shell command to the executable check
// segment that observed a target. A write prefix on the same command line is
// not part of the observed object.
func verificationCommandIdentity(command string) string {
	normalized := strings.Join(strings.Fields(command), " ")
	dir := "."
	candidate := ""
	for _, segment := range shellSegments(command) {
		words := shellWords(segment)
		program, args := programAndArgs(words)
		if program == "" {
			continue
		}
		base := path.Base(program)
		switch base {
		case "cd", "pushd":
			target, ok := cdDirectory(args)
			if !ok || filepath.IsAbs(target) {
				dir = "?"
			} else if dir != "?" {
				dir = path.Clean(path.Join(dir, target))
			}
			continue
		case "popd":
			dir = "?"
			continue
		}
		if !verificationProgram(base, args) {
			continue
		}
		identity := strings.Join(append([]string{base}, args...), " ")
		if dir != "." && dir != "" {
			identity = "cd " + dir + " && " + identity
		}
		candidate = identity
	}
	if candidate == "" {
		return normalized
	}
	return candidate
}

// verifyCommandTarget is the stable check target carried on both a failing
// diagnosis and a later passing check. A BUILD command often combines a write
// with the check (`printf ... && go test ./src/...`); the target is the check
// itself, not the write prefix, so a failure and its recovery compare equal
// when they ran the same check.
func verifyCommandTarget(command string) agent.TargetIdentity {
	command = verificationCommandIdentity(command)
	if command == "" {
		return agent.TargetIdentity{}
	}
	return agent.TargetIdentity{Kind: "command", Primary: command}
}

// executeCheckCommand runs one command or script check through the same shell
// path (sandbox, transaction shadow, timeout) so both kinds observe the same
// workspace and report the same output evidence. Script checks also receive
// the live target as VERIFY_URL / VERIFY_PORT when the plan named one.
func (t *VerifyTool) executeCheckCommand(ctx agent.Context, check verifyCheckPlan, timeout time.Duration) (agent.Result, string, string, string) {
	root, txID := t.workspace()
	commandForRun := check.Command
	if txID != "" {
		if rebased, _, changed := agenttx.RebaseWorkspaceCommand(check.Command, t.Root, t.Root, root); changed {
			commandForRun = rebased
		}
	}
	bash := NewBashTool(root)
	if check.Kind == "script" {
		bash.Env = scriptCheckEnv(check)
	}
	outcome := bash.Execute(agent.Context{
		Ctx:      ctx.Ctx,
		ToolName: "verify",
		ReadOnly: ctx.ReadOnly,
		Budget:   ctx.Budget,
		Deadline: ctx.Deadline,
	}, map[string]any{
		"command": commandForRun,
		"timeout": float64(timeout.Milliseconds()),
	})
	return outcome, commandForRun, root, txID
}

// scriptCheckEnv exports the live target a script check may drive. The
// placeholders {url} and {port} in the command are the primary path; the
// variables let a script read the same target without string templating.
func scriptCheckEnv(check verifyCheckPlan) []string {
	raw := strings.TrimSpace(check.URL)
	if raw == "" {
		return nil
	}
	parsed, err := loopbackURL(raw)
	if err != nil {
		return nil
	}
	env := []string{"VERIFY_URL=" + parsed.String()}
	if port := parsed.Port(); port != "" {
		env = append(env, "VERIFY_PORT="+port)
	}
	return env
}

// scriptTargetPrimary is the stable object a script check asserted against:
// the URL path when a live target is named, otherwise the command identity.
// The origin is excluded so restarting the service on another port does not
// change the target identity.
func scriptTargetPrimary(check verifyCheckPlan) string {
	if raw := strings.TrimSpace(check.URL); raw != "" {
		if parsed, err := url.Parse(raw); err == nil && parsed.Host != "" {
			path := parsed.Path
			if path == "" {
				path = "/"
			}
			return path
		}
		return raw
	}
	if identity := verificationCommandIdentity(check.Command); identity != "" {
		return identity
	}
	return strings.TrimSpace(check.Command)
}

// verifyBrowserTarget identifies the component a browser check asserts. A
// motion check names one animated element; geometry names the measured
// elements. Viewports, samples, and thresholds are not part of the identity:
// changing them observes the same object more or less precisely.
func verifyBrowserTarget(check verifyCheckPlan) agent.TargetIdentity {
	viewport := verifyViewportKey(check.Viewports)
	if check.Motion != nil {
		supporting := make([]string, 0, 8)
		if check.Motion.Expect == MotionExpectAbsent {
			// Presence and absence are different propositions about the same
			// selector; a passing absence check cannot satisfy a baseline that
			// asked whether the animation was running.
			supporting = append(supporting, "expect="+MotionExpectAbsent)
		} else {
			for _, value := range []string{check.Motion.Repeat, check.Motion.Cover, check.Motion.Items} {
				if value = strings.TrimSpace(value); value != "" {
					supporting = append(supporting, value)
				}
			}
			// Thresholds and property describe how the subject was observed. They
			// are retained as descriptive evidence but are not part of the identity
			// key, so a stricter or adjusted post-change check still matches its
			// baseline on the same selector and viewport.
			supporting = append(supporting,
				"property="+strings.TrimSpace(check.Motion.Property),
				"tolerance="+formatTargetFloat(check.Motion.Tolerance),
				"maxGap="+formatTargetFloat(check.Motion.MaxGap),
			)
		}
		return agent.TargetIdentity{
			Kind:       "browser",
			Modality:   "motion",
			Primary:    strings.TrimSpace(check.Motion.Selector),
			Viewport:   viewport,
			Supporting: strings.Join(supporting, ","),
		}
	}
	if len(check.Appearance) > 0 {
		offsets := make([]string, 0, len(check.Appearance)*4)
		for _, assertion := range check.Appearance {
			offsets = append(offsets,
				"effect="+assertion.Effect,
				"min="+formatTargetFloat(assertion.MinTransition),
				"max="+formatTargetFloat(assertion.MaxTransition),
				"tolerance="+formatTargetFloat(assertion.Tolerance),
			)
		}
		selectors := appearanceSelectors(check.Appearance)
		sort.Strings(selectors)
		return agent.TargetIdentity{
			Kind:       "browser",
			Modality:   "visual",
			Primary:    strings.Join(selectors, ","),
			Viewport:   viewport,
			Supporting: strings.Join(offsets, ","),
		}
	}
	selectors := geometrySelectors(check.Geometry)
	if len(selectors) == 0 {
		selectors = append(selectors, check.Measure...)
	}
	if len(selectors) == 0 {
		base := verifyURLTarget(check.URL)
		// A rendered page is a browser observation, not a raw HTTP probe; the
		// modality and viewport keep it distinct from an HTTP check on the same
		// path.
		base.Kind = "browser"
		base.Modality = "page"
		base.Viewport = viewport
		return base
	}
	sort.Strings(selectors)
	out := selectors[:0]
	for _, selector := range selectors {
		if selector = strings.TrimSpace(selector); selector != "" && (len(out) == 0 || out[len(out)-1] != selector) {
			out = append(out, selector)
		}
	}
	assertions := make([]string, 0, len(check.Geometry))
	for _, assertion := range check.Geometry {
		part := strings.Join([]string{
			assertion.Selector, assertion.Edge, assertion.RelativeTo,
			assertion.RelativeEdge, assertion.Within,
			formatTargetFloat(assertion.Tolerance),
		}, ":")
		if assertion.Min != nil {
			part += ":min=" + formatTargetFloat(*assertion.Min)
		}
		if assertion.Max != nil {
			part += ":max=" + formatTargetFloat(*assertion.Max)
		}
		assertions = append(assertions, part)
	}
	sort.Strings(assertions)
	return agent.TargetIdentity{
		Kind:       "browser",
		Modality:   "geometry",
		Primary:    strings.Join(out, ","),
		Viewport:   viewport,
		Supporting: strings.Join(assertions, "|"),
	}
}

// verifyViewportKey renders the sorted, deduplicated viewport set the check
// observed. An empty plan uses the runner's default viewport, so the identity
// matches a check that named the default explicitly.
func verifyViewportKey(viewports []verifyViewport) string {
	if len(viewports) == 0 {
		viewports = []verifyViewport{{Width: DefaultVerifyViewportWidth, Height: DefaultVerifyViewportHeight}}
	}
	parts := make([]string, 0, len(viewports))
	seen := make(map[string]bool, len(viewports))
	for _, viewport := range viewports {
		key := fmt.Sprintf("%dx%d", viewport.Width, viewport.Height)
		if seen[key] {
			continue
		}
		seen[key] = true
		parts = append(parts, key)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// formatTargetFloat renders a threshold into a stable identity. Numbers are
// formatted rather than compared as floats because the identity is a string
// carried across processes and persisted evidence.
func formatTargetFloat(value float64) string {
	return strconv.FormatFloat(value, 'g', -1, 64)
}
