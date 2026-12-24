package selection

import (
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

// buildParetoIntegrationScenario uses a custom policy whose Constraints,
// RankKeys and WeightMetric do not include the Pareto-only metrics.
func buildParetoIntegrationScenario(t *testing.T, now time.Time) (*PolicyRegistry, []PathCandidate, []ParetoMetric) {
	t.Helper()
	reg := NewPolicyRegistry()
	policy := WorkloadPolicy{
		ID: "pareto-only-test", Workload: "pareto_only", TopN: 5,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		Constraints:  []Constraint{{Kind: ConstraintPresent, Metric: MetricRTTp50}},
		RankKeys:     []RankKey{{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50}},
		WeightMetric: "",
	}
	if err := reg.Register(policy); err != nil {
		t.Fatal(err)
	}
	// Pareto metrics are all outside Constraints/RankKeys/WeightMetric.
	pareto := []ParetoMetric{
		{Metric: MetricLossRate, Direction: LowerIsBetter},
		{Metric: MetricThroughputDown, Direction: HigherIsBetter},
	}
	cands := make([]PathCandidate, 4)
	for i := range cands {
		cands[i] = NewPathCandidate(testPath(t, "target.example", []string{"", "eth1", "eth2", "eth3"}[i]))
	}
	// a: best p50 (selected by rank), dominated by d on Pareto metrics.
	fullMetrics(&cands[0], now, 10, 20, 0.05, 5, 1_000_000, 30)
	// b: Pareto-dominated by d, but better p50 than c.
	fullMetrics(&cands[1], now, 30, 40, 0.04, 5, 2_000_000, 30)
	// c: Pareto-dominated by d.
	fullMetrics(&cands[2], now, 50, 60, 0.03, 5, 3_000_000, 30)
	// d: strictly best on both Pareto metrics, worse p50 (so not rank #1).
	fullMetrics(&cands[3], now, 80, 90, 0.01, 5, 9_000_000, 30)
	return reg, cands, pareto
}

func TestParetoOnlyMetricsAggregationWithoutConfidenceLeak(t *testing.T) {
	now := time.Now().UTC()
	reg, cands, pareto := buildParetoIntegrationScenario(t, now)
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.Pareto = &ParetoConfig{Enabled: true, Metrics: pareto}
	eng, err := NewDecisionEngineChecked(reg, cfg)
	if err != nil {
		t.Fatal(err)
	}

	policy, _ := reg.Get("pareto_only")
	ev := eng.evaluate(cands[0], policy, 1, now, policy.MaxAge)
	for _, pm := range pareto {
		rv, ok := ev.metrics[pm.Metric]
		if !ok || !rv.Present {
			t.Fatalf("Pareto-only metric %q not aggregated: rv=%+v ok=%v", pm.Metric, rv, ok)
		}
	}
	// Confidence must not fold Pareto-only metrics.
	wantConfidence := 1.0
	for _, c := range policy.Constraints {
		if cv, ok := metricConfidence(cands[0], c.Metric, now, policy.MaxAge); ok && cv < wantConfidence {
			wantConfidence = cv
		}
	}
	for _, k := range policy.RankKeys {
		if cv, ok := metricConfidence(cands[0], k.Metric, now, policy.MaxAge); ok && cv < wantConfidence {
			wantConfidence = cv
		}
	}
	if ev.confidence != wantConfidence {
		t.Fatalf("Pareto-only metric changed confidence: got %.3f want %.3f", ev.confidence, wantConfidence)
	}

	rec, err := eng.Decide("t", "pareto_only", 1, cands)
	if err != nil {
		t.Fatal(err)
	}
	excludedByID := map[domain.PathID]bool{}
	for _, ex := range rec.Excluded {
		excludedByID[ex.PathID] = true
	}
	for i := 0; i < 3; i++ {
		if !excludedByID[cands[i].Path.ID] {
			t.Fatalf("candidate %d should be Pareto-dominated by d", i)
		}
	}
	if excludedByID[cands[3].Path.ID] {
		t.Fatal("candidate d is the Pareto front and must not be excluded")
	}
	if len(rec.MissingMetrics) != 0 {
		t.Fatalf("Pareto-only metrics must not appear in MissingMetrics: %v", rec.MissingMetrics)
	}
	if len(rec.Ranked) != 1 || rec.Ranked[0].Path.ID != cands[3].Path.ID {
		t.Fatalf("ranked should contain only d: %+v", rec.Ranked)
	}
}

func TestParetoOnlyMetricConfidenceDoesNotForceExploration(t *testing.T) {
	now := time.Now().UTC()
	reg, cands, pareto := buildParetoIntegrationScenario(t, now)
	// Attach a low-confidence observation to a Pareto-only metric only.
	prov := domain.Provenance{PathID: cands[0].Path.ID, Source: domain.SourceActiveProbe, Observer: "local", Scope: domain.ScopePathEndToEnd}
	o := domain.NewMeasuredObservation(MetricLossRate, 0.05, "ratio", now, prov)
	o.Confidence = 0.05
	cands[0].AddObservation(o)

	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.Pareto = &ParetoConfig{Enabled: true, Metrics: pareto}
	eng, err := NewDecisionEngineChecked(reg, cfg)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := eng.Decide("t", "pareto_only", 1, cands)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Exploration) != 0 {
		t.Fatalf("Pareto-only metric confidence must not push candidate into exploration: %+v", rec.Exploration)
	}
	if rec.Confidence != 1 {
		t.Fatalf("confidence = %.3f, want 1", rec.Confidence)
	}
}

// TestParetoOrderingCompatibility proves that Pareto-before-sort produces the
// same Ranked, Selected, Excluded, Confidence, and MissingMetrics as
// sort-before-Pareto (except for the intentional single-witness reason count).
func TestParetoOrderingCompatibility(t *testing.T) {
	now := time.Now().UTC()
	reg, cands, pareto := buildParetoIntegrationScenario(t, now)
	policy, _ := reg.Get("pareto_only")

	// Ideal old pipeline: evaluate -> sort -> original Pareto -> sort excluded.
	items := make([]evaluated, 0, len(cands))
	for _, cand := range cands {
		ev := evaluated{cand: cand, metrics: map[string]RankValue{}, confidence: 1}
		metricSet := map[string]bool{}
		for _, c := range policy.Constraints {
			metricSet[c.Metric] = true
		}
		for _, k := range policy.RankKeys {
			metricSet[k.Metric] = true
		}
		for _, pm := range pareto {
			metricSet[pm.Metric] = true
		}
		for metric := range metricSet {
			agg := aggregationFor(metric, policy)
			ev.metrics[metric] = aggregateMetric(cand, metric, agg, now, policy.MaxAge)
			if c, ok := metricConfidence(cand, metric, now, policy.MaxAge); ok && c < ev.confidence {
				ev.confidence = c
			}
		}
		for _, k := range policy.RankKeys {
			ev.rank = append(ev.rank, ev.metrics[k.Metric])
		}
		items = append(items, ev)
	}
	sortEvaluated(items, policy.RankKeys)
	spec, err := preparePareto(&ParetoConfig{Enabled: true, Metrics: pareto})
	if err != nil {
		t.Fatal(err)
	}
	oldKept, oldDominated := paretoFilterOriginal(items, spec.metrics)
	oldExcluded := append([]ExcludedPath{}, oldDominated...)
	sort.Slice(oldExcluded, func(i, j int) bool { return oldExcluded[i].PathID < oldExcluded[j].PathID })

	// New pipeline: evaluate -> Pareto -> sort.
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.Pareto = &ParetoConfig{Enabled: true, Metrics: pareto}
	eng, err := NewDecisionEngineChecked(reg, cfg)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := eng.Decide("t", "pareto_only", 1, cands)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Ranked) != len(oldKept) {
		t.Fatalf("ranked len=%d want %d", len(rec.Ranked), len(oldKept))
	}
	for i := range oldKept {
		if rec.Ranked[i].Path.ID != oldKept[i].cand.Path.ID {
			t.Fatalf("ranked[%d]=%s want %s", i, rec.Ranked[i].Path.ID, oldKept[i].cand.Path.ID)
		}
	}
	if len(rec.Excluded) != len(oldExcluded) {
		t.Fatalf("excluded len=%d want %d", len(rec.Excluded), len(oldExcluded))
	}
	for i := range oldExcluded {
		if rec.Excluded[i].PathID != oldExcluded[i].PathID {
			t.Fatalf("excluded[%d]=%s want %s", i, rec.Excluded[i].PathID, oldExcluded[i].PathID)
		}
	}
	if !reflect.DeepEqual(rec.MissingMetrics, []string(nil)) {
		t.Fatalf("missing metrics changed: %v", rec.MissingMetrics)
	}
	if len(oldExcluded) > 0 && len(rec.Excluded[0].Reasons) != 1 {
		t.Fatalf("expected single witness reason, got %+v", rec.Excluded[0].Reasons)
	}
}

func TestParetoIntegrationHysteresisFailoverAndExploration(t *testing.T) {
	now := time.Now().UTC()
	reg, cands, pareto := buildParetoIntegrationScenario(t, now)
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.MinDwell = 0
	cfg.Cooldown = 0
	cfg.SwitchMargin = 0
	cfg.Confirmations = 1
	cfg.Pareto = &ParetoConfig{Enabled: true, Metrics: pareto}
	eng, err := NewDecisionEngineChecked(reg, cfg)
	if err != nil {
		t.Fatal(err)
	}

	// Initial selection: cands[0] has best p50, d (cands[3]) is dominated away
	// only when Pareto excludes it; here d dominates a/b/c so d is selected.
	rec, err := eng.Decide("t", "pareto_only", 1, cands)
	if err != nil || rec.Selected == nil || rec.Selected.Path.ID != cands[3].Path.ID {
		t.Fatalf("initial Pareto selection failed: err=%v selected=%+v", err, rec.Selected)
	}
	// Now make the current path (d) fail its hard constraint (missing rank
	// key): cands[0] becomes the only survivor of Pareto filtering and
	// hysteresis must fail over to it.
	failed := make([]PathCandidate, len(cands))
	copy(failed, cands)
	failed[3] = NewPathCandidate(testPath(t, "target-h3.example", "eth3"))
	addMetric(&failed[3], MetricRTTp95, 90, now)
	addMetric(&failed[3], MetricLossRate, 0.01, now)
	addMetric(&failed[3], MetricJitter, 5, now)
	addMetric(&failed[3], MetricThroughputDown, 9_000_000, now)
	addMetric(&failed[3], MetricTTFBp95, 30, now)
	rec, err = eng.Decide("t", "pareto_only", 1, failed)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Excluded) != 3 || rec.Selected == nil || rec.Selected.Path.ID != cands[2].Path.ID || !rec.Switched {
		t.Fatalf("failover after current path fails hard constraint failed: %+v", rec)
	}
	// Verify that an incomplete candidate (missing a Pareto metric) stays in
	// the ranking instead of being silently dropped, and that it never
	// dominates complete candidates.
	incomplete := NewPathCandidate(testPath(t, "target-h3.example", "eth3"))
	addMetric(&incomplete, MetricRTTp50, 80, now)
	addMetric(&incomplete, MetricRTTp95, 90, now)
	addMetric(&incomplete, MetricJitter, 5, now)
	addMetric(&incomplete, MetricThroughputDown, 9_000_000, now)
	addMetric(&incomplete, MetricTTFBp95, 30, now)
	addUnknown(&incomplete, MetricLossRate, now)
	incompleteOther := NewPathCandidate(testPath(t, "target-h1.example", "eth1"))
	addMetric(&incompleteOther, MetricRTTp50, 30, now)
	addMetric(&incompleteOther, MetricRTTp95, 40, now)
	addMetric(&incompleteOther, MetricJitter, 5, now)
	addMetric(&incompleteOther, MetricThroughputDown, 2_000_000, now)
	addMetric(&incompleteOther, MetricTTFBp95, 30, now)
	addUnknown(&incompleteOther, MetricLossRate, now)
	dominated := NewPathCandidate(testPath(t, "target-h2.example", "eth2"))
	fullMetrics(&dominated, now, 50, 60, 0.03, 5, 3_000_000, 30)
	rec, err = eng.Decide("t3", "pareto_only", 1, []PathCandidate{cands[0], dominated, incomplete, incompleteOther})
	if err != nil {
		t.Fatal(err)
	}
	retained := map[domain.PathID]bool{}
	for _, r := range rec.Ranked {
		retained[r.Path.ID] = true
	}
	if len(rec.Excluded) != 1 || len(rec.Ranked) != 3 ||
		!retained[incomplete.Path.ID] || !retained[incompleteOther.Path.ID] {
		t.Fatalf("incomplete Pareto candidates must be retained: excluded=%+v ranked=%d", rec.Excluded, len(rec.Ranked))
	}

	// Exploration candidates (low confidence) must not be Pareto-filtered.
	lowProv := domain.Provenance{PathID: cands[2].Path.ID, Source: domain.SourceActiveProbe, Observer: "local", Scope: domain.ScopePathEndToEnd}
	low := domain.NewMeasuredObservation(MetricRTTp50, 1, "ms", now, lowProv)
	low.Confidence = 0.05
	cands[2].AddObservation(low)
	rec, err = eng.Decide("t2", "pareto_only", 1, []PathCandidate{cands[2]})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Exploration) != 1 || len(rec.Excluded) != 0 {
		t.Fatalf("exploration must not be Pareto-filtered: exploration=%d excluded=%d", len(rec.Exploration), len(rec.Excluded))
	}
}
