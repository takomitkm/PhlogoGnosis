package selection

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
	"github.com/takomitkm/PhlogoGnosis/scoring"
)

// Metric names used by the decision contract. Adapters map measurement matrix
// results onto these names; they are not host-specific.
const (
	MetricReachability   = "reachability"
	MetricLossRate       = "loss.rate"
	MetricLossBurstMax   = "loss.burst_max"
	MetricLossBurstMean  = "loss.burst_mean"
	MetricLossBurstCount = "loss.burst_count"
	MetricRTTp50         = "rtt.p50_ms"
	MetricRTTp95         = "rtt.p95_ms"
	MetricJitter         = "rtt.jitter_ms"
	MetricTTFBp95        = "ttfb.p95_ms"
	MetricThroughputDown = "throughput.download_bps"
	MetricThroughputUp   = "throughput.upload_bps"
	MetricUDPReachable   = "udp.reachable"
	MetricUDPLossRate    = "udp.loss_rate"
	MetricUDPBurstMax    = "udp.loss.burst_max"
	MetricUDPBurstMean   = "udp.loss.burst_mean"
	MetricUDPBurstCount  = "udp.loss.burst_count"
	MetricUDPRTT         = "udp.rtt_ms"
	MetricUDPRTTp50      = "udp.rtt.p50_ms"
	MetricUDPRTTp95      = "udp.rtt.p95_ms"
	MetricUDPJitter      = "udp.rtt.jitter_ms"
)

// PathCandidate is one path plus its observed metric series. LongTerm is the
// optional long-term profile; it is used for explanation only and is never a real-time
// ranking key.
type PathCandidate struct {
	Path     domain.PathInstance
	Series   map[string][]domain.Observation
	LongTerm *scoring.ScoreResult
}

// NewPathCandidate creates an empty candidate for a path.
func NewPathCandidate(path domain.PathInstance) PathCandidate {
	return PathCandidate{Path: path, Series: map[string][]domain.Observation{}}
}

// AddObservation appends one observation to its metric series.
func (c *PathCandidate) AddObservation(o domain.Observation) {
	if c.Series == nil {
		c.Series = map[string][]domain.Observation{}
	}
	c.Series[o.Metric] = append(c.Series[o.Metric], o)
}

// Latest returns the newest observation for a metric.
func (c PathCandidate) Latest(metric string) (domain.Observation, bool) {
	series := c.Series[metric]
	if len(series) == 0 {
		return domain.Observation{}, false
	}
	newest := series[0]
	for _, o := range series[1:] {
		if o.Timestamp.After(newest.Timestamp) {
			newest = o
		}
	}
	return newest, true
}

// RankValue is one computed rank metric with its aggregation.
type RankValue struct {
	Metric      string
	Aggregation Aggregation
	Direction   Direction
	Value       float64
	State       domain.MetricState
	At          time.Time
	Present     bool
}

// RankedPath is one recommended candidate.
type RankedPath struct {
	Path       domain.PathInstance
	RankKey    []RankValue
	Metrics    map[string]RankValue
	Weight     float64
	Confidence float64
	Reasons    []string
	LongTerm   *scoring.ScoreResult
}

// ExcludedPath records why a candidate did not enter the ranking.
//
// Reasons is an explanation list, not a complete enumeration contract: for
// Pareto exclusions it contains one verified dominator witness
// ("dominated by path <id> on the configured Pareto metrics"); for hard
// constraint exclusions it contains the failing constraint reasons. Callers
// should treat the list as non-empty explanations, not as the full set of
// dominators.
type ExcludedPath struct {
	PathID      domain.PathID
	DisplayName string
	Reasons     []string
}

// Recommendation is the explainable decision output.
type Recommendation struct {
	TargetID           string
	Workload           domain.Workload
	PolicyID           string
	Generation         uint64
	Selected           *RankedPath
	Ranked             []RankedPath
	Exploration        []RankedPath
	Excluded           []ExcludedPath
	MissingMetrics     []string
	Confidence         float64
	DataFreshness      time.Duration
	Switched           bool
	Provisional        bool
	Previous           domain.PathID
	Reason             string
	DecisionValidUntil time.Time
	ReevaluateWhen     []string
	GeneratedAt        time.Time
}

// DecisionConfig is engine-wide decision timing and hysteresis.
type DecisionConfig struct {
	MinConfidence     float64
	SwitchMargin      float64 // relative improvement required to switch
	MinDwell          time.Duration
	Cooldown          time.Duration
	Confirmations     int
	FailureThreshold  int
	RecoveryThreshold int
	ExplorationLimit  int
	MaxAge            time.Duration
	TopN              int
	DecisionTTL       time.Duration
	Now               func() time.Time
	// Pareto optionally pre-filters dominated candidates before lexicographic
	// ranking. Nil or Enabled=false leaves the original pipeline untouched.
	Pareto *ParetoConfig
}

// DefaultDecisionConfig returns conservative defaults: relative hysteresis,
// minimum dwell, failure decay and a stricter recovery threshold.
func DefaultDecisionConfig() DecisionConfig {
	return DecisionConfig{
		MinConfidence: 0.3, SwitchMargin: 0.15, MinDwell: 30 * time.Second,
		Cooldown: 30 * time.Second, Confirmations: 2, FailureThreshold: 3,
		RecoveryThreshold: 2, ExplorationLimit: 1, MaxAge: 3 * time.Minute,
		TopN: 3, DecisionTTL: 60 * time.Second,
	}
}

// Validate checks the numeric decision thresholds. Both fields are fractions
// with the same range contract every other config surface in this repository
// already documents (config.DecisionConfig.Validate, the mihomo/xray adapter
// configs, WorkloadPolicy.Validate for the policy-level fallback source):
// finite and within [0,1]. Zero is valid and keeps its existing meaning (no
// confidence gate / any positive gain passes the margin check). Negative or
// above-one finite values were never a supported configuration and now fail
// closed instead of silently distorting the comparisons.
func (c DecisionConfig) Validate() error {
	if !isFiniteMetric(c.MinConfidence) || c.MinConfidence < 0 || c.MinConfidence > 1 {
		return fmt.Errorf("selection: decision config: min confidence %v must be finite and within [0,1]", c.MinConfidence)
	}
	if !isFiniteMetric(c.SwitchMargin) || c.SwitchMargin < 0 || c.SwitchMargin > 1 {
		return fmt.Errorf("selection: decision config: switch margin %v must be finite and within [0,1]", c.SwitchMargin)
	}
	return nil
}

type pathRuntime struct {
	failures      int
	successes     int
	degraded      bool
	lastOutcomeAt time.Time
}

type targetRuntime struct {
	current      domain.PathID
	pending      domain.PathID
	pendingWins  int
	lastSwitch   time.Time
	lastDecision time.Time
}

// DecisionEngine runs the five-stage pipeline: hard constraints, confidence,
// workload lexicographic ranking, hysteresis, and Top-N + weights + reasons.
// The legacy Selector remains available for node-based callers.
type DecisionEngine struct {
	policies *PolicyRegistry
	cfg      DecisionConfig
	pareto   paretoSpec
	initErr  error
	mu       sync.Mutex
	paths    map[domain.PathID]*pathRuntime
	targets  map[string]*targetRuntime
}

// NewDecisionEngine preserves the original public constructor signature for
// source compatibility. Invalid configuration (DecisionConfig thresholds or
// the Pareto layer) is retained as an initialization error reported by Decide:
// an invalid enabled Pareto layer is never silently treated as disabled, and
// non-finite or out-of-range MinConfidence/SwitchMargin never reach the
// comparisons. New code should prefer NewDecisionEngineChecked, which returns
// the error immediately after construction.
func NewDecisionEngine(policies *PolicyRegistry, cfg DecisionConfig) *DecisionEngine {
	eng, _ := newDecisionEngine(policies, cfg)
	return eng
}

// NewDecisionEngineChecked creates an engine and reports an invalid
// configuration (DecisionConfig thresholds or Pareto layer) directly. Both
// constructors share identical initialization logic and error semantics.
func NewDecisionEngineChecked(policies *PolicyRegistry, cfg DecisionConfig) (*DecisionEngine, error) {
	eng, err := newDecisionEngine(policies, cfg)
	if err != nil {
		return nil, err
	}
	return eng, nil
}

func newDecisionEngine(policies *PolicyRegistry, cfg DecisionConfig) (*DecisionEngine, error) {
	if policies == nil {
		policies = NewPolicyRegistry()
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	if cfg.Confirmations < 1 {
		cfg.Confirmations = 1
	}
	if cfg.FailureThreshold < 1 {
		cfg.FailureThreshold = 1
	}
	if cfg.RecoveryThreshold < 1 {
		cfg.RecoveryThreshold = 1
	}
	if cfg.TopN < 1 {
		cfg.TopN = 1
	}
	if err := cfg.Validate(); err != nil {
		initErr := fmt.Errorf("selection: invalid decision configuration: %w", err)
		return &DecisionEngine{policies: policies, cfg: cfg, initErr: initErr, paths: map[domain.PathID]*pathRuntime{}, targets: map[string]*targetRuntime{}}, initErr
	}
	pareto, err := preparePareto(cfg.Pareto)
	if err != nil {
		err = fmt.Errorf("selection: invalid pareto configuration: %w", err)
	}
	if cfg.Pareto != nil {
		cfg.Pareto = cfg.Pareto.clone()
	}
	return &DecisionEngine{policies: policies, cfg: cfg, pareto: pareto, initErr: err, paths: map[domain.PathID]*pathRuntime{}, targets: map[string]*targetRuntime{}}, err
}

// Current returns the current path for a target.
func (e *DecisionEngine) Current(targetID string) domain.PathID {
	e.mu.Lock()
	defer e.mu.Unlock()
	if st := e.targets[targetID]; st != nil {
		return st.current
	}
	return ""
}

type evaluated struct {
	cand           PathCandidate
	rank           []RankValue
	metrics        map[string]RankValue
	invalidMetrics map[string]invalidEvidenceKind // fresh samples existed but none was usable (value/confidence reason)
	confidence     float64
	freshness      time.Duration
	reasons        []string
}

type paretoFilterFunc func([]evaluated, paretoSpec) ([]evaluated, []ExcludedPath)

// Decide evaluates candidates and returns an explainable recommendation. The
// current path is kept unless a candidate is better by the relative margin, the
// dwell/cooldown has elapsed and confirmations agree.
func (e *DecisionEngine) Decide(targetID string, workload domain.Workload, generation uint64, candidates []PathCandidate) (Recommendation, error) {
	return e.decideWithPareto(targetID, workload, generation, candidates, paretoFilter)
}

// decideWithPareto is the shared decision pipeline. Production Decide supplies
// the incremental skyline; benchmark baselines supply the frozen pairwise
// Oracle so that both sides execute identical aggregation, confidence, sort,
// hysteresis and output logic and differ only in the Pareto algorithm.
func (e *DecisionEngine) decideWithPareto(targetID string, workload domain.Workload, generation uint64, candidates []PathCandidate, filter paretoFilterFunc) (Recommendation, error) {
	if e.initErr != nil {
		return Recommendation{}, e.initErr
	}
	if strings.TrimSpace(targetID) == "" {
		return Recommendation{}, fmt.Errorf("selection: target id is required")
	}
	if generation == 0 {
		return Recommendation{}, fmt.Errorf("selection: generation is required")
	}
	// peek (not Get) keeps the hot path free of the defensive deep copy: the
	// decision pipeline only reads the policy and never mutates its slices.
	policy, ok := e.policies.peek(workload)
	if !ok {
		return Recommendation{}, fmt.Errorf("selection: no policy for workload %q", workload)
	}
	now := e.cfg.Now()
	maxAge := e.cfg.MaxAge
	if policy.MaxAge > 0 && (maxAge <= 0 || policy.MaxAge < maxAge) {
		maxAge = policy.MaxAge
	}
	minConfidence := policy.MinConfidence
	if minConfidence <= 0 {
		minConfidence = e.cfg.MinConfidence
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	rec := Recommendation{
		TargetID: targetID, Workload: workload, PolicyID: policy.ID, Generation: generation,
		GeneratedAt: now,
	}
	if st := e.targets[targetID]; st != nil {
		rec.Previous = st.current
	}
	var eligible []evaluated
	var exploration []evaluated
	var excluded []ExcludedPath
	missingSet := map[string]bool{}
	for _, cand := range candidates {
		ev := e.evaluate(cand, policy, generation, now, maxAge)
		if len(ev.reasons) > 0 {
			excluded = append(excluded, ExcludedPath{PathID: cand.Path.ID, DisplayName: cand.Path.DisplayName, Reasons: ev.reasons})
			for _, reason := range ev.reasons {
				if strings.HasPrefix(reason, "missing metric ") {
					missingSet[strings.TrimPrefix(reason, "missing metric ")] = true
				}
			}
			continue
		}
		for _, key := range policy.RankKeys {
			if rv := ev.metrics[key.Metric]; !rv.Present && ev.invalidMetrics[key.Metric] == evidenceValid {
				missingSet[key.Metric] = true
			}
		}
		if ev.confidence < minConfidence {
			ev.reasons = append(ev.reasons, fmt.Sprintf("exploration: confidence %.2f below %.2f", ev.confidence, minConfidence))
			exploration = append(exploration, ev)
			continue
		}
		eligible = append(eligible, ev)
	}
	// Pareto runs on eligible candidates before lexicographic sorting so only
	// survivors are sorted. Pareto does not participate in confidence.
	if len(e.pareto.metrics) > 0 && len(eligible) > 1 {
		kept, dominated := filter(eligible, e.pareto)
		eligible = kept
		excluded = append(excluded, dominated...)
	}
	sortEvaluated(eligible, policy.RankKeys)
	sortEvaluated(exploration, policy.RankKeys)
	sort.Slice(excluded, func(i, j int) bool { return excluded[i].PathID < excluded[j].PathID })
	for m := range missingSet {
		rec.MissingMetrics = append(rec.MissingMetrics, m)
	}
	sort.Strings(rec.MissingMetrics)
	rec.Excluded = excluded

	st := e.targets[targetID]
	if st == nil {
		st = &targetRuntime{}
		e.targets[targetID] = st
	}
	st.lastDecision = now

	// Nothing eligible this round. A pending switch is meaningless while no
	// candidate is eligible, so reset it: confirmations must not silently keep
	// accumulating across an eligible-less gap.
	if len(eligible) == 0 {
		st.pending, st.pendingWins = "", 0
		rec.DecisionValidUntil = now.Add(decisionTTL(policy, e.cfg))

		// Build the exploration output once. The existing cold-start output limit
		// rule (topN) is kept untouched; a retained current outside that window
		// is reconstructed with its actual confidence and Weight = 0.
		var explorationPaths []RankedPath
		if len(exploration) > 0 {
			explorationPaths = rankedPaths(exploration, policy, e.topN())
		}

		// The current path may be kept only if it is still a live exploration
		// candidate this round — it passed the hard constraints but fell below
		// the confidence gate. A current path that was excluded (invalid,
		// expired, stale generation, hard-constraint violation, degraded) or is
		// simply absent from this round must be dropped, never returned:
		// adapters apply any non-nil Selected, so returning it while it also
		// appears in Excluded would push a proven-bad path onto the host.
		// rec.Previous already holds that dropped current from above.
		if st.current != "" {
			if retained := currentRanked(exploration, explorationPaths, st.current); retained != nil {
				rec.Exploration = explorationPaths
				rec.Selected = retained
				rec.Provisional = true
				rec.Confidence = retained.Confidence
				retained.Reasons = append(retained.Reasons,
					"retained provisionally: current path passed the hard constraints but fell below the confidence gate")
				rec.Reason = "no eligible candidate; current path retained provisionally"
				rec.ReevaluateWhen = []string{"current path rises above the confidence threshold", "new measurement arrives", "config generation changes"}
				return rec, nil
			}
		}

		// The current path (if any) is excluded or absent this round, so it is no
		// longer the applied path. Drop it; it is never returned as Selected.
		droppedCurrent := st.current != ""
		st.current = ""

		// A surviving exploration path becomes a fresh provisional pick — exactly
		// the cold-start rule. When a current was just dropped, choosing a
		// different applied path is a real change, so report it as a provisional
		// switch and keep Previous pointing at the abandoned path.
		if len(exploration) > 0 {
			top := exploration[0]
			rec.Exploration = explorationPaths
			rec.Selected = &rec.Exploration[0]
			rec.Selected.Reasons = append(rec.Selected.Reasons, "provisional exploration choice, not a verified healthy path")
			rec.Provisional = true
			rec.Confidence = top.confidence
			st.current = top.cand.Path.ID
			st.lastSwitch = now
			if droppedCurrent {
				// rec.Previous already holds the dropped current (set at the top
				// of Decide from the stored state).
				rec.Switched = true
				rec.Reason = "no eligible candidate; provisional selection after dropping an unavailable current path"
			} else {
				rec.Reason = "cold start: no verified candidate; provisional exploration selection"
			}
			rec.ReevaluateWhen = []string{"confidence rises above threshold", "new measurement arrives"}
			return rec, nil
		}

		// Nothing eligible and nothing retainable: report the failure without
		// fabricating a selection or a switch.
		rec.Reason = "no eligible candidate and no current path retained"
		rec.ReevaluateWhen = []string{"new measurement arrives", "path validation recovers", "config generation changes"}
		return rec, nil
	}

	rec.Ranked = rankedPaths(eligible, policy, e.topN())
	rec.Exploration = rankedPaths(exploration, policy, e.cfg.ExplorationLimit)
	rec.DecisionValidUntil = now.Add(decisionTTL(policy, e.cfg))
	best := rec.Ranked[0]
	rec.DataFreshness = newestFreshnessEligible(eligible, now)
	rec.ReevaluateWhen = []string{"new measurement arrives", "decision expires", "config generation changes", "current path fails"}

	current := currentRanked(eligible, rec.Ranked, st.current)
	switch {
	case st.current == "":
		rec.Selected = &rec.Ranked[0]
		rec.Selected.Reasons = append(rec.Selected.Reasons, "initial selection")
		st.current = best.Path.ID
		st.lastSwitch = now
		rec.Reason = "initial selection: best eligible candidate"
	case current == nil:
		rec.Selected = &rec.Ranked[0]
		rec.Selected.Reasons = append(rec.Selected.Reasons, "failover: previous path is no longer eligible")
		rec.Previous = st.current
		st.current = best.Path.ID
		st.lastSwitch = now
		st.pending, st.pendingWins = "", 0
		rec.Switched = true
		rec.Reason = "failover: current path became ineligible"
	case best.Path.ID == current.Path.ID:
		rec.Selected = current
		st.pending, st.pendingWins = "", 0
		rec.Reason = "current path remains best"
	default:
		gain, comparable := relativeGainLexicographic(best, *current, policy.RankKeys)
		if !comparable {
			rec.Selected = current
			st.pending, st.pendingWins = "", 0
			rec.Reason = "no comparable rank keys; current path retained"
			break
		}
		switch {
		case gain < e.cfg.SwitchMargin:
			rec.Selected = current
			st.pending, st.pendingWins = "", 0
			rec.Reason = fmt.Sprintf("switch margin not met: best improves the current path by %.1f%% (< %.1f%%)", gain*100, e.cfg.SwitchMargin*100)
		case now.Sub(st.lastSwitch) < e.cfg.MinDwell:
			rec.Selected = current
			rec.Reason = "minimum dwell time not elapsed; current path retained"
			rec.ReevaluateWhen = append(rec.ReevaluateWhen, "dwell time elapses")
		case now.Sub(st.lastSwitch) < e.cfg.Cooldown:
			rec.Selected = current
			rec.Reason = "cooldown active after a recent switch; current path retained"
			rec.ReevaluateWhen = append(rec.ReevaluateWhen, "cooldown elapses")
		default:
			if st.pending != best.Path.ID {
				st.pending = best.Path.ID
				st.pendingWins = 1
			} else {
				st.pendingWins++
			}
			if st.pendingWins < e.cfg.Confirmations {
				rec.Selected = current
				rec.Reason = fmt.Sprintf("candidate confirmation pending (%d/%d)", st.pendingWins, e.cfg.Confirmations)
				rec.ReevaluateWhen = append(rec.ReevaluateWhen, "confirmation quorum reached")
				break
			}
			rec.Selected = &rec.Ranked[0]
			rec.Selected.Reasons = append(rec.Selected.Reasons, fmt.Sprintf("switch: %.1f%% better than the current path and confirmed %d times", gain*100, st.pendingWins))
			rec.Previous = st.current
			st.current = best.Path.ID
			st.lastSwitch = now
			st.pending, st.pendingWins = "", 0
			rec.Switched = true
			rec.Reason = fmt.Sprintf("switched after %.1f%% relative gain and %d confirmations", gain*100, e.cfg.Confirmations)
		}
	}
	rec.Selected.Reasons = append(rec.Selected.Reasons, fmt.Sprintf("policy %s", policy.ID))
	// The recommendation confidence describes the path actually being selected,
	// not the top-ranked candidate: when hysteresis retains the current path the
	// caller is being told to trust that path, so its own confidence is the
	// honest number. (Every branch above assigns Selected, so this is non-nil.)
	rec.Confidence = rec.Selected.Confidence
	return rec, nil
}

func (e *DecisionEngine) topN() int {
	if e.cfg.TopN > 0 {
		return e.cfg.TopN
	}
	return 3
}

func decisionTTL(p WorkloadPolicy, cfg DecisionConfig) time.Duration {
	if p.DecisionTTL > 0 {
		return p.DecisionTTL
	}
	if cfg.DecisionTTL > 0 {
		return cfg.DecisionTTL
	}
	return time.Minute
}

// evaluate applies validation, generation, runtime health and hard constraints.
func (e *DecisionEngine) evaluate(cand PathCandidate, policy WorkloadPolicy, generation uint64, now time.Time, maxAge time.Duration) evaluated {
	ev := evaluated{cand: cand, metrics: map[string]RankValue{}, confidence: 1}
	if len(e.pareto.metrics) > 0 {
		ev.metrics = make(map[string]RankValue, len(policy.Constraints)+len(policy.RankKeys)+1+len(e.pareto.metrics))
	}
	if err := cand.Path.Validate(); err != nil {
		addReason(&ev.reasons, "invalid path: "+err.Error())
		return ev
	}
	if cand.Path.Generation != generation {
		addReason(&ev.reasons, fmt.Sprintf("stale generation: path %d != target %d", cand.Path.Generation, generation))
	}
	if cand.Path.Validation == domain.ValidationInvalid || cand.Path.Validation == domain.ValidationExpired {
		addReason(&ev.reasons, fmt.Sprintf("path validation %s (%s)", cand.Path.Validation, cand.Path.InvalidationReason))
	}
	// Runtime health is keyed by path ID, so a stale generation or an
	// invalid/expired path must never update it: an old incarnation of the same
	// ID could otherwise inject failures or premature recovery successes.
	rt := e.pathRuntime(cand.Path.ID)
	if cand.Path.Generation == generation &&
		cand.Path.Validation != domain.ValidationInvalid && cand.Path.Validation != domain.ValidationExpired {
		if failed, known, at := outcome(cand, now, maxAge); known && at.After(rt.lastOutcomeAt) {
			rt.lastOutcomeAt = at
			if failed {
				rt.failures++
				rt.successes = 0
				if rt.failures >= e.cfg.FailureThreshold {
					rt.degraded = true
				}
			} else if rt.degraded {
				rt.successes++
				if rt.successes >= e.cfg.RecoveryThreshold {
					rt.degraded = false
					rt.failures = 0
					rt.successes = 0
				}
			} else if rt.failures > 0 {
				rt.failures--
			}
		}
	}
	if rt.degraded {
		addReason(&ev.reasons, fmt.Sprintf("path degraded: %d failures and %d/%d recovery successes", rt.failures, rt.successes, e.cfg.RecoveryThreshold))
	}
	// Metrics required by constraints and ranking.
	metrics := map[string]bool{}
	for _, c := range policy.Constraints {
		if c.Metric != "" {
			metrics[c.Metric] = true
		}
	}
	for _, k := range policy.RankKeys {
		metrics[k.Metric] = true
	}
	if policy.WeightMetric != "" {
		metrics[policy.WeightMetric] = true
	}
	for metric := range metrics {
		agg := aggregationFor(metric, policy)
		rv, invalid := aggregateMetricEvidence(cand, metric, agg, now, maxAge)
		ev.metrics[metric] = rv
		if invalid != evidenceValid && !rv.Present {
			if ev.invalidMetrics == nil {
				ev.invalidMetrics = map[string]invalidEvidenceKind{}
			}
			ev.invalidMetrics[metric] = invalid
		}
		if c, ok := metricConfidence(cand, metric, now, maxAge); ok && c < ev.confidence {
			ev.confidence = c
		}
	}
	// Pareto-only metrics are aggregated for dominance checks only. They must
	// not affect hard constraints, confidence, ranking, or missing-metric
	// reporting, so their confidence is deliberately not folded in.
	for _, pm := range e.pareto.metrics {
		if metrics[pm.Metric] {
			continue
		}
		metrics[pm.Metric] = true
		agg := aggregationFor(pm.Metric, policy)
		ev.metrics[pm.Metric] = aggregateMetric(cand, pm.Metric, agg, now, maxAge)
	}
	for _, c := range policy.Constraints {
		rv, ok := ev.metrics[c.Metric]
		usable := ok && rv.Present && isFiniteMetric(rv.Value)
		switch c.Kind {
		case ConstraintPresent:
			if !usable {
				addReason(&ev.reasons, ev.unusableReason(c.Metric))
			}
		case ConstraintMin:
			if !usable {
				addReason(&ev.reasons, ev.unusableReason(c.Metric))
			} else if rv.Value < c.Value {
				addReason(&ev.reasons, fmt.Sprintf("metric %s = %.3f below minimum %.3f", c.Metric, rv.Value, c.Value))
			}
		case ConstraintMax:
			if !usable {
				addReason(&ev.reasons, ev.unusableReason(c.Metric))
			} else if rv.Value > c.Value {
				addReason(&ev.reasons, fmt.Sprintf("metric %s = %.3f above maximum %.3f", c.Metric, rv.Value, c.Value))
			}
		case ConstraintTransport:
			if !containsFold(c.Values, cand.Path.Transport.Kind) {
				addReason(&ev.reasons, fmt.Sprintf("transport %s not allowed", cand.Path.Transport.Kind))
			}
		}
	}
	// RankKey is positional: each key carries its own aggregation and direction.
	// ev.metrics keeps the first aggregation for constraints, weights and Pareto,
	// so only a later key that names the same metric with a different aggregation
	// needs a fresh aggregation.
	presentKeys := 0
	for _, k := range policy.RankKeys {
		rv := ev.metrics[k.Metric]
		if rv.Aggregation != k.Aggregation {
			rv = aggregateMetric(cand, k.Metric, k.Aggregation, now, maxAge)
		}
		rv.Direction = k.Direction
		ev.rank = append(ev.rank, rv)
		if rv.Present {
			presentKeys++
		}
	}
	if presentKeys == 0 {
		// No ranking data at all: this is cold start, not a healthy candidate.
		ev.confidence = 0
	}
	return ev
}

// unusableReason distinguishes missing data, invalid non-finite values and illegal
// confidence for constraint failure messages, so an illegal-confidence sample is
// never mislabelled as missing data or as a non-finite value. When both invalid
// kinds are present, the value reason leads. It is only called on failure paths so
// the normal finite path does not allocate reason strings.
func (ev *evaluated) unusableReason(metric string) string {
	switch k := ev.invalidMetrics[metric]; {
	case k&evidenceNonFiniteValue != 0:
		return "invalid non-finite metric: " + metric
	case k&evidenceIllegalConfidence != 0:
		return "invalid confidence for metric: " + metric
	default:
		return "missing metric " + metric
	}
}

func addReason(reasons *[]string, reason string) {
	for _, existing := range *reasons {
		if existing == reason {
			return
		}
	}
	*reasons = append(*reasons, reason)
}

func (e *DecisionEngine) pathRuntime(id domain.PathID) *pathRuntime {
	rt := e.paths[id]
	if rt == nil {
		rt = &pathRuntime{}
		e.paths[id] = rt
	}
	return rt
}

// aggregationFor returns the aggregation for a metric. An explicit rank key
// wins; otherwise loss/jitter/throughput metrics default to mean and other
// metrics to p50. RankKey positions may override this for their own value, but
// constraints, weights and Pareto-only metrics use this first-aggregation rule.
func aggregationFor(metric string, policy WorkloadPolicy) Aggregation {
	for _, k := range policy.RankKeys {
		if k.Metric == metric {
			return k.Aggregation
		}
	}
	if metric == MetricLossRate || metric == MetricUDPLossRate || metric == MetricJitter || strings.HasPrefix(metric, "throughput.") {
		return AggMean
	}
	return AggP50
}

// isLegalConfidence reports whether an observation confidence is legal evidence:
// finite and within [0,1]. A bare range check is not enough — NaN makes both
// comparisons false and would silently pass. This is the single criterion used by
// aggregation, confidence folding, latest-sample selection and health outcomes, so
// a value sample that fails it cannot act as numeric decision evidence in one
// place while being skipped in another.
func isLegalConfidence(conf float64) bool {
	return isFiniteMetric(conf) && conf >= 0 && conf <= 1
}

// invalidEvidenceKind classifies why fresh value-carrying samples of a metric were
// not usable as decision numeric evidence. The kinds are reported separately so an
// illegal-confidence sample is never mislabelled as missing data or as a non-finite
// value.
type invalidEvidenceKind uint8

const (
	evidenceValid             invalidEvidenceKind = 0
	evidenceNonFiniteValue    invalidEvidenceKind = 1 << 0
	evidenceIllegalConfidence invalidEvidenceKind = 1 << 1
)

// aggregateMetric summarizes a fresh metric series. Missing data is Unknown, not
// zero; a measured zero stays a measured value.
func aggregateMetric(cand PathCandidate, metric string, agg Aggregation, now time.Time, maxAge time.Duration) RankValue {
	rv, _ := aggregateMetricEvidence(cand, metric, agg, now, maxAge)
	return rv
}

// aggregateMetricDetail is aggregateMetric plus an invalid-sample flag. Only
// fresh, finite samples with legal confidence participate in aggregation
// (including AggLatest); a fresh sample carrying NaN/+Inf/-Inf is ignored and
// never becomes a present value or a zero. When at least one fresh value sample
// existed but no usable aggregate could be produced, the returned RankValue
// stays Present=false and invalid is true so callers can distinguish invalid
// data from missing data.
func aggregateMetricDetail(cand PathCandidate, metric string, agg Aggregation, now time.Time, maxAge time.Duration) (RankValue, bool) {
	rv, kind := aggregateMetricEvidence(cand, metric, agg, now, maxAge)
	return rv, kind != evidenceValid
}

func aggregateMetricEvidence(cand PathCandidate, metric string, agg Aggregation, now time.Time, maxAge time.Duration) (RankValue, invalidEvidenceKind) {
	rv := RankValue{Metric: metric, Aggregation: agg, State: domain.MetricUnknown}
	if cand.Series == nil {
		return rv, evidenceValid
	}
	series := cand.Series[metric]
	values := make([]float64, 0, len(series))
	var newest time.Time
	var latestValue float64
	hasLatest := false
	var nonValueState domain.MetricState
	var nonValueAt time.Time
	var invalid invalidEvidenceKind
	for _, o := range series {
		if !o.IsFresh(now, maxAge) {
			continue
		}
		if o.State.HasValue() && o.Value != nil {
			v := *o.Value
			if !isFiniteMetric(v) {
				invalid |= evidenceNonFiniteValue
				continue
			}
			if !isLegalConfidence(o.Confidence) {
				invalid |= evidenceIllegalConfidence
				continue
			}
			values = append(values, v)
			if !hasLatest || o.Timestamp.After(newest) {
				newest = o.Timestamp
				latestValue = v
				hasLatest = true
			}
		} else if o.Timestamp.After(nonValueAt) {
			nonValueAt = o.Timestamp
			nonValueState = o.State
		}
	}
	if len(values) == 0 {
		rv.State = nonValueState
		if rv.State == "" {
			rv.State = domain.MetricUnknown
		}
		return rv, invalid
	}
	var value float64
	if agg == AggLatest {
		value = latestValue
	} else {
		value = aggregateValues(values, series, agg)
	}
	if !isFiniteMetric(value) {
		// Finite inputs can still overflow during aggregation (for example Mean
		// of two MaxFloat64 values). Treat the result as unusable, never present.
		return rv, invalid | evidenceNonFiniteValue
	}
	rv.Present = true
	rv.State = domain.MetricMeasured
	rv.At = newest
	rv.Value = value
	return rv, invalid
}

func aggregateValues(values []float64, series []domain.Observation, agg Aggregation) float64 {
	switch agg {
	case AggLatest:
		newest := series[0]
		has := false
		for _, o := range series {
			if o.State.HasValue() && o.Value != nil && (!has || o.Timestamp.After(newest.Timestamp)) {
				newest = o
				has = true
			}
		}
		if has && newest.Value != nil {
			return *newest.Value
		}
		return 0
	case AggMean:
		return scoring.Mean(values)
	case AggMedian:
		return scoring.Median(values)
	case AggP50:
		return scoring.Percentile(values, 0.50)
	case AggP95:
		return scoring.Percentile(values, 0.95)
	case AggP99:
		return scoring.Percentile(values, 0.99)
	case AggMax:
		return scoring.Percentile(values, 1)
	case AggMin:
		return scoring.Percentile(values, 0)
	}
	return scoring.Mean(values)
}

func metricConfidence(cand PathCandidate, metric string, now time.Time, maxAge time.Duration) (float64, bool) {
	minConfidence := 1.0
	found := false
	for _, o := range cand.Series[metric] {
		if !o.IsFresh(now, maxAge) || !o.State.HasValue() || o.Value == nil || !isFiniteMetric(*o.Value) {
			continue
		}
		if !isLegalConfidence(o.Confidence) {
			continue
		}
		if !found || o.Confidence < minConfidence {
			minConfidence = o.Confidence
		}
		found = true
	}
	return minConfidence, found
}

// healthObservation returns the newest fresh observation for one metric series
// that is usable as health evidence: either an explicit failed attempt
// (MetricFailed) or a numeric sample whose value is finite and whose confidence
// is legal. Stale samples, non-finite values and numeric samples with illegal
// confidence are ignored; earlier fresh usable samples remain candidates. At the
// same timestamp within the series a failure (numeric failure by series key or
// MetricFailed) wins over a success, so series order cannot decide health.
func healthObservation(cand PathCandidate, metric string, now time.Time, maxAge time.Duration) (domain.Observation, bool) {
	var newest domain.Observation
	found := false
	for _, o := range cand.Series[metric] {
		if !o.IsFresh(now, maxAge) {
			continue
		}
		if o.State != domain.MetricFailed &&
			(!o.State.HasValue() || o.Value == nil || !isFiniteMetric(*o.Value) || !isLegalConfidence(o.Confidence)) {
			continue
		}
		if !found || o.Timestamp.After(newest.Timestamp) ||
			(o.Timestamp.Equal(newest.Timestamp) && healthFailure(metric, o) && !healthFailure(metric, newest)) {
			newest = o
			found = true
		}
	}
	return newest, found
}

// healthFailure reports whether a health observation represents a failure,
// classified by the series key metric. Primary metrics are measured numerically:
// reachability <= 0 or loss >= 1. For other metrics only an explicit
// MetricFailed state is a failure, so a measured latency or throughput value
// never suppresses recovery. MetricFailed carries no numeric value and remains
// an explicit failure regardless of confidence legality.
func healthFailure(metric string, o domain.Observation) bool {
	if o.State == domain.MetricFailed {
		return true
	}
	if !o.State.HasValue() || o.Value == nil {
		return false
	}
	switch metric {
	case MetricReachability:
		return *o.Value <= 0
	case MetricLossRate:
		return *o.Value >= 1
	default:
		return false
	}
}

// outcome returns the latest valid health evidence for a candidate. Primary
// reachability and loss evidence win over fallback metrics; when both primary
// metrics are present at the same timestamp, reachability takes precedence. The
// primary scan already resolved same-timestamp ties inside each primary series
// toward failure (numeric failure or MetricFailed). Fallback metrics are
// consulted only when neither primary metric has usable evidence, and at the
// same timestamp a failure wins over a success regardless of map iteration
// order. Non-finite values and numeric samples with illegal confidence are
// ignored uniformly for primary and fallback metrics, and each timestamp is
// counted at most once by the caller (rt.lastOutcomeAt).
func outcome(cand PathCandidate, now time.Time, maxAge time.Duration) (failed bool, known bool, at time.Time) {
	// Primary health evidence: reachability and loss are evaluated across the
	// whole window so a newer loss failure cannot be masked by an older
	// reachability success; same-timestamp ties across metrics prefer
	// reachability.
	reach, okReach := healthObservation(cand, MetricReachability, now, maxAge)
	loss, okLoss := healthObservation(cand, MetricLossRate, now, maxAge)
	switch {
	case okReach && okLoss:
		if reach.Timestamp.After(loss.Timestamp) || reach.Timestamp.Equal(loss.Timestamp) {
			return healthFailure(MetricReachability, reach), true, reach.Timestamp
		}
		return healthFailure(MetricLossRate, loss), true, loss.Timestamp
	case okReach:
		return healthFailure(MetricReachability, reach), true, reach.Timestamp
	case okLoss:
		return healthFailure(MetricLossRate, loss), true, loss.Timestamp
	}
	// Fallback: reuse the same per-series health scan so non-finite values and
	// numeric samples with illegal confidence never count as health evidence,
	// while MetricFailed keeps its explicit failure semantics. At the same
	// timestamp a failure wins over a success so map order cannot decide health.
	var newest domain.Observation
	newestMetric := ""
	found := false
	for metric := range cand.Series {
		o, ok := healthObservation(cand, metric, now, maxAge)
		if !ok {
			continue
		}
		if !found || o.Timestamp.After(newest.Timestamp) ||
			(o.Timestamp.Equal(newest.Timestamp) && healthFailure(metric, o) && !healthFailure(newestMetric, newest)) {
			newest = o
			newestMetric = metric
			found = true
		}
	}
	if !found {
		return false, false, time.Time{}
	}
	return healthFailure(newestMetric, newest), true, newest.Timestamp
}

func sortEvaluated(items []evaluated, keys []RankKey) {
	sort.SliceStable(items, func(i, j int) bool {
		cmp := compareRank(items[i].rank, items[j].rank, keys)
		if cmp == 0 {
			return items[i].cand.Path.ID < items[j].cand.Path.ID
		}
		return cmp < 0
	})
}

// isUsableRankValue reports whether rv carries a finite present value that may
// participate in ranking, gain and weight calculations.
func isUsableRankValue(rv RankValue) bool {
	return rv.Present && isFiniteMetric(rv.Value)
}

// compareRank orders two rank vectors lexicographically. Usable (present and
// finite) values always sort before missing or non-finite values; two unusable
// values on the same key are equivalent and comparison continues with the next
// key. This is a strict weak ordering (NaN/Inf never compare as ordered values),
// and sortEvaluated adds a PathID tie-break for full determinism.
func compareRank(a, b []RankValue, keys []RankKey) int {
	for i, key := range keys {
		if i >= len(a) || i >= len(b) {
			break
		}
		av, bv := a[i], b[i]
		au, bu := isUsableRankValue(av), isUsableRankValue(bv)
		if !au && !bu {
			continue
		}
		if !au {
			return 1
		}
		if !bu {
			return -1
		}
		if av.Value == bv.Value {
			continue
		}
		if key.Direction == LowerIsBetter {
			if av.Value < bv.Value {
				return -1
			}
			return 1
		}
		if av.Value > bv.Value {
			return -1
		}
		return 1
	}
	return 0
}

// rankedPathFrom converts one evaluated candidate into its full RankedPath
// view. It is the single conversion shared by rankedPaths and the hysteresis
// current lookup, so a path resolved outside the Ranked window carries exactly
// the same RankKey, Metrics, Confidence, Reasons and LongTerm as one inside it.
// Weight is left unset here because weights are a property of the weighted set,
// not of an individual candidate (see assignWeights).
func rankedPathFrom(ev evaluated) RankedPath {
	return RankedPath{Path: ev.cand.Path, RankKey: ev.rank, Metrics: ev.metrics, Confidence: ev.confidence, Reasons: ev.reasons, LongTerm: ev.cand.LongTerm}
}

func rankedPaths(items []evaluated, policy WorkloadPolicy, limit int) []RankedPath {
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	if len(items) == 0 {
		return nil
	}
	out := make([]RankedPath, 0, len(items))
	for _, ev := range items {
		out = append(out, rankedPathFrom(ev))
	}
	assignWeights(out, policy)
	return out
}

// currentRanked resolves the current path for hysteresis against the full
// eligible set instead of the truncated Ranked window.
//
// Ranked is a display/weighting window of the best TopN candidates, so with a
// small TopN the current path can still be perfectly eligible and simply be
// ranked below the window. Looking it up only inside Ranked would report that
// as a disappearance and route it through the failover branch, bypassing the
// switch margin, dwell, cooldown and confirmation requirements. An eligible
// current is therefore reconstructed with the same conversion as Ranked so the
// gain is computed against its real rank values, and the genuine failover
// stays reserved for paths that left eligible altogether (returns nil).
//
// A reconstructed current carries Weight = 0: assignWeights normalizes weights
// over the Ranked window only, so a path outside that window has no share of
// the dispersion and must not be given an invented one. Its own rank values
// stay complete, which is all the hysteresis comparison needs.
func currentRanked(eligible []evaluated, ranked []RankedPath, id domain.PathID) *RankedPath {
	if id == "" {
		return nil
	}
	if inWindow := findRanked(ranked, id); inWindow != nil {
		return inWindow
	}
	for _, ev := range eligible {
		if ev.cand.Path.ID != id {
			continue
		}
		off := rankedPathFrom(ev)
		return &off
	}
	return nil
}

func assignWeights(paths []RankedPath, policy WorkloadPolicy) {
	if len(paths) == 0 {
		return
	}
	if policy.WeightMetric == "" {
		for i := range paths {
			paths[i].Weight = 1 / float64(len(paths))
		}
		return
	}
	weights := make([]float64, len(paths))
	var total float64
	for i := range paths {
		rv, ok := paths[i].Metrics[policy.WeightMetric]
		if !ok || !rv.Present || !isFiniteMetric(rv.Value) {
			continue
		}
		w := rv.Value
		if policy.WeightDirection == LowerIsBetter {
			w = 1 / math.Max(rv.Value, 1e-9)
		}
		if !isFiniteMetric(w) || w < 0 {
			w = 0
		}
		weights[i] = w
		total += w
	}
	if !isFiniteMetric(total) {
		// Finite positive weights can still overflow the sum (for example
		// MaxFloat64 + MaxFloat64/2). Rescale by the largest valid weight and
		// re-sum so positive ratios are preserved and invalid entries stay zero
		// instead of falling back to equal weights.
		maxWeight := 0.0
		for _, w := range weights {
			if w > maxWeight {
				maxWeight = w
			}
		}
		if maxWeight > 0 {
			var scaledTotal float64
			for i := range weights {
				weights[i] /= maxWeight
				scaledTotal += weights[i]
			}
			if isFiniteMetric(scaledTotal) && scaledTotal > 0 {
				for i := range paths {
					paths[i].Weight = weights[i] / scaledTotal
				}
				return
			}
		}
	}
	if !isFiniteMetric(total) || total <= 0 {
		for i := range paths {
			paths[i].Weight = 1 / float64(len(paths))
		}
		return
	}
	for i := range paths {
		paths[i].Weight = weights[i] / total
	}
}

// relativeGainLexicographic returns the relative gain on the first rank position
// that actually differs. Using only the first key would make switching impossible
// whenever that key ties. Rank positions are matched by index, not by metric name:
// a policy may rank the same metric under several aggregations, so matching by
// name would always pick the last one and desynchronize gain from compareRank.
// Only positions where both sides carry usable (present and finite) values
// participate; NaN/+Inf never reach scoring.RelativeGain. When no usable position
// differs, comparable is false and the caller must keep the current path without
// accumulating confirmations. A +Inf result from finite inputs (for example when
// current <= 0 in a lower-is-better key) keeps its existing immediate-switch
// meaning.
func relativeGainLexicographic(best, current RankedPath, keys []RankKey) (gain float64, comparable bool) {
	for i, key := range keys {
		if i >= len(best.RankKey) || i >= len(current.RankKey) {
			break
		}
		b, c := best.RankKey[i], current.RankKey[i]
		if !isUsableRankValue(b) || !isUsableRankValue(c) {
			continue
		}
		if b.Value == c.Value {
			continue
		}
		return scoring.RelativeGain(b.Value, c.Value, key.Direction == LowerIsBetter), true
	}
	return 0, false
}

func findRanked(paths []RankedPath, id domain.PathID) *RankedPath {
	if id == "" {
		return nil
	}
	for i := range paths {
		if paths[i].Path.ID == id {
			return &paths[i]
		}
	}
	return nil
}

func newestFreshnessEligible(candidates []evaluated, now time.Time) time.Duration {
	var newest time.Time
	for _, c := range candidates {
		for _, series := range c.cand.Series {
			for _, o := range series {
				if o.Timestamp.After(newest) {
					newest = o.Timestamp
				}
			}
		}
	}
	if newest.IsZero() || newest.After(now) {
		return 0
	}
	return now.Sub(newest)
}

func newestFreshness(candidates []PathCandidate, now time.Time) time.Duration {
	var newest time.Time
	for _, c := range candidates {
		for _, series := range c.Series {
			for _, o := range series {
				if o.Timestamp.After(newest) {
					newest = o.Timestamp
				}
			}
		}
	}
	if newest.IsZero() {
		return 0
	}
	return now.Sub(newest)
}

func containsFold(values []string, target string) bool {
	for _, v := range values {
		if strings.EqualFold(v, target) {
			return true
		}
	}
	return false
}
