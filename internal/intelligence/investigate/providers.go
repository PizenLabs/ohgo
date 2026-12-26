package investigate

import (
	"context"
	"fmt"
	"strings"

	"github.com/PizenLabs/ohgo/internal/intelligence/ast"
	"github.com/PizenLabs/ohgo/internal/intelligence/evidence"
	"github.com/PizenLabs/ohgo/internal/intelligence/planner"
	"github.com/PizenLabs/ohgo/internal/intelligence/retrieval"
	"github.com/PizenLabs/ohgo/internal/intelligence/structural"
)

// workspaceRooter is the optional seam a source can implement to report the
// effective workspace root (for example an active transaction shadow).
type workspaceRooter interface {
	WorkspaceRoot() string
}

func providerWorkspaceRoot(fallback string, source any) string {
	if rooter, ok := source.(workspaceRooter); ok {
		if root := strings.TrimSpace(rooter.WorkspaceRoot()); root != "" {
			return root
		}
	}
	return fallback
}

// StructuralProvider adapts the adaptive structural analyzer to the provider
// contract. It observes; it never runs a strategy the planner did not select.
type StructuralProvider struct {
	Source structural.Source
	Cache  structural.Cache
	Root   string
}

// Name implements Provider.
func (p *StructuralProvider) Name() planner.Provider { return planner.ProviderStructural }

// Available implements Provider.
func (p *StructuralProvider) Available(context.Context) bool { return p != nil && p.Source != nil }

// Observe implements Provider.
func (p *StructuralProvider) Observe(ctx context.Context, req Request, step planner.Step, _ *Meter) (Observation, error) {
	intent, focus, ok := structuralRequest(req)
	if !ok {
		return Observation{
			Outcome: OutcomeUnavailable,
			Issues:  []string{"semantic request has no structural intent"},
		}, nil
	}
	analysis, err := structural.NewAnalyzer(p.Source, p.Cache).Analyze(ctx, structural.Request{
		// Level is the maximum authorised resolution, not a forced one. A
		// target-shaped step needs the symbol-neighborhood strategy to be
		// allowed to run; the default package level silently skipped it and
		// left every impact/flow answer without a focus report.
		Intent: intent, Focus: focus, Level: structural.LevelRelationship,
		MaxFiles: 4000, MaxSteps: 5,
	})
	if err != nil {
		return Observation{}, fmt.Errorf("structural analysis: %w", err)
	}
	outcome := OutcomeSuccess
	if !analysis.Coverage.Complete() {
		outcome = OutcomePartial
	}
	snapshotID := analysis.Snapshot.Source.SnapshotID
	if snapshotID == "" {
		snapshotID = fmt.Sprintf("structural:%s:%d", analysis.AnalyzerVersion, analysis.Coverage.Files)
	}
	freshness := structuralFreshness(analysis)
	scope := evidence.Scope{Workspace: providerWorkspaceRoot(p.Root, p.Source), Path: focus}
	observation := Observation{
		Outcome:    outcome,
		Source:     "native",
		State:      analysis.Coverage.State,
		Confidence: analysis.Coverage.Confidence,
		Coverage:   structuralCoverage(intent, analysis),
		Summary: fmt.Sprintf("%d files, %d modules, architecture %s (%s), coverage %s; freshness %s",
			analysis.Coverage.Files, len(analysis.Manifests.Manifests),
			analysis.Architecture.Pattern, analysis.Architecture.State, analysis.Coverage.State, freshness),
	}
	if observation.Confidence <= 0 {
		observation.Confidence = 0.4
	}
	record := func(subject, relation, object string, state evidence.State, confidence float64, note string) {
		observation.Records = append(observation.Records, evidence.Record{
			Kind: evidence.KindRelationship, Provider: evidence.ProviderStructural,
			Source: evidence.SourceAST, Subject: subject, Relation: relation, Object: object,
			State: state, Confidence: confidence, Freshness: freshness,
			Scope: scope, SnapshotID: snapshotID, Note: capText(note, maxSummaryChars),
		})
	}
	addFact := func(subject, detail string) {
		observation.Facts = append(observation.Facts, Fact{
			Provider: string(p.Name()), Subject: subject, Detail: detail, Freshness: freshness,
		})
	}
	for _, manifest := range analysis.Manifests.Manifests {
		record("manifest:"+manifest.Path, "declares", manifest.Kind, evidence.Observed, 0.9,
			strings.TrimSpace(manifest.Language+" "+manifest.Framework))
		addFact(manifest.Path, strings.TrimSpace(manifest.Kind+" "+manifest.Language+" "+manifest.Framework))
	}
	for _, workspace := range analysis.Manifests.Workspaces {
		record("workspace:"+workspace, "member_of", "module:"+analysis.Manifests.Module, evidence.Observed, 0.9, "")
	}
	architecture := analysis.Architecture
	if architecture.Pattern != "" && architecture.Pattern != "not-established" {
		record("repository", "architecture", architecture.Pattern, architecture.State, architecture.Confidence,
			architecture.Basis+" "+strings.Join(architecture.Evidence, "; "))
		addFact("architecture", fmt.Sprintf("%s (%s, confidence %.2f)",
			architecture.Pattern, architecture.State, architecture.Confidence))
	}
	for _, boundary := range analysis.Boundaries {
		record("boundary:"+boundary.From, "crosses_to", boundary.To, boundary.Evidence.State, boundary.Evidence.Confidence,
			fmt.Sprintf("%d crossings", boundary.Crossings))
		addFact("boundary", fmt.Sprintf("%s -> %s (%d crossings, %s)",
			boundary.From, boundary.To, boundary.Crossings, boundary.Evidence.State))
	}
	for _, sample := range analysis.Samples {
		record("file:"+sample.Path, "representative_of", sample.NodeID, sample.Evidence.State, sample.Evidence.Confidence, sample.Reason)
	}
	if analysis.Survey != nil {
		survey := analysis.Survey
		record("survey", "covers", fmt.Sprintf("%d/%d modules", survey.Explored, len(survey.Modules)),
			survey.Evidence.State, survey.Evidence.Confidence, survey.Evidence.Reason)
		addFact("repository survey", fmt.Sprintf("%d modules, %d represented, %d unexplored (%s)",
			len(survey.Modules), survey.Explored, len(survey.Unexplored), survey.Evidence.State))
		for _, module := range survey.Unexplored {
			addFact("unexplored module", module+" has no sampled source coordinate")
		}
		if len(survey.Unexplored) > 0 {
			observation.Issues = append(observation.Issues,
				fmt.Sprintf("%d modules have no sampled source coordinate", len(survey.Unexplored)))
		}
	}
	if analysis.Focus != nil {
		switch {
		case !analysis.Focus.Found:
			observation.Issues = append(observation.Issues,
				"structural focus was not found; absence is unresolved, not proof that the target does not exist")
		case analysis.Focus.Ambiguous:
			observation.Issues = append(observation.Issues,
				"structural focus is ambiguous: "+strings.Join(analysis.Focus.Candidates, ", "))
		default:
			addFact(analysis.Focus.Selector, fmt.Sprintf("%d references, %d callers, %d callees, %d importers, %d tests",
				analysis.Focus.References, analysis.Focus.Callers, analysis.Focus.Callees,
				analysis.Focus.Importers, analysis.Focus.Tests))
			for _, call := range analysis.Focus.Calls {
				relation := "calls"
				if call.Direction == "caller" {
					relation = "called_by"
				}
				record(analysis.Focus.Selector, relation, call.Symbol, evidence.Observed, 0.9,
					fmt.Sprintf("%s:%d", call.Path, call.Line))
				addFact(call.Direction, fmt.Sprintf("%s at %s:%d", call.Symbol, call.Path, call.Line))
			}
			for _, importer := range analysis.Focus.ImporterPaths {
				addFact("importer", importer)
			}
		}
	}
	for _, issue := range analysis.Issues {
		observation.Issues = append(observation.Issues, issue.Code+": "+issue.Detail)
	}
	if analysis.Drift != nil {
		report := analysis.Drift
		record("documentation", "claims_checked", fmt.Sprintf("%d paths", report.Claims),
			report.Evidence.State, report.Evidence.Confidence, report.Evidence.Reason)
		addFact("documentation drift", fmt.Sprintf("%d path claims, %d resolved, %d findings (%s)",
			report.Claims, report.Resolved, len(report.Findings), report.Evidence.State))
		for _, finding := range report.Findings {
			record("doc:"+finding.Document, "claims_path", finding.Target,
				finding.Source.State, finding.Source.Confidence, finding.Detail)
			observation.Facts = append(observation.Facts, Fact{
				Provider: string(p.Name()), Source: "documentation",
				Subject:   fmt.Sprintf("%s:%d", finding.Document, finding.Line),
				Detail:    fmt.Sprintf("%s [%s] %s", finding.Code, finding.Severity, finding.Target),
				Freshness: freshness,
			})
		}
		if len(report.Documents) == 0 {
			observation.Issues = append(observation.Issues, "no documentation file was inventoried to compare")
		}
	}
	if analysis.Snapshot.Source.StaleFiles > 0 {
		observation.Issues = append(observation.Issues, fmt.Sprintf(
			"%d source files are stale; their declarations are excluded and the analysis is partial",
			analysis.Snapshot.Source.StaleFiles))
	}
	observation.Sufficient = structuralSufficient(intent, analysis)
	if req.Intent == planner.IntentVerify && (analysis.Focus == nil || analysis.Focus.Tests == 0) {
		// A verification question asks which tests exercise the target. A
		// symbol with callers but no associated test is not sufficient
		// evidence for that question, even though it is sufficient for impact.
		observation.Sufficient = false
	}
	return observation, nil
}

// structuralFreshness projects the analysis coverage onto the evidence
// freshness vocabulary. A stale record or an incomplete analysis is never
// presented as a current fact.
func structuralFreshness(analysis structural.Analysis) evidence.Freshness {
	source := analysis.Snapshot.Source
	switch {
	case source.State == ast.FreshnessStale || source.StaleFiles > 0:
		return evidence.FreshnessStale
	case source.State != ast.FreshnessCurrent:
		return evidence.FreshnessUnknown
	case analysis.Coverage.State == structural.StateUnknown:
		return evidence.FreshnessUnknown
	case analysis.Coverage.Complete() &&
		(analysis.Request.Intent == structural.IntentDrift || source.StructuralComplete):
		return evidence.FreshnessCurrent
	default:
		return evidence.FreshnessUnverified
	}
}

// structuralSufficient reports whether the native answer already covers the
// information need. It is deliberately conservative: a found target with no
// relationship is not sufficient for an impact or flow question, and an
// established architecture pattern is.
func structuralSufficient(intent structural.Intent, analysis structural.Analysis) bool {
	if analysis.Snapshot.Source.StaleFiles > 0 {
		switch intent {
		case structural.IntentArchitecture, structural.IntentImpact,
			structural.IntentFlow, structural.IntentIsolation:
			// A missing edge may be in a stale record, so a relational answer
			// cannot be called sufficient while the snapshot contains stale
			// declarations.
			return false
		}
	}
	switch intent {
	case structural.IntentProject:
		return analysis.Coverage.Files > 0
	case structural.IntentArchitecture:
		return analysis.Architecture.Pattern != "" &&
			analysis.Architecture.Pattern != "not-established" &&
			analysis.Coverage.GraphEdges > 0
	case structural.IntentImpact:
		return analysis.Focus != nil && analysis.Focus.Found &&
			analysis.Focus.References+analysis.Focus.Callers+analysis.Focus.Callees+
				analysis.Focus.Tests > 0
	case structural.IntentFlow:
		return analysis.Focus != nil && analysis.Focus.Found &&
			(analysis.Focus.References+analysis.Focus.Callers+analysis.Focus.Callees) > 0
	case structural.IntentLocate:
		return analysis.Focus != nil && analysis.Focus.Found
	case structural.IntentIsolation:
		return analysis.Focus != nil && analysis.Focus.Found
	case structural.IntentDrift:
		// A comparison with no documentation read did not answer anything; a
		// report that read documents is sufficient even when it found drift.
		return analysis.Drift != nil && len(analysis.Drift.Documents) > 0
	default:
		return false
	}
}

func structuralRequest(req Request) (structural.Intent, string, bool) {
	switch req.Intent {
	case planner.IntentProject:
		return structural.IntentProject, "", true
	case planner.IntentArchitecture:
		return structural.IntentArchitecture, "", true
	case planner.IntentLocate:
		return structural.IntentLocate, req.Focus, true
	case planner.IntentFlow:
		return structural.IntentFlow, req.Focus, true
	case planner.IntentImpact:
		return structural.IntentImpact, req.Focus, true
	case planner.IntentDebug:
		return structural.IntentLocate, req.Focus, true
	case planner.IntentVerify:
		return structural.IntentImpact, req.Focus, true
	case planner.IntentDrift:
		return structural.IntentDrift, "", true
	default:
		return "", "", false
	}
}

func structuralCoverage(intent structural.Intent, analysis structural.Analysis) float64 {
	switch intent {
	case structural.IntentProject:
		return 0.85
	case structural.IntentArchitecture:
		if analysis.Coverage.GraphEdges > 0 {
			return 0.6
		}
		return 0.45
	case structural.IntentImpact, structural.IntentIsolation:
		return 0.5
	case structural.IntentDrift:
		if analysis.Drift != nil && len(analysis.Drift.Documents) > 0 {
			return 0.8
		}
		return 0.2
	default:
		if analysis.Focus != nil && analysis.Focus.Found {
			return 0.45
		}
		return 0.2
	}
}

// RetrievalProvider adapts the shared BM25F workspace.
type RetrievalProvider struct {
	Workspace *retrieval.Workspace
	Source    retrieval.Source
	Root      string
	Limit     int
}

// Name implements Provider.
func (p *RetrievalProvider) Name() planner.Provider { return planner.ProviderRetrieval }

// Available implements Provider.
func (p *RetrievalProvider) Available(context.Context) bool {
	return p != nil && p.Workspace != nil && p.Source != nil
}

// Observe implements Provider.
func (p *RetrievalProvider) Observe(ctx context.Context, req Request, _ planner.Step, _ *Meter) (Observation, error) {
	limit := p.Limit
	if limit <= 0 {
		limit = 8
	}
	result, stats, err := p.Workspace.Search(ctx, p.Source, retrieval.Query{Text: req.Question, Limit: limit})
	if err != nil {
		return Observation{}, fmt.Errorf("BM25 retrieval: %w", err)
	}
	observation := Observation{
		Outcome:    OutcomeSuccess,
		State:      evidence.Observed,
		Confidence: 0.5,
		Coverage:   0.35,
		Summary:    fmt.Sprintf("%d hits from %d documents (%s index)", len(result.Hits), result.Documents, stats.Cache),
	}
	if len(result.Hits) == 0 {
		observation.Outcome = OutcomeUnresolved
		observation.State = evidence.Unknown
		observation.Confidence = 0.2
		observation.Coverage = 0.1
		observation.Issues = append(observation.Issues,
			"no lexical match in the current index; this is not evidence that the concept is absent")
	}
	for _, hit := range result.Hits {
		observation.Records = append(observation.Records, evidence.Record{
			Kind: evidence.KindRetrieval, Provider: evidence.ProviderRetrieval,
			Source: evidence.SourceBM25, Subject: "file:" + hit.Path,
			Relation: "ranked_for", Object: capText(req.Question, 120),
			State: evidence.Observed, Confidence: clamp01(0.4 + hit.Score/20),
			Freshness:  evidence.FreshnessCurrent,
			Scope:      evidence.Scope{Workspace: providerWorkspaceRoot(p.Root, p.Source), Path: hit.Path},
			Refs:       []evidence.Ref{{Path: hit.Path}},
			SnapshotID: fmt.Sprintf("retrieval:%d", result.Documents),
			Note:       "bm25 " + strings.Join(hit.Matches, ","),
		})
		observation.Facts = append(observation.Facts, Fact{Provider: string(p.Name()), Subject: hit.Path,
			Detail: fmt.Sprintf("score %.3f; terms: %s", hit.Score, strings.Join(hit.Matches, ", "))})
	}
	return observation, nil
}
