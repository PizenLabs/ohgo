package contract

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ChangeClass names the kind of change diff a task is making, so proof
// obligations can be tailored to the actual change instead of one rigid
// one-size-fits-all structure.
//
// The class is derived from the request and the observed changed paths. It is
// never derived from a model id or provider: the same diff in the same
// repository always receives the same class.
type ChangeClass string

// Change classes.
const (
	// ChangeGeneral is the fallback for a diff whose class is not more
	// specific. It keeps the invariant proof obligations (verification after a
	// change and observation of the actual diff).
	ChangeGeneral ChangeClass = "general"
	// ChangeUIBrowser is a rendered UI change: markup, styles, client script,
	// or a request for rendered/behavioral/visual/interaction evidence.
	ChangeUIBrowser ChangeClass = "ui_browser"
	// ChangeAPIContract is a server/API/contract change: handlers, routes,
	// schemas, or protocol definitions.
	ChangeAPIContract ChangeClass = "api_contract"
	// ChangeCLIRaceBench is a CLI, test, race, or benchmark change: command
	// paths, shell scripts, tests, or a request naming race/bench evidence.
	ChangeCLIRaceBench ChangeClass = "cli_race_bench"
	// ChangePerformanceBaseline is a change whose proof is a timing or
	// resource baseline.
	ChangePerformanceBaseline ChangeClass = "performance_baseline"
)

// ProofKind names one standardized proof obligation a change class requires.
type ProofKind string

// Proof kinds.
const (
	// ProofReadAfterEdit requires the actual changed diff to be observed after
	// the last mutation: a post-mutation read of a changed path or a passing
	// verification that followed the change. It is scoped to the diff, never
	// to the whole workspace.
	ProofReadAfterEdit ProofKind = "read_after_edit"
	// ProofCheckAfterChange is the invariant successful check after a change.
	ProofCheckAfterChange ProofKind = "check_after_change"
	// ProofOracleIndependence requires a repair that follows a failing check
	// to implement the behavior generally instead of hardcoding the failing
	// check's input and expected literals in a conditional. A verifier-gamed
	// diff is not verification evidence.
	ProofOracleIndependence ProofKind = "oracle_independence"
	// ProofConsoleClean requires a UI/browser observation that captured
	// structured console errors to be free of them.
	ProofConsoleClean ProofKind = "console_clean"
	// ProofHTTPStatus requires an API/contract HTTP observation to have
	// returned a 2xx status.
	ProofHTTPStatus ProofKind = "http_status"
	// ProofExitStatus requires a CLI/race/bench command to have exited with
	// status 0.
	ProofExitStatus ProofKind = "exit_status"
	// ProofPerformanceBaseline requires a timing or resource baseline; no
	// current runtime capability measures it, so it is reported as a proof
	// limitation rather than fabricated.
	ProofPerformanceBaseline ProofKind = "performance_baseline"
)

// ProofStatus is one proof obligation's evaluated state.
type ProofStatus struct {
	Kind       ProofKind   `json:"kind"`
	Class      ChangeClass `json:"class,omitempty"`
	Scope      []string    `json:"scope,omitempty"`
	Satisfied  bool        `json:"satisfied"`
	Detail     string      `json:"detail,omitempty"`
	Limitation bool        `json:"limitation,omitempty"`
}

// ProofPlan is the diff-scoped proof ledger for one projection: the change
// classes the diff belongs to and the tailored obligations with their current
// status. It is audit and briefing data, never a completion claim.
type ProofPlan struct {
	Classes     []ChangeClass `json:"classes,omitempty"`
	Obligations []ProofStatus `json:"obligations,omitempty"`
}

// Missing returns the unsatisfied obligations that are not reported
// limitations.
func (p ProofPlan) Missing() []ProofStatus {
	var out []ProofStatus
	for _, obligation := range p.Obligations {
		if !obligation.Satisfied && !obligation.Limitation {
			out = append(out, obligation)
		}
	}
	return out
}

// Label renders the change classes and obligation states as one stable line.
func (p ProofPlan) Label() string {
	if len(p.Classes) == 0 && len(p.Obligations) == 0 {
		return ""
	}
	classes := make([]string, 0, len(p.Classes))
	for _, class := range p.Classes {
		classes = append(classes, string(class))
	}
	parts := make([]string, 0, 4)
	parts = append(parts, "class="+strings.Join(classes, ","))
	satisfied, missing, limited := 0, 0, 0
	for _, obligation := range p.Obligations {
		switch {
		case obligation.Limitation:
			limited++
		case obligation.Satisfied:
			satisfied++
		default:
			missing++
		}
	}
	parts = append(parts, fmt.Sprintf("proof=%d satisfied, %d missing, %d limited", satisfied, missing, limited))
	return strings.Join(parts, " · ")
}

// Path classes recognized from a filename or repository path.
var (
	uiExtensions = map[string]bool{
		".html": true, ".htm": true, ".css": true, ".scss": true, ".sass": true,
		".less": true, ".js": true, ".jsx": true, ".ts": true, ".tsx": true,
		".vue": true, ".svelte": true, ".astro": true,
	}
	apiPathSegments = []string{
		"/api/", "/routes/", "/route/", "/handlers/", "/handler/",
		"/server/", "/controllers/", "/controller/", "/schema/", "/schemas/",
	}
	apiExtensions = map[string]bool{
		".proto": true, ".graphql": true, ".gql": true,
	}
	cliPathSegments = []string{"/cmd/", "/cli/", "/bin/", "/scripts/"}
)

var (
	performanceWords = regexp.MustCompile(`(?i)\b(?:performance|latency|p5\d|p9\d|p99(?:\.9)?|benchmark|throughput|memory\s+(?:usage|footprint)|frame[\s-]+rate|fps|baseline)\b`)
	uiWords          = regexp.MustCompile(`(?i)\b(?:page|site|ui|interface|browser|render(?:ed|s)?|layout|animation|animated|button|menu|control|click|interact(?:ion)?|responsive|viewport|style|stylesheet|modal|panel|tab|toggle)\b`)
	apiWords         = regexp.MustCompile(`(?i)\b(?:api|endpoint|route|handler|schema|contract|request|response|server|backend|openapi|graphql|protobuf|status\s+code|http)\b`)
	cliWords         = regexp.MustCompile(`(?i)\b(?:cli|command|subcommand|flag|exit\s+status|exit\s+code|race|benchmark|bench|go\s+test|test\s+suite)\b`)
)

// ChangeClasses classifies a request and its actual diff.
//
// paths are the repository-relative changed files (the actual diff). When
// paths is empty the request is classified from the objective and the
// contract's verification requirements alone; once a change is observed the
// diff paths add or refine the class. The result is deterministic, bounded,
// and sorted in declaration order.
func ChangeClasses(objective string, paths []string, requirements []VerificationRequirement) []ChangeClass {
	seen := map[ChangeClass]bool{}
	add := func(class ChangeClass) { seen[class] = true }

	for _, requirement := range requirements {
		switch requirement.Observation {
		case ObserveBehavioral, ObserveVisual, ObserveInteraction, ObserveMotion, ObserveLoop, ObserveCoverage:
			add(ChangeUIBrowser)
		case ObservePerformance:
			add(ChangePerformanceBaseline)
		}
	}
	if performanceWords.MatchString(objective) {
		add(ChangePerformanceBaseline)
	}
	if uiWords.MatchString(objective) {
		add(ChangeUIBrowser)
	}
	if apiWords.MatchString(objective) {
		add(ChangeAPIContract)
	}
	if cliWords.MatchString(objective) {
		add(ChangeCLIRaceBench)
	}
	for _, raw := range paths {
		path := strings.ToLower(filepath.ToSlash(strings.TrimSpace(raw)))
		if path == "" {
			continue
		}
		ext := filepath.Ext(path)
		normalized := "/" + strings.TrimPrefix(path, "/")
		switch {
		case uiExtensions[ext]:
			add(ChangeUIBrowser)
		case apiExtensions[ext] || containsAnyPathSegment(normalized, apiPathSegments):
			add(ChangeAPIContract)
		case ext == ".sh" || containsAnyPathSegment(normalized, cliPathSegments) ||
			strings.HasSuffix(path, "_test.go") || strings.HasPrefix(filepath.Base(path), "test_"):
			add(ChangeCLIRaceBench)
		}
	}

	var classes []ChangeClass
	for _, class := range []ChangeClass{
		ChangeUIBrowser, ChangeAPIContract, ChangeCLIRaceBench, ChangePerformanceBaseline,
	} {
		if seen[class] {
			classes = append(classes, class)
		}
	}
	if performance := seen[ChangePerformanceBaseline]; performance && len(classes) > 1 {
		// Performance baseline is a proof property rather than a file class;
		// keep it last so a UI or API diff still names its own class first.
		sort.SliceStable(classes, func(i, j int) bool {
			return classes[i] != ChangePerformanceBaseline || classes[j] == ChangePerformanceBaseline
		})
	}
	if len(classes) == 0 {
		classes = []ChangeClass{ChangeGeneral}
	}
	return classes
}

func containsAnyPathSegment(path string, segments []string) bool {
	for _, segment := range segments {
		if strings.Contains(path, segment) {
			return true
		}
	}
	return false
}

// ProofObligations returns the tailored proof obligation kinds for a change
// class. The invariant obligations are always present for a verified mutation:
// the actual diff must be observed after the edit and, when the contract
// requires verification, a check must follow the change. Class-specific
// runtime proofs are appended so an observer can state exactly what the diff
// owes.
func ProofObligations(classes []ChangeClass, hasVerification bool) []ProofKind {
	var kinds []ProofKind
	seen := map[ProofKind]bool{}
	add := func(kind ProofKind) {
		if seen[kind] {
			return
		}
		seen[kind] = true
		kinds = append(kinds, kind)
	}
	add(ProofReadAfterEdit)
	if hasVerification {
		add(ProofCheckAfterChange)
		add(ProofOracleIndependence)
	}
	for _, class := range classes {
		switch class {
		case ChangeUIBrowser:
			add(ProofConsoleClean)
		case ChangeAPIContract:
			add(ProofHTTPStatus)
		case ChangeCLIRaceBench:
			add(ProofExitStatus)
		case ChangePerformanceBaseline:
			add(ProofPerformanceBaseline)
		}
	}
	return kinds
}

// PrimaryClass returns the first (most specific) change class of a plan, or
// ChangeGeneral when the plan is empty.
func (p ProofPlan) PrimaryClass() ChangeClass {
	if len(p.Classes) == 0 {
		return ChangeGeneral
	}
	return p.Classes[0]
}
