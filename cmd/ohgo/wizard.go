package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/PizenLabs/ohgo/internal/agent"
	"github.com/PizenLabs/ohgo/internal/config"
	"github.com/PizenLabs/ohgo/internal/continuity/session"
	"github.com/PizenLabs/ohgo/internal/continuity/task"
	"github.com/PizenLabs/ohgo/internal/control/workspace"
	"github.com/PizenLabs/ohgo/internal/execution/tools"
	"github.com/PizenLabs/ohgo/internal/history"
	"github.com/PizenLabs/ohgo/internal/project"
	"github.com/PizenLabs/ohgo/internal/provider/ai"
	"github.com/PizenLabs/ohgo/internal/startup"
	"github.com/PizenLabs/ohgo/internal/tui"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"
)

// runSessionWizard starts the full-screen UI with in-canvas onboarding.
//
// It is the TUI counterpart to startup.Ensure: the same four decisions in
// the same order (Git, runtime-state ignore, worker, project), collected by an
// InitWizardModel instead of stdin prompts, and committed through the same
// seams (startup.InitGit, startup.EnsureGitignore, project.EnsureWith).
// Nothing on disk changes before Complete runs, so quitting the wizard leaves
// nothing created behind, exactly like cancelling the stdin gate.
//
// The terminal is entered once: the wizard renders between the header and
// footer of the same Program that serves the session, and completion drops
// the modal onto the idle canvas without clearing or re-initializing the
// screen. No os.Stdin read happens on this path.
func runSessionWizard(cmd *cobra.Command, opts options, registry *ai.Registry, out io.Writer) error {
	d := startup.Discover(opts.root)

	// The store opens before the project identity exists; the session is
	// created in Complete, once the identity it belongs to is committed.
	store, closeStore, err := openStore()
	if err != nil {
		return err
	}
	defer closeStore()

	// The gate is created before the loop so the wizard's program can install
	// its approval callback once it exists. The artifact tool resolves its
	// session through this shared binding because no session exists yet.
	opts.security = opts.newSecurityGate(nil)
	opts.sessionID = &atomic.Int64{}
	loop, err := buildLoop(opts, registry, out, store, nil, nil)
	if err != nil {
		return err
	}
	defer opts.closeMCP()
	defer tools.StopToolProcesses(loop.Tools())

	surface := newSupportSurface(supportBuilder(opts, registry))

	initialEffort := ""
	if opts.reasoning {
		initialEffort = opts.effort
	}
	programOpts := []tui.ProgramOption{tui.WithVersion(version), tui.WithEffort(initialEffort), tui.WithPromptHistory(history.Load(opts.root)), tui.WithSourceSyntax(sourceSyntaxCheckerForSettings(&opts.settings))}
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
	scratch := installPromptScratch(program, opts.root)
	stopScratchSignals := installScratchSignalCleanup(func() { _ = scratch.ReleaseAll() })
	defer stopScratchSignals()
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
	opts.security.SetTaskSource(func() string {
		if current, ok := controller.Current(); ok {
			return current.ID
		}
		return ""
	})

	if live, _ := cmd.Flags().GetBool("live"); live {
		return program.RunLive()
	}

	held := newHarness(registry, loop, store, nil, &agent.UsageLog{}, &opts.settings, opts.root, opts.model)
	held.mcp = opts.mcpRuntime
	held.rec = recoverer
	held.usage.SetPricing(opts.model.Cost, opts.model.Priced)
	held.workspace = opts.authority().Label()
	held.reasoningFlag = opts.reasoningFlag
	held.effortFlag = opts.effortFlag
	held.gate = opts.gate
	held.security = opts.security
	held.support = surface
	program.SetSupportStreamFunc(func(ctx context.Context, question string, onDelta func(string)) (string, error) {
		return surface.ask(ctx, question, onDelta)
	})
	program.SetSupportInfo(held.SupportInfo)
	program.SetSuggestionMode(opts.settings.SuggestionMode())
	program.SetSuggestionProvider(suggestionRunner(&opts.settings, registry,
		workspaceSummary(opts.root)(), func() string { return loop.Model().Ref() }))
	program.SetSuggestionModeChangedHandler(func(mode string) {
		opts.settings.IntelligentSuggestions = config.NormalizeSuggestionMode(mode)
		if err := config.Save(opts.settings); err != nil {
			fmt.Fprintf(os.Stderr, "ohgo: could not save suggestion preference: %v\n", err)
		}
	})
	program.SetMentionLister(mentionLister(opts.root))
	program.SetMentionReader(mentionReader(opts.root))
	program.SetMentionImageReader(mentionImageReader(opts.root))

	program.SetEffortProvider(held.currentEffort)
	program.PublishEffort(held.currentEffort())

	program.SetModelSwitcher(
		func(id string) error {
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
	installWorkspaceHooks(program, held, controller, &opts)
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
		Workspace:       style.Label,
		WorkspaceAccent: style.Accent,
		HasWorkspace:    true,
	})

	resumeID, _ := cmd.Flags().GetInt64("resume")
	program.SetInitWizard(
		tui.NewInitWizard(!d.HasGit, startup.NeedsIgnore(d), startup.WorkerSuggestion(d, opts.settings), startup.ProjectSuggestion(d)),
		tui.InitWizardHooks{Complete: wizardComplete(cmd, &opts, registry, d, store, held, program, resumeID)},
	)

	if !opts.autoApprove {
		opts.security.SetAsk(program.ApprovalFunc())
	}
	loop.SetTurnHook(nil)
	loop.SetCompactHook(func(result agent.CompactResult) {
		program.PublishNotice(fmt.Sprintf("context compacted: %d messages summarised, %d retained",
			result.Compacted, result.Retained))
		program.SyncTask()
	})
	return program.Run()
}

// wizardComplete commits one finished onboarding run. It collects the Git,
// ignore, worker, and project decisions first and mutates disk only
// afterwards, mirroring startup.Ensure: git init on main, then the optional
// .gitignore rule, then project.yml, then the session. It runs on the Bubble
// Tea update goroutine (see InitWizardHooks), so it attaches the session and
// publishes chrome directly. A failed commit returns an error and the wizard
// reopens its final step for retry.
func wizardComplete(cmd *cobra.Command, opts *options, registry *ai.Registry, d startup.Discovery, store *session.Store, held *harness, program *tui.Program, resumeID int64) func(tui.InitWizardDecision) (tui.IdentityUpdated, string, error) {
	return func(dec tui.InitWizardDecision) (tui.IdentityUpdated, string, error) {
		var notes []string
		if dec.WantGit {
			if !startup.GitAvailable() {
				notes = append(notes, "git is unavailable; continuing without a repository.")
			} else if err := startup.InitGit(d.Dir); err != nil {
				notes = append(notes, fmt.Sprintf("git init failed: %v; continuing without a repository.", err))
			} else {
				notes = append(notes, "Git initialized on main.")
			}
		}
		if dec.IgnoreOhgo {
			if _, err := startup.EnsureGitignore(d.Root); err != nil {
				notes = append(notes, fmt.Sprintf("Failed to update .gitignore: %v", err))
			} else if !startup.InspectGitignore(d.Root).IgnoresOhgo {
				notes = append(notes, "Failed to verify .gitignore: .ohgo/ is not ignored.")
			}
		}

		identity, err := project.EnsureWith(d.Dir, project.Metadata{Name: dec.Project, Worker: dec.Worker})
		if err != nil {
			return tui.IdentityUpdated{}, "", fmt.Errorf("commit project: %w", err)
		}
		held.projectID = identity.ID
		opts.projectID = identity.ID

		git := startup.DescribeGit(d.Dir)
		branch, gitStatus := git.BranchStatus()
		facts := tui.IdentityUpdated{
			User:         identity.WorkerName(),
			Greeting:     startup.Greeting(identity.WorkerName(), time.Now()),
			GitBranch:    branch,
			GitStatus:    gitStatus,
			GitStaged:    git.Summary.Staged,
			GitModified:  git.Summary.Unstaged,
			GitUntracked: git.Summary.Untracked,
			GitKnown:     git.Known,
			Ready:        "ready",
		}

		if store != nil && held.sess == nil {
			if serr := attachWizardSession(cmd, opts, registry, store, held, program, identity.ID, resumeID); serr != nil {
				return tui.IdentityUpdated{}, "", serr
			}
		}

		// The model fallback warning belongs in the completion notice too:
		// the stderr line predates the full-screen wizard and would be hidden
		// behind it.
		if opts.modelNotice != "" {
			notes = append(notes, opts.modelNotice)
		}

		// Onboarding has finished, so the program is now the interactive
		// session /update belongs to. Wiring the lifecycle here keeps the
		// wizard from hiding a pending post-update acknowledgement behind its
		// own modal; the card opens after the dialog closes.
		installUpdateLifecycle(program, opts.settings, version)

		notice := "runtime ready"
		if name := identity.WorkerName(); name != "" {
			notice = "Welcome, " + name + " — runtime ready"
		}
		if len(notes) > 0 {
			notice = strings.Join(notes, "\n") + "\n" + notice
		}
		return facts, notice, nil
	}
}

// attachWizardSession creates (or resumes) the session for a newly
// onboarded project and wires it into the running program. The store
// predates the project identity, so this runs at commit time rather than
// before the UI starts.
func attachWizardSession(cmd *cobra.Command, opts *options, registry *ai.Registry, store *session.Store, held *harness, program *tui.Program, projectID string, resumeID int64) error {
	if resumeID > 0 {
		sess, err := store.Get(resumeID)
		if err != nil {
			if errors.Is(err, session.ErrSessionNotFound) {
				return fmt.Errorf("%w: %d", session.ErrSessionNotFound, resumeID)
			}
			return err
		}
		history, err := loadHistory(store, &sess)
		if err != nil {
			return err
		}
		if err := applySessionAuthorityWithFallback(cmd, opts, dynamicResolver(context.Background(), registry),
			credentialedModelFallback(registry), store, &sess); err != nil {
			return err
		}
		// The loop predates the authority restore, so it moves when the
		// session names a different model than the resolved one.
		if current := held.model.Ref(); current != opts.model.Ref() {
			if _, err := held.SwitchModel(context.Background(), opts.model.Ref()); err != nil {
				return fmt.Errorf("resume: session model: %w", err)
			}
		}
		held.workspace = opts.authority().Label()
		// The loop predates the authority restore, so its gate follows
		// the restored workspace.
		held.applyAuthority(opts.authority())
		sessCopy := sess
		held.bindSession(&sessCopy)
		if opts.sessionID != nil {
			opts.sessionID.Store(sessCopy.ID)
		}
		program.AttachSession(store, held.sess, history)
		program.PublishWorkspace(tui.WorkspaceUpdated{
			HasSession: true,
			Session:    sessionLabel(held.sess),
		})
		pruneOnStartup(store, opts.settings, sess.ID)
		return nil
	}

	sess, err := store.CreateWith(session.CreateOptions{
		Cwd:       opts.root,
		Model:     opts.model.Ref(),
		Workspace: opts.authority().String(),
		Project:   projectID,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "ohgo: sessions disabled: %v\n", err)
		return nil
	}
	sessCopy := sess
	held.bindSession(&sessCopy)
	if opts.sessionID != nil {
		opts.sessionID.Store(sessCopy.ID)
	}
	program.AttachSession(store, held.sess, nil)
	program.PublishWorkspace(tui.WorkspaceUpdated{
		HasSession: true,
		Session:    sessionLabel(held.sess),
	})
	pruneOnStartup(store, opts.settings, sess.ID)
	return nil
}
