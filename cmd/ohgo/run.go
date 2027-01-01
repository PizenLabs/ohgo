package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/budget"
	intentcontract "github.com/PizenLabs/ohgo/internal/control/contract"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/history"
	"github.com/PizenLabs/ohgo/internal/project"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/startup"
	"github.com/PizenLabs/ohgo/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// runCmd handles `ohgo run` for one-shot execution.
func runCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "run [prompt]",
		Short: "Run one prompt and exit",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runOnce(cmd, args[0])
		},
	}
	// Initialization normally belongs to the interactive gate. CI cannot
	// answer that gate, so the explicit flag is the one non-interactive
	// creation path: it records the same defaults the gate would suggest,
	// and nothing is created unless the caller asks for it.
	cmd.Flags().Bool("init", false, "create .ohgo/project.yml with deterministic defaults before running")
	return cmd
}

// bootProject resolves the project identity for a one-shot run without ever
// creating project state.
//
// It is the read-only counterpart to startup.Ensure: a command that cannot
// show the initialization gate must not initialize silently, so an
// uninitialized directory is a fact to report, not a directory to create.
func bootProject(root string) (string, error) {
	d := startup.Discover(root)
	if !d.ProjectFound {
		return "", fmt.Errorf(
			"project not initialized in %s: run `ohgo run --init` to initialize it non-interactively, or run `ohgo` there for the guided setup", root)
	}
	return d.Project.ID, nil
}

// initProject creates or completes the project identity without prompting.
//
// It is the explicit `ohgo run --init` path: the caller opted into creation,
// and the persisted values are the same suggestions the interactive gate
// offers (project name from the directory, worker from settings or the OS
// account). An existing identity keeps its id and any established metadata;
// only missing fields are filled. The .gitignore entry is written here because
// a project state directory that is not ignored would pollute the user's
// worktree on the very first run.
func initProject(root string, settings config.Settings) (string, error) {
	d := startup.Discover(root)
	if d.ProjectFound && d.Project.Complete() {
		return d.Project.ID, nil
	}
	identity, err := project.EnsureWith(root, project.Metadata{
		Name:   startup.ProjectSuggestion(d),
		Worker: startup.WorkerSuggestion(d, settings),
	})
	if err != nil {
		return "", fmt.Errorf("initialize project: %w", err)
	}
	if _, err := startup.EnsureGitignore(root); err != nil {
		return "", fmt.Errorf("initialize project: %w", err)
	}
	return identity.ID, nil
}

// runOnce executes a single prompt.
func runOnce(cmd *cobra.Command, text string) error {
	opts, registry, err := resolveOptions(cmd)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()

	// A one-shot run cannot satisfy the initialization gate: it never
	// prompts. Discovery is therefore read-only unless the caller passed
	// --init, which is the explicit non-interactive creation path. Creating
	// .ohgo/ merely by running would be the bypass startup exists to prevent.
	projectID, err := bootProject(opts.root)
	if err != nil {
		initialize, _ := cmd.Flags().GetBool("init")
		if !initialize {
			return err
		}
		projectID, err = initProject(opts.root, opts.settings)
		if err != nil {
			return err
		}
	}
	opts.projectID = projectID

	resumeID, _ := cmd.Flags().GetInt64("resume")
	store, sess, closeStore, err := openSession(opts, resumeID)
	if err != nil {
		return err
	}
	defer closeStore()
	sessionRef := &atomic.Int64{}
	if sess != nil {
		sessionRef.Store(sess.ID)
	}
	opts.sessionID = sessionRef

	if resumeID > 0 {
		if err := applySessionAuthorityWithFallback(cmd, &opts, dynamicResolver(context.Background(), registry),
			credentialedModelFallback(registry), store, sess); err != nil {
			return err
		}
	}
	// A one-shot prompt names its session before execution. The label is
	// derived locally, so it never adds a provider request to the run.
	applyLocalSessionTitle(store, sess, text)

	// The one-shot path uses the same capability policy as an interactive
	// turn. BUILD <-> FUZZ moves automatically; crossing ASK is a human
	// decision, and a one-shot command has no decision surface, so it reports
	// the workspace the request needs instead of silently running elsewhere.
	// The run contract is captured before any automatic phase change. The role
	// may move BUILD -> FUZZ for investigation, but the authority the run was
	// started under does not move with it: the later write still needs the
	// mutation grant the caller gave this run.
	var history []agent.Message
	if sess != nil && resumeID > 0 {
		history, err = loadHistory(store, sess)
		if err != nil {
			return err
		}
	}
	previousUser, _ := agent.LastUserText(history)
	requestContext := workspace.RequestContext{Text: text, PreviousUser: previousUser}
	requirement := workspace.AnalyzeRequestWithContext(requestContext)
	requestContract := workspace.RequestContract(requestContext, previousUser)
	contract := workspace.ContractFor(opts.authority())
	decision := workspace.DecideTransition(opts.authority(), contract, requirement)
	switch {
	case decision.Automatic():
		opts.setAuthority(decision.Target)
		// The one-shot turn still uses the target role's model specialization.
		// A workspace switch that kept the previous role's model would make the
		// authority label disagree with the model actually called.
		model, warning, err := resolveWorkspaceModelForRun(opts.settings, decision.Target,
			requestedModel(cmd, opts.delegated), os.Getenv("OHGO_MODEL"), registry)
		if err != nil {
			return err
		}
		reportModelWarning(warning)
		opts.model = model
		opts.maxTokens = resolveMaxTokens(opts.settings, model)
		recordRunAuthority(store, sess, decision.Target, model)
		_, _ = fmt.Fprintf(out, "workspace %s -> %s: %s\n",
			decision.Current.Label(), decision.Target.Label(), decision.Reason)
	case decision.NeedsConfirmation():
		// A one-shot run has no session mode to protect and no confirmation
		// surface. Narrowing to the read-only workspace for a read request
		// cannot widen authority, so it is safe to apply. Any other crossing
		// still needs an explicit human decision and stays a refusal.
		if decision.Target == workspace.Ask && decision.Requirement.Capability == workspace.CapabilityRead {
			opts.setAuthority(workspace.Ask)
			model, warning, err := resolveWorkspaceModelForRun(opts.settings, workspace.Ask,
				requestedModel(cmd, opts.delegated), os.Getenv("OHGO_MODEL"), registry)
			if err != nil {
				return err
			}
			reportModelWarning(warning)
			opts.model = model
			opts.maxTokens = resolveMaxTokens(opts.settings, model)
			recordRunAuthority(store, sess, workspace.Ask, model)
			_, _ = fmt.Fprintf(out, "workspace %s -> %s: %s\n",
				decision.Current.Label(), decision.Target.Label(), decision.Reason)
			break
		}
		route := workspace.Route{
			Active:   decision.Current,
			Intent:   decision.Requirement.Intent,
			Outcome:  workspace.Require,
			Required: decision.Target,
		}
		outcome := refuseHeadless(out, route)
		return &headlessExit{outcome: outcome}
	}
	// The capability guard still validates the selected authority: an
	// automatic move that could not be applied, or an unresolved workspace,
	// never reaches the model.
	route := workspace.RouteRequirement(opts.authority(), requirement)
	if !route.Allowed() {
		outcome := refuseHeadless(out, route)
		return &headlessExit{outcome: outcome}
	}

	// One-shot runs are a session like any other: the provider reports usage
	// per response, and the loop forwards it to this ledger. It is created
	// before the loop because the chart capability reads the same owner.
	usage := &agent.UsageLog{}
	opts.usage = usage
	loop, err := buildLoop(opts, registry, out, store, sess, nil)
	if err != nil {
		return err
	}
	defer tools.StopToolProcesses(loop.Tools())
	installAgentTxPendingProbe(loop.Tools(), &opts)
	loop.SetUsageLog(usage)
	// One-shot turns attach the shared durable task controller; the request
	// contract and the run's budget remain the demand evidence. The setting is
	// applied before the first provider request; automatic tool-boundary
	// handoffs keep it, because reasoning is independent of role.
	reasoningHost := &harness{
		loop: loop, settings: &opts.settings, model: opts.model,
		reasoningFlag: opts.reasoningFlag, effortFlag: opts.effortFlag,
		workspace: opts.authority().Label(),
	}
	if len(history) > 0 {
		history, _ = loop.CompactHistoryToolResults(history)
	}
	reasoningIntent := requestContract
	reasoningRequirement := requirement
	reasoningRequest := append(append([]agent.Message(nil), history...), agent.UserMessage{Text: text})
	reasoningEnabled, reasoningLevel := reasoningHost.reasoningForWork(
		reasoningIntent, reasoningRequirement, nil, loop.RequestFacts(reasoningRequest))
	loop.SetReasoning(reasoningEnabled, reasoningLevel)
	loop.SetReasoningPolicy(func(facts agent.ReasoningFacts) (bool, string) {
		return reasoningHost.reasoningForWork(reasoningIntent, reasoningRequirement, nil, facts)
	})
	defer loop.SetReasoningPolicy(nil)
	// A one-shot run has no task controller, so its own intent is the scope
	// bound for adaptive writes.
	runIntent := requestContract
	if opts.security == nil {
		opts.security = opts.newSecurityGate(nil)
	}
	opts.security.SetIntentSource(func() intentcontract.IntentContract { return runIntent })
	// The one-shot path uses the same tool-boundary policy as the interactive
	// hosts: a staged task can move between BUILD and FUZZ when the model's own
	// action requires the other capability. The target role's model is
	// resolved here because there is no UI switch owner on this path.
	var handoffMu sync.Mutex
	loop.SetWorkspaceHandoff(func(_ ai.ToolCall, tool agent.Tool, args map[string]any) bool {
		handoffMu.Lock()
		defer handoffMu.Unlock()
		decision, ok := automaticToolHandoff(opts.authority(), contract, tool, args)
		if !ok {
			return false
		}
		from := opts.authority()
		opts.setAuthority(decision.Target)
		if model, warning, modelErr := resolveWorkspaceModelForRun(opts.settings, decision.Target,
			requestedModel(cmd, opts.delegated), os.Getenv("OHGO_MODEL"), registry); modelErr == nil {
			reportModelWarning(warning)
			opts.model = model
			opts.maxTokens = resolveMaxTokens(opts.settings, model)
			loop.SetModel(model)
			reasoningHost.model = model
		}
		// The authority moved even when the target role's model could not be
		// resolved. Record the authority actually in force with the model the
		// loop still holds, so the durable snapshot never claims the old role.
		reasoningHost.workspace = decision.Target.Label()
		recordRunAuthority(store, sess, decision.Target, opts.model)
		_, _ = fmt.Fprintf(out, "workspace %s -> %s: %s\n",
			from.Label(), decision.Target.Label(), decision.Reason)
		return true
	})
	defer opts.closeMCP()
	// A one-shot command is interruptible like an interactive turn. The
	// cancellation path is not a new orchestration layer: it makes the exit
	// status honest when the process is stopped.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	taskID := fmt.Sprintf("run-%d", time.Now().UnixNano())
	if sess != nil {
		taskID = fmt.Sprintf("sess-%d", sess.ID)
	}
	grySession := attachGRYEvidence(ctx, opts.root, taskID, text, loop)
	defer finishGRYEvidence(grySession)

	// A mutation objective needs the same pre-mutation workspace capture the
	// interactive path installs. Without it a shell mutation such as
	// create-next-app has no attributable paths and completion would have to
	// report it as unattributed.
	if runIntent.Kind == workspace.ObjectiveMutation {
		recoveryHost := openRecoveryService(opts.root)
		defer func() { _ = recoveryHost.Close() }()
		var sessionID int64
		if sess != nil {
			sessionID = sess.ID
		}
		loop.SetJournal(recoveryHost.Journal(sessionID))
		defer loop.SetJournal(nil)
	}

	txGuard := newAgentTxGuardState()
	if pendingTx, ok := txGuard.pending(opts.root, opts.settings, loop.Tools()); ok {
		_, _ = fmt.Fprintf(os.Stderr,
			"ohgo: warning: tx pending (%d files, %d typechanges) in transaction %s; leaving it pending (tx commit %s or tx abort %s)\n",
			pendingTx.ChangedFiles, pendingTx.TypeChanges, pendingTx.TxID, pendingTx.TxID, pendingTx.TxID)
		resetAgentTxSession(loop.Tools())
		txGuard.dismiss(pendingTx.TxID)
	}
	if label := applyAgentTxRun(opts.root, &opts.settings, loop.Tools(), runIntent, route.Active.String()); label != "" {
		_, _ = fmt.Fprintln(out, label)
	}

	tasks := newHeadlessTaskHost(opts.root, loop.Tools(), func() workspace.Workspace { return opts.authority() })
	if tasks != nil {
		configureTaskPlanSources(tasks.controller, opts.root, func() string { return opts.model.Ref() })
		loop.SetTaskIDSource(tasks.taskID)
	}
	outcome, turns := runHeadlessTurnWithSettings(ctx, loop, opts.root, out, text, history, route.Active.String(), tasks, opts.settings.VerificationBoundaryTurns, sourceSyntaxCheckerForSettings(&opts.settings))
	usage.Add(turns)
	recordRunUsage(store, sess, turns)
	if outcome.State == runCompleted {
		return nil
	}
	return &headlessExit{outcome: outcome}
}

// useInteractiveUI reports whether the full-screen UI should be used.
//
// It requires a TTY on both stdin and stdout, plus the absence of --no-tui or
// --plain. Detection reads the process's own descriptors, so it is a function
// of the environment rather than a flag a test could leave set.
func useInteractiveUI(cmd *cobra.Command) bool {
	if disabled, _ := cmd.Flags().GetBool("no-tui"); disabled {
		return false
	}
	if plain, _ := cmd.Flags().GetBool("plain"); plain {
		return false
	}
	return isTerminal(os.Stdin) && isTerminal(os.Stdout)
}

// isTerminal reports whether a file is a real terminal.
//
// The check is an ioctl, not a file-mode test: /dev/null is a character device
// and would otherwise count, which would start the full-screen UI with its
// output discarded.
func isTerminal(file *os.File) bool {
	return term.IsTerminal(int(file.Fd()))
}

// runSession starts the interactive REPL.
func runSession(cmd *cobra.Command, args []string) error {
	opts, registry, err := resolveOptions(cmd)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()

	// The full-screen UI owns onboarding for an uninitialized project: raw
	// stdin prompts would scroll the terminal and then jump into the
	// alt-screen. The wizard collects the same setup decisions in-canvas
	// and commits through the same seams. Every other path keeps the
	// stdin gate below, which fast-paths initialized projects either way.
	if useInteractiveUI(cmd) && startup.NeedsInit(startup.Discover(opts.root)) {
		return runSessionWizard(cmd, opts, registry, out)
	}

	// Startup owns project initialization, Git detection, and local
	// identity. It runs before the runtime so the identity surface below is
	// truthful, and it fast-paths when .ohgo/project.yml already exists.
	//
	// A cancel at the initialization gate is a clean exit, not an error: the
	// user chose not to initialize, and nothing was created.
	boot, err := startup.Ensure(opts.root, startup.Deps{
		Stdin:  os.Stdin,
		Stdout: out,
	})
	if errors.Is(err, startup.ErrCanceled) {
		_, _ = fmt.Fprintln(out, "initialization canceled; nothing was created.")
		return nil
	}
	if err != nil {
		return err
	}
	opts.settings = boot.Settings
	opts.projectID = boot.Project.ID

	resumeID, _ := cmd.Flags().GetInt64("resume")
	store, sess, closeStore, err := openSession(opts, resumeID)
	if err != nil {
		return err
	}
	defer closeStore()
	sessionRef := &atomic.Int64{}
	if sess != nil {
		sessionRef.Store(sess.ID)
	}
	opts.sessionID = sessionRef

	if resumeID > 0 {
		if err := applySessionAuthorityWithFallback(cmd, &opts, dynamicResolver(context.Background(), registry),
			credentialedModelFallback(registry), store, sess); err != nil {
			return err
		}
	}
	// Prune after the session is resolved so the live conversation is exempt
	// from both deletion and the retention count.
	activeSessionID := int64(0)
	if sess != nil {
		activeSessionID = sess.ID
	}
	pruneOnStartup(store, opts.settings, activeSessionID)

	// The gate is built here, before the loop, because the full-screen UI
	// installs its approval callback after the program exists. The plain REPL
	// keeps the stdin approver as the default.
	opts.security = opts.newSecurityGate(func(call ai.ToolCall, approval agent.Approval) (bool, string) {
		return approveToolCall(out, opts, call, approval)
	})
	// The session ledger exists before the tool set: the chart capability and
	// /usage must read the same measured owner, not two counters that drift.
	usage := &agent.UsageLog{}
	opts.usage = usage
	loop, err := buildLoop(opts, registry, out, store, sess, nil)
	if err != nil {
		return err
	}
	defer opts.closeMCP()
	defer tools.StopToolProcesses(loop.Tools())
	installAgentTxPendingProbe(loop.Tools(), &opts)

	// One ephemeral surface serves both interfaces. It is created here, not in
	// buildLoop, because it owns its own SUP-role runtime and is deliberately
	// absent from the session's persistence path.
	surface := newSupportSurface(supportBuilder(opts, registry))

	// The full-screen UI needs the loop before it can supply its approval
	// hook, so the routing happens here rather than inside buildLoop. A pipe or
	// a test never reaches this branch and keeps plain line output.
	if useInteractiveUI(cmd) {
		// The header effort badge shows the active reasoning level, or hides
		// when thinking is disabled: a default install (reasoning off) keeps
		// the legacy header rather than inventing a level.
		initialEffort := ""
		if opts.reasoning {
			initialEffort = opts.effort
		}
		programOpts := []tui.ProgramOption{tui.WithVersion(version), tui.WithEffort(initialEffort), tui.WithPromptHistory(history.Load(opts.root)), tui.WithSourceSyntax(sourceSyntaxCheckerForSettings(&opts.settings))}
		// Precedence: flag, then settings, then the environment default. The
		// environment matters because the wheel reaches the program by
		// different routes in different terminals, and a multiplexer that does
		// not forward alternate scroll needs mouse reporting to deliver it at
		// all — see tui.MouseDefaultFor for the measurement behind that.
		// An unrecognised value degrades to select so a typo never silently
		// costs the user drag-copy.
		mouse := opts.settings.Mouse
		if flag := flagValue(cmd, "mouse"); flag != "" {
			mouse = flag
		}
		if mouse == "" {
			mouse = tui.MouseDefaultFor(os.Getenv("TMUX"))
		}
		if tui.NormalizeMouse(mouse) == tui.MouseReport {
			programOpts = append(programOpts, tui.WithMouseReporting())
		}
		program := tui.NewProgram(loop, opts.model.Ref(), opts.model.ContextWindow, programOpts...)
		program.SetVerificationBoundaryTurns(opts.settings.VerificationBoundaryTurns)
		// The startup warning is printed on stderr before the alt-screen
		// opens, where it scrolls out of view. Record it in the transcript
		// too so the substitution stays visible inside ohgo.
		if opts.modelNotice != "" {
			program.PublishNotice(opts.modelNotice)
		}
		// The live browser is a capability; this wiring only makes its session
		// visible to the human. An interactive host shows a real window by
		// default (browser.headed overrides), publishes the session to the
		// status row, and exposes /browser to focus it. Headless hosts keep
		// the measurement path unchanged.
		if live, ok := tools.LiveBrowserFrom(loop.Tools()); ok {
			if browserSettings := opts.settings.Browser; browserSettings == nil || browserSettings.Headed == nil {
				live.SetHeaded(tools.HeadedBrowserAvailable())
			}
			live.SetSessionObserver(func(session tools.LiveBrowserSession) {
				program.PublishBrowserSession(tui.BrowserSession{
					Active: session.Active,
					URL:    session.URL,
					Headed: session.Headed,
					PID:    session.PID,
				})
			})
			program.SetBrowserFocus(live.FocusWindow)
			program.SetBrowserStop(live.StopSession)
		}
		scratch := installPromptScratch(program, opts.root)
		stopScratchSignals := installScratchSignalCleanup(func() { _ = scratch.ReleaseAll() })
		defer stopScratchSignals()
		// /update is a presentation surface over the same authority the CLI
		// command uses. Progress lands in header chrome while the operation
		// runs off the update goroutine; nothing installs until the human
		// invokes /update. A pending post-update transition is presented here
		// as a one-shot local acknowledgement.
		installUpdateLifecycle(program, boot.Settings, version)
		// The recovery store is opened before the UI runs; /undo and /redo
		// move through the same session timeline the loop records into.
		recoverer := openRecoveryService(opts.root)
		defer func() { _ = recoverer.Close() }()
		program.SetRecovery(recoverer)
		attachShellEscape(program, opts.root, opts.security, agentTxConfig(opts.root, opts.settings))
		controller := installTaskContinuity(program, opts.root, loop.Tools(), func() workspace.Workspace {
			return opts.authority()
		}, opts.budget)
		configureTaskPlanSources(controller, opts.root, func() string { return opts.model.Ref() })
		if controller != nil {
			loop.SetTaskIDSource(func() string {
				if current, ok := controller.Current(); ok {
					return current.ID
				}
				return ""
			})
		}
		// /commit follows the task continuity boundary: the active objective
		// is grouping evidence, not authority over the working tree.
		program.SetCommitHooks(commitHooks(opts.root, &opts.settings, registry, func() string {
			if controller == nil {
				return ""
			}
			if current, ok := controller.Current(); ok {
				return current.Objective
			}
			return ""
		}))
		installExperience(program, opts.root, opts.projectID)
		installAutonomy(program, opts)
		program.PublishAutonomy(string(opts.security.AutonomyMode()))
		program.SetCompletionContext(opts.root, structuralResolver(loop.Tools()))
		// A grant is bound to the task it was approved for, when the task layer
		// knows one. The task remains authoritative for continuity; the gate
		// only reads its identity.
		opts.security.SetTaskSource(func() string {
			if current, ok := controller.Current(); ok {
				return current.ID
			}
			return ""
		})

		// One harness serves the UI's commands; the REPL builds its own
		// further down from the same pieces, so both agree. It is installed
		// before the presentation choice below: output-first mode is a
		// different interaction boundary, not a different program, and it
		// must receive the same authority, session, approval, and command
		// seams the full-screen surface does.
		held := newHarness(registry, loop, store, sess, usage, &opts.settings, opts.root, opts.model)
		held.mcp = opts.mcpRuntime
		held.usage.SetPricing(opts.model.Cost, opts.model.Priced)
		held.workspace = opts.authority().Label()
		held.reasoningFlag = opts.reasoningFlag
		held.effortFlag = opts.effortFlag
		held.gate = opts.gate
		held.security = opts.security
		held.projectID = opts.projectID
		held.support = surface
		program.SetSupportStreamFunc(func(ctx context.Context, question string, onDelta func(string)) (string, error) {
			return surface.ask(ctx, question, onDelta)
		})
		program.SetSupportInfo(held.SupportInfo)
		// Adaptive next steps reuse the SUP role per request and keep no
		// conversation; the setting decides whether a settled turn asks.
		program.SetSuggestionMode(opts.settings.SuggestionMode())
		gitBranch, gitStatus := boot.Git.BranchStatus()
		program.SetWorkspaceDirtyPaths(boot.Git.DirtyPaths)
		program.SetSuggestionProvider(suggestionRunner(&opts.settings, registry,
			gitWorkspaceState(gitBranch, gitStatus), func() string { return loop.Model().Ref() }))
		program.SetSuggestionModeChangedHandler(func(mode string) {
			opts.settings.IntelligentSuggestions = config.NormalizeSuggestionMode(mode)
			if err := config.Save(opts.settings); err != nil {
				fmt.Fprintf(os.Stderr, "ohgo: could not save suggestion preference: %v\n", err)
			}
		})
		program.SetMentionLister(mentionLister(opts.root))
		program.SetMentionReader(mentionReader(opts.root))
		program.SetMentionImageReader(mentionImageReader(opts.root))

		// The header effort badge follows the session role's effective level.
		// The reporter reads the configuration authority (role effort, then
		// the global default) through the same reasoning mapping the loop
		// uses, so the badge and the request agree. Disabled thinking
		// reports "" and the badge hides.
		program.SetEffortProvider(held.currentEffort)
		program.PublishEffort(held.currentEffort())
		// Reasoning is selected from the work after the task contract (and any
		// approved objective) is resolved. The host owns the policy; the
		// program installs it on the loop for every provider request in the
		// run, so budget, context, and newly recorded evidence stay current.
		program.SetReasoningSelector(func(intent workspace.IntentContract, text string, facts agent.ReasoningFacts) (bool, string) {
			var current *task.Task
			if controller != nil {
				if open, ok := controller.Current(); ok {
					opened := open
					current = &opened
				}
			}
			return held.reasoningForWork(intent, hostRequestRequirement(controller, text, ""), current, facts)
		})

		// A resumed session replays its transcript, so the UI continues rather
		// than restarts. Loading it here means a failure is fatal rather than a
		// silently empty session.
		var history []agent.Message
		if sess != nil && resumeID > 0 {
			history, err = loadHistory(store, sess)
			if err != nil {
				return err
			}
		}
		if store != nil && sess != nil {
			program.AttachSession(store, sess, history)
		}

		program.SetModelSwitcher(
			func(id string) error {
				// The mid-session switcher shares the catalog's resolver, so a
				// model offered by `ohgo models` is guaranteed to be switchable
				// and a typo gets the same message either way.
				_, err := held.SwitchModel(context.Background(), id)
				return err
			},
			func() string {
				return held.model.Ref()
			},
		)
		program.SetUsageLog(held.usage)
		program.SetCompactor(func(ctx context.Context, req tui.CompactionRequest) (agent.CompactResult, error) {
			return held.CompactHistory(ctx, req)
		})
		program.SetDoctorFunc(held.DoctorLines)
		program.SetMCPHooks(mcpHooks(opts))
		program.SetProvidersFunc(held.ProviderRows)
		program.SetProbeFunc(func(ctx context.Context) tui.ProbeFinished {
			return held.ProbeCurrent(ctx)
		})
		program.SetCredentialDeleter(func(provider string) (string, error) {
			return held.Disconnect(provider)
		})
		program.SetConnectHooks(connectHooks(held))
		program.SetModelLister(func() []string { return modelRefs(held.registry) })
		held.primeCatalog()
		program.SetCatalogHooks(tui.CatalogHooks{
			Snapshot: held.catalogSnapshot,
			Refresh: func(ctx context.Context, seq int) tea.Cmd {
				return refreshModelCatalog(ctx, held, seq)
			},
			Warm: func(ctx context.Context, seq int) tea.Cmd {
				return warmModelCatalog(ctx, held, seq)
			},
		})
		// The model control plane: the provider pane, the role assignments,
		// and the one seam /model writes through. The program owns none of
		// this — it renders what the harness reports and hands edits back.
		program.SetModelControl(tui.ModelControlHooks{
			Providers: func() []tui.ProviderRow { return held.ProviderPaneRows() },
			Roles:     func() []tui.RoleAssignment { return held.RoleAssignments() },
			ActiveRole: func() string {
				return strings.ToLower(opts.authority().String())
			},
			Assign: func(update tui.RoleAssignment) (tui.RoleAssignment, []tui.RoleAssignment, error) {
				return held.AssignRole(update)
			},
			SetEffort: func(role, effort string) (tui.RoleAssignment, []tui.RoleAssignment, error) {
				return held.SetEffort(role, effort)
			},
			Effort:          held.EffortAssignment,
			EffectiveWindow: func() int { return held.model.ContextWindow },
			SaveKey: func(provider, key string) error {
				return held.SavePlaneKey(provider, key)
			},
			Endpoints: func() []tui.EndpointOption { return held.EndpointOptions() },
			SaveEndpoint: func(draft tui.EndpointDraft) ([]tui.EndpointOption, error) {
				return held.SaveEndpoint(draft)
			},
			DeleteEndpoint: func(key string) ([]tui.EndpointOption, error) {
				return held.DeleteEndpoint(key)
			},
			ProbeEndpoint: func(ctx context.Context, draft tui.EndpointDraft) tui.EndpointProbeResult {
				return held.ProbeEndpoint(ctx, draft)
			},
		})
		// Workspace commands route through the harness seam: the program never
		// owns authority, it asks the owner to move it at a turn boundary.
		installWorkspaceHooks(program, held, controller, &opts)
		program.SetJobsLister(func() []tui.JobItem {
			for _, tool := range loop.Tools() {
				bash, ok := tool.(*tools.BashTool)
				if !ok {
					continue
				}
				var items []tui.JobItem
				for _, job := range bash.Jobs().Snapshot() {
					items = append(items, tui.JobItem{
						ID:       job.ID,
						Command:  job.Command,
						Running:  job.Running,
						ExitCode: job.ExitCode,
						Elapsed:  job.Elapsed.Round(time.Millisecond).String(),
						Tail:     job.OutputTail,
					})
				}
				return items
			}
			return nil
		})
		if store != nil {
			installSessionManager(program, store, held, opts)
		}
		program.SetTheme(opts.settings.ThemePreference())
		program.SetThemeChangedHandler(func(theme string) {
			opts.settings.Theme = theme
			if err := config.Save(opts.settings); err != nil {
				fmt.Fprintf(os.Stderr, "ohgo: could not save theme: %v\n", err)
			}
		})
		program.SetTaskRailEnabled(opts.settings.TaskRailEnabled())
		program.SetTaskRailChangedHandler(func(enabled bool) {
			opts.settings.TaskRail = &enabled
			if err := config.Save(opts.settings); err != nil {
				fmt.Fprintf(os.Stderr, "ohgo: could not save task rail preference: %v\n", err)
			}
		})
		program.SetFinalSyntaxFallback(sourceSyntaxOptions(&opts.settings).ExternalJSFallback)
		program.SetFinalSyntaxFallbackChangedHandler(func(enabled bool) {
			if err := setFinalSyntaxFallback(&opts.settings, enabled); err != nil {
				fmt.Fprintf(os.Stderr, "ohgo: could not save final syntax preference: %v\n", err)
			}
		})
		installAgentTxSettings(program, &opts, loop)
		installAgentTxGuard(program, &opts, loop)
		installAgentTxRunSelection(program, &opts, loop)
		program.SetCleanupSettings(opts.settings.AutoPruneEnabled(), opts.settings.KeepRecentSessions())
		program.SetCleanupChangedHandler(func(autoPrune bool, keepRecent int) {
			opts.settings.SetCleanup(autoPrune, keepRecent)
			if err := config.Save(opts.settings); err != nil {
				fmt.Fprintf(os.Stderr, "ohgo: could not save cleanup preference: %v\n", err)
			}
		})
		program.SetCleanupRunner(func(keepRecent int, activeSessionID int64) (int, error) {
			if store == nil {
				return 0, errors.New("session store is unavailable")
			}
			result, err := store.PruneSessionsExcept(keepRecent, activeSessionID)
			if err != nil {
				return 0, err
			}
			return result.DeletedCount(), nil
		})
		style := opts.authority().Style()
		program.PublishWorkspace(tui.WorkspaceUpdated{
			Cwd:             opts.root,
			HasCwd:          true,
			HasSession:      sess != nil,
			Session:         sessionLabel(sess),
			Workspace:       style.Label,
			WorkspaceAccent: style.Accent,
			HasWorkspace:    true,
		})
		// The runtime identity surface shows who, where, and what state.
		// All values come from startup's observed state, never invented.
		branch, gitStatus := boot.Git.BranchStatus()
		program.PublishIdentity(tui.IdentityUpdated{
			User:      boot.Project.WorkerName(),
			Greeting:  boot.Greeting,
			GitBranch: branch,
			GitStatus: gitStatus,
			// The measured counts let /status name which kind of change is
			// present; Known marks them real so an unknown status never
			// renders as a clean tree.
			GitStaged:    boot.Git.Summary.Staged,
			GitModified:  boot.Git.Summary.Unstaged,
			GitUntracked: boot.Git.Summary.Untracked,
			GitKnown:     boot.Git.Known,
			Ready:        "ready",
		})

		if !opts.autoApprove {
			// The trusted approval interaction belongs to the program that is
			// actually running. Wiring it anywhere else deadlocks: the tool
			// would block on an answer channel no UI is reading. The policy
			// still runs for every call; this only supplies the human answer
			// for an APPROVE decision.
			opts.security.SetAsk(program.ApprovalFunc())
		}
		// The program owns turn output and persistence here (transcript via
		// events, store via runTurn): the loop's hooks must stay silent, or
		// every turn prints raw text over the alt-screen and persists twice.
		// The one exception is the ledger: it records structured fields only
		// and emits nothing, so the result stage is not lost in the TUI path.
		loop.SetTurnHook(func(turn agent.Turn) { opts.security.RecordTurn(turn) })
		loop.SetCompactHook(func(result agent.CompactResult) {
			mode := result.Mode
			if mode == "" {
				mode = "compacted"
			}
			program.PublishNotice(fmt.Sprintf("context %s · %s → %s tokens · task continuity preserved",
				mode, formatTokens(result.BeforeTokens), formatTokens(result.AfterTokens)))
			// Compaction rebuilds context; the checkpoint must survive it
			// unchanged. Syncing re-records the same task state, so a crash
			// between compaction and the next turn resumes the same task.
			program.SyncTask()
		})
		// The presentation boundary is the last choice: everything above is
		// the one program both surfaces render. Output-first writes the
		// transcript to the terminal and keeps a single live region; the
		// full-screen surface owns a viewport instead.
		if live, _ := cmd.Flags().GetBool("live"); live {
			return program.RunLive()
		}
		return program.Run()
	}

	writeREPLHeader(out, opts, boot.Greeting)
	// The plain REPL reads a terminal, so a cached update hint is safe to
	// print once here. A background refresh is persisted and picked up at the
	// next prompt boundary, never while the user is typing. The context keeps
	// the one bounded check inside the REPL lifetime.
	updateCtx, cancelUpdate := context.WithCancel(context.Background())
	defer cancelUpdate()
	updateAlert := startUpdateObserverContext(updateCtx, boot.Settings, version, nil)

	var history []agent.Message
	if sess != nil && resumeID > 0 {
		history, err = loadHistory(store, sess)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "resumed session %d (%d messages)\n", sess.ID, len(history))
	}

	plain := newHarness(registry, loop, store, sess, usage, &opts.settings, opts.root, opts.model)
	plain.mcp = opts.mcpRuntime
	plain.rec = openRecoveryService(opts.root)
	defer func() { _ = plain.rec.Close() }()
	plain.usage.SetPricing(opts.model.Cost, opts.model.Priced)
	plain.workspace = opts.authority().Label()
	plain.reasoningFlag = opts.reasoningFlag
	plain.effortFlag = opts.effortFlag
	plain.gate = opts.gate
	plain.security = opts.security
	plain.projectID = opts.projectID
	plain.support = surface
	plain.updateNotice = updateAlert
	plain.tasks = newHeadlessTaskHost(opts.root, plain.loop.Tools(), func() workspace.Workspace { return plain.activeWorkspace() })
	if plain.tasks != nil {
		configureTaskPlanSources(plain.tasks.controller, opts.root, func() string { return plain.model.Ref() })
		plain.loop.SetTaskIDSource(plain.tasks.taskID)
	}
	// A plain-REPL prompt is one run, exactly like a TUI turn: it starts a
	// fresh root grant, while the holder keeps every spawner pointed at the
	// grant the loop is currently enforcing.
	plain.newBudget = func() *budget.Budget {
		grant := opts.newBudget()
		opts.budget.Set(grant)
		return grant
	}
	// The line-oriented REPL uses the same tool-boundary handoff as the
	// full-screen path: a staged task moves between BUILD and FUZZ when the
	// model's own action requires the other capability. Crossing ASK is not
	// automatic, so the policy leaves it to the explicit /ask command.
	var replHandoffMu sync.Mutex
	plain.loop.SetWorkspaceHandoff(func(_ ai.ToolCall, tool agent.Tool, args map[string]any) bool {
		replHandoffMu.Lock()
		defer replHandoffMu.Unlock()
		decision, ok := automaticToolHandoff(plain.activeWorkspace(), plain.activeContract(), tool, args)
		if !ok {
			return false
		}
		from := plain.activeWorkspace()
		if plain.tasks != nil && plain.tasks.controller != nil {
			if err := plain.tasks.controller.CheckAutomaticSwitch(); err != nil {
				_, _ = plain.tasks.controller.Pause(err.Error())
				_, _ = fmt.Fprintf(out, "handoff blocked: %v\n", err)
				return false
			}
		}
		if _, err := plain.SwitchWorkspace(decision.Target.String()); err != nil {
			_, _ = fmt.Fprintf(out, "workspace: %v\n", err)
			return false
		}
		if plain.tasks != nil && plain.tasks.controller != nil {
			if err := plain.tasks.controller.RecordAutomaticSwitch(from, decision.Target, decision.Reason, ""); err != nil {
				_, _ = fmt.Fprintf(out, "task continuity: %v\n", err)
			}
		}
		_, _ = fmt.Fprintf(out, "workspace %s -> %s: %s\n",
			from.Label(), decision.Target.Label(), decision.Reason)
		return true
	})
	// The REPL's /new moves plain.sess; the turn hook must persist to the
	// session that is live when the turn finishes, not the pointer captured
	// when the loop was built.
	installPlainTurnHook(plain.loop, out, store, func() *session.Session { return plain.sess }, opts.security)
	return repl(plain, out, os.Stdin, history)
}

// installPlainTurnHook makes the plain REPL's loop persist each finished turn
// to the live session rather than the session pointer captured at build time.
// /new replaces the session while the loop instance stays reused.
func installPlainTurnHook(loop *agent.Loop, out io.Writer, store *session.Store, current func() *session.Session, security *securityGate) {
	if loop == nil {
		return
	}
	loop.SetTurnHook(func(turn agent.Turn) {
		printTurn(out, turn)
		if store != nil && current != nil {
			if sess := current(); sess != nil {
				persistTurn(store, *sess, turn)
			}
		}
		if security != nil {
			security.RecordTurn(turn)
		}
	})
}
