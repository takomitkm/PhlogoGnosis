package selection

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

// Evidence-integrity regression tests for Task E (pg1230-evidence), selection side.
//
// Confirmed defect: a numeric sample whose Confidence is non-finite (NaN) or
// out of [0,1] was rejected by metricConfidence (which already skipped non-finite
// confidence) but STILL accepted by aggregateMetricDetail as decision numeric
// evidence. The net effect: such a sample made its metric Present (feeding ranking,
// hard constraints and Pareto) while contributing no confidence, so the candidate
// inherited the default confidence of 1 — an illegally-confident sample silently
// gained full trust.
//
// Fix criterion (unified across normal/Latest aggregation, hard constraints, Pareto,
// health outcome and confidence): a value sample carrying non-finite or out-of-range
// confidence is NOT valid decision numeric evidence, and is reported with its own
// illegal-confidence reason (never mis-labelled as missing or non-finite value).
// Valid mixed samples keep their existing behavior; zero-confidence (the default for
// non-value states) is legal and still counts.
//
// These are fix tests: on the un-patched aggregator/confidence/outcome they are RED;
// after the patch they are GREEN. TestIllegalConfidenceLegalMixedUnchanged is a guard
// (may be green on both sides) pinned to the "合格混合样本照旧" requirement.

func TestAggregateExcludesIllegalConfidence(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	badConfs := []struct {
		name string
		conf float64
	}{
		{"NaN", math.NaN()},
		{"+Inf", math.Inf(1)},
		{"-Inf", math.Inf(-1)},
		{"above-one", 1.5},
		{"below-zero", -0.5},
	}
	for _, bc := range badConfs {
		t.Run(bc.name, func(t *testing.T) {
			c := NewPathCandidate(testPath(t, "agg-legal.example", ""))
			addMetricConf(&c, "m", 10, bc.conf, base)
			rv, invalid := aggregateMetricDetail(c, "m", AggP50, base, time.Minute)
			if rv.Present {
				t.Fatalf("illegal confidence %v (%s) must not make the metric present as numeric evidence: %+v", bc.conf, bc.name, rv)
			}
			if !invalid {
				t.Fatalf("illegal confidence %v (%s) must be flagged as invalid evidence, not silently dropped", bc.conf, bc.name)
			}
			if rv.Value != 0 {
				t.Fatalf("absent aggregate must not carry a fabricated value: %v", rv.Value)
			}
		})
	}
}

func TestMetricConfidenceRejectsOutOfRangeFinite(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	// Out-of-range but finite confidence is illegal evidence today: metricConfidence
	// reports it as found. After the fix it must be skipped (no usable confidence).
	for _, conf := range []float64{1.5, -0.5, math.Inf(1)} {
		c := NewPathCandidate(testPath(t, "conf-oob.example", ""))
		addMetricConf(&c, "m", 10, conf, base)
		if _, ok := metricConfidence(c, "m", base, time.Minute); ok {
			t.Fatalf("out-of-range finite confidence %v must not yield usable confidence", conf)
		}
	}
}

func TestHealthObservationExcludesIllegalConfidence(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	c := NewPathCandidate(testPath(t, "latest-bad.example", ""))
	// A finite value with illegal confidence is not usable health evidence.
	addMetricConf(&c, "m", 10, math.NaN(), base.Add(-time.Second))
	if _, ok := healthObservation(c, "m", base, time.Minute); ok {
		t.Fatal("illegal-confidence sample must not be usable as latest health observation")
	}
	// A finite value with legal confidence stays usable (guard).
	good := NewPathCandidate(testPath(t, "latest-good.example", ""))
	addMetricConf(&good, "m", 10, 0.8, base)
	if _, ok := healthObservation(good, "m", base, time.Minute); !ok {
		t.Fatal("legal-confidence sample must remain usable")
	}
	// An explicit MetricFailed carries no numeric value and remains usable.
	failed := NewPathCandidate(testPath(t, "latest-failed.example", ""))
	addFailedObservation(&failed, "m", base)
	if o, ok := healthObservation(failed, "m", base, time.Minute); !ok || o.State != domain.MetricFailed {
		t.Fatalf("MetricFailed must remain usable health evidence: %+v ok=%v", o, ok)
	}
}

func TestOutcomeExcludesIllegalConfidence(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	// Reachability value 1 (success) but illegal confidence: not health evidence.
	c := NewPathCandidate(testPath(t, "outcome-conf.example", ""))
	addMetricConf(&c, MetricReachability, 1, math.NaN(), base)
	failed, known, _ := outcome(c, base, time.Minute)
	if known {
		t.Fatalf("illegal-confidence reachability must not count as a known outcome: failed=%v known=%v", failed, known)
	}
}

// TestIllegalConfidenceNotSelectedEndToEnd is the end-to-end red for the "获得默认 1"
// effect: a single illegally-confident sample that is both a present-constraint and the
// rank key. Before the fix the metric aggregates as Present, metricConfidence skips the
// illegal confidence so the candidate keeps the default confidence of 1, and Decide treats
// it as a healthy eligible selection. After the fix the sample is invalid evidence and the
// candidate is excluded with an illegal-confidence reason (not "missing", not "non-finite").
func TestIllegalConfidenceNotSelectedEndToEnd(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	policy := WorkloadPolicy{
		ID: "conf-e2e", Workload: numericWorkload, TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		Constraints: []Constraint{{Kind: ConstraintPresent, Metric: MetricRTTp50}},
		RankKeys:    []RankKey{{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50}},
	}
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return base }
	eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
	if err != nil {
		t.Fatal(err)
	}
	c := NewPathCandidate(testPath(t, "badconf.example", ""))
	addMetricConf(&c, MetricRTTp50, 10, math.NaN(), base)
	rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{c})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected != nil {
		t.Fatalf("illegal-confidence candidate must not be a healthy selection: %+v", rec.Selected)
	}
	if len(rec.Excluded) != 1 {
		t.Fatalf("expected exactly one exclusion, got %+v", rec.Excluded)
	}
	joined := strings.Join(rec.Excluded[0].Reasons, "; ")
	if !strings.Contains(joined, "confidence") {
		t.Fatalf("illegal confidence must be explained by a confidence-specific reason, got %q", joined)
	}
	if strings.Contains(joined, "missing metric") {
		t.Fatalf("illegal confidence must not be mis-reported as missing: %q", joined)
	}
	if strings.Contains(joined, "non-finite metric") {
		t.Fatalf("illegal confidence must not be mis-reported as non-finite value: %q", joined)
	}
	// It must not be counted as a missing metric either.
	for _, m := range rec.MissingMetrics {
		if m == MetricRTTp50 {
			t.Fatalf("illegal-confidence metric must not appear in MissingMetrics: %v", rec.MissingMetrics)
		}
	}
}

// TestIllegalConfidenceLegalMixedUnchanged is a guard test (阶段5: 保护既有合法行为):
// legal samples — including the zero-confidence default boundary — keep participating in
// aggregation and confidence exactly as before. This may be green on both old and new code;
// it exists to pin the "合格混合样本照旧" invariant against over-tightening.
func TestIllegalConfidenceLegalMixedUnchanged(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	c := NewPathCandidate(testPath(t, "mixed.example", ""))
	addMetricConf(&c, "m", 10, 1.0, base.Add(-2*time.Second))
	addMetricConf(&c, "m", 20, 0.0, base.Add(-time.Second)) // zero confidence is legal
	rv, invalid := aggregateMetricDetail(c, "m", AggMean, base, time.Minute)
	if !rv.Present || invalid {
		t.Fatalf("legal mixed samples must aggregate: %+v invalid=%v", rv, invalid)
	}
	if rv.Value != 15 {
		t.Fatalf("legal mixed mean changed: %v want 15", rv.Value)
	}
	conf, ok := metricConfidence(c, "m", base, time.Minute)
	if !ok || conf != 0 {
		t.Fatalf("legal zero-confidence sample must still set min confidence to 0: %v ok=%v", conf, ok)
	}
}

// TestIllegalConfidenceMixedWithGoodSample pins that one illegal-confidence sample does
// not corrupt a metric that also has legal samples: the legal sample's value is kept, and
// the illegal one neither contributes a value nor is mistaken for the metric being absent.
func TestIllegalConfidenceMixedWithGoodSample(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	c := NewPathCandidate(testPath(t, "mixed-keep.example", ""))
	addMetricConf(&c, "m", 10, 1.0, base.Add(-2*time.Second)) // legal, kept
	addMetricConf(&c, "m", 999, math.NaN(), base)             // illegal, ignored
	rv, invalid := aggregateMetricDetail(c, "m", AggLatest, base, time.Minute)
	if !rv.Present {
		t.Fatalf("legal sample must keep the metric present: %+v", rv)
	}
	if rv.Value != 10 {
		t.Fatalf("AggLatest must ignore the illegal sample and use the legal value: %v want 10", rv.Value)
	}
	if !invalid {
		t.Fatal("the illegal sample must still be recorded as invalid evidence")
	}
	conf, ok := metricConfidence(c, "m", base, time.Minute)
	if !ok || conf != 1 {
		t.Fatalf("confidence must come from the legal sample only: %v ok=%v", conf, ok)
	}
}
