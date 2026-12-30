package selection

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

// Regression corpus for rank-key aggregation identity and directional gain.
// A WorkloadPolicy may rank the same metric under several aggregations (for
// example rtt.p50_ms with AggP50 followed by rtt.p95_ms with AggP95). Each
// rank position must describe its own aggregation and direction, hard
// constraints/weights must keep the first aggregation, and hysteresis gain must
// use the first usable position where the two rank vectors differ.

func rankAggregationPolicy(rankKeys []RankKey, constraints ...Constraint) WorkloadPolicy {
	return WorkloadPolicy{
		ID: "rank-aggregation", Workload: domain.Workload("rank_aggregation"), TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		Constraints: constraints,
		RankKeys:    rankKeys,
	}
}

func rankAggregationEngine(t *testing.T, now time.Time, policy WorkloadPolicy, mutate func(*DecisionConfig)) *DecisionEngine {
	t.Helper()
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.MinDwell = 0
	cfg.Cooldown = 0
	cfg.Confirmations = 1
	if mutate != nil {
		mutate(&cfg)
	}
	eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return eng
}

// TestEvaluatedRankKeysUsePerPositionAggregationAndDirection pins the rank
// vector produced by evaluate: one RankValue per RankKey, in rank order, with
// that key's aggregation and direction, while ev.metrics keeps the first
// aggregation for constraints, weights and Pareto.
func TestEvaluatedRankKeysUsePerPositionAggregationAndDirection(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	policy := rankAggregationPolicy(
		[]RankKey{
			{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
			{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP95},
			{Metric: MetricRTTp95, Direction: LowerIsBetter, Aggregation: AggP95},
		},
		Constraint{Kind: ConstraintMax, Metric: MetricRTTp50, Value: 100},
	)
	eng := rankAggregationEngine(t, now, policy, nil)

	c := NewPathCandidate(testPath(t, "rank-agg.example", ""))
	samples := []float64{10, 20, 30, 40, 100}
	for i, v := range samples {
		addMetric(&c, MetricRTTp50, v, now.Add(time.Duration(i)*time.Second))
		addMetric(&c, MetricRTTp95, v*2, now.Add(time.Duration(i)*time.Second))
	}
	ev := eng.evaluate(c, policy, 1, now, policy.MaxAge)

	want := []struct {
		agg Aggregation
		val float64
	}{
		{AggP50, 30},  // p50 of [10,20,30,40,100]
		{AggP95, 100}, // p95 of [10,20,30,40,100]
		{AggP95, 200}, // p95 of rtt.p95_ms = [20,40,60,80,200]
	}
	if len(ev.rank) != len(policy.RankKeys) {
		t.Fatalf("rank length = %d, want %d", len(ev.rank), len(policy.RankKeys))
	}
	for i, k := range policy.RankKeys {
		got := ev.rank[i]
		if got.Metric != k.Metric || got.Aggregation != want[i].agg || got.Direction != k.Direction ||
			!got.Present || got.Value != want[i].val {
			t.Fatalf("rank[%d] = %+v, want metric=%s agg=%s dir=%s value=%v present=true",
				i, got, k.Metric, want[i].agg, k.Direction, want[i].val)
		}
	}
	// The metrics map keeps the first aggregation for constraint/weight/Pareto.
	m := ev.metrics[MetricRTTp50]
	if m.Aggregation != AggP50 || !m.Present || m.Value != 30 {
		t.Fatalf("metrics[%s] = %+v, want first aggregation p50=30", MetricRTTp50, m)
	}
}

// TestRankKeysSelectP50ThenP95InOrder is the fixed red-green scenario: A and B
// tie on p50 (so the first aggregation cannot separate them), and B wins on
// p95. Ranking must use the p95 rank key at position 1, not the shared p50
// aggregate, and must report both directions.
func TestRankKeysSelectP50ThenP95InOrder(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	policy := rankAggregationPolicy([]RankKey{
		{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
		{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP95},
	})
	eng := rankAggregationEngine(t, now, policy, nil)

	// Path A: p50=10, p95=100. Path B: p50=10, p95=20.
	a := NewPathCandidate(testPath(t, "p95-loser.example", ""))
	for i, v := range []float64{10, 10, 10, 10, 100} {
		addMetric(&a, MetricRTTp50, v, now.Add(time.Duration(i)*time.Second))
	}
	b := NewPathCandidate(testPath(t, "p95-winner.example", ""))
	for i, v := range []float64{10, 10, 10, 10, 20} {
		addMetric(&b, MetricRTTp50, v, now.Add(time.Duration(i)*time.Second))
	}
	rec, err := eng.Decide("t", policy.Workload, 1, []PathCandidate{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != b.Path.ID {
		t.Fatalf("p50 tie must be broken by the p95 rank key (b): selected=%+v ranked=%+v", rec.Selected, rec.Ranked)
	}
	if len(rec.Ranked) != 2 {
		t.Fatalf("ranked = %d, want 2", len(rec.Ranked))
	}
	got := rec.Ranked[0].RankKey
	if len(got) != 2 || got[0].Value != 10 || got[0].Aggregation != AggP50 || got[0].Direction != LowerIsBetter ||
		got[1].Value != 20 || got[1].Aggregation != AggP95 || got[1].Direction != LowerIsBetter {
		t.Fatalf("winner RankKey = %+v, want [(p50=10 lower), (p95=20 lower)]", got)
	}
	// The metrics map remains the first (p50) aggregation.
	if m := rec.Ranked[0].Metrics[MetricRTTp50]; m.Aggregation != AggP50 || m.Value != 10 {
		t.Fatalf("winner Metrics[%s] = %+v, want p50=10", MetricRTTp50, m)
	}
}

// TestRelativeGainLexicographicMatchesPositionOrder covers a policy with two
// rank keys for the same metric (p50, p95) and a third distinct metric. Gain
// must come from the first position where both sides are usable and differ,
// using that position's direction — never from "last key named X" or from a
// different metric standing in for an unusable position.
func TestRelativeGainLexicographicMatchesPositionOrder(t *testing.T) {
	keys := []RankKey{
		{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
		{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP95},
		{Metric: MetricThroughputDown, Direction: HigherIsBetter, Aggregation: AggMean},
	}
	mk := func(id string, vals ...RankValue) RankedPath {
		return RankedPath{Path: domain.PathInstance{ID: domain.PathID(id)}, RankKey: vals}
	}
	rankVal := func(metric string, agg Aggregation, v float64, present bool) RankValue {
		return RankValue{Metric: metric, Aggregation: agg, Value: v, Present: present}
	}
	cases := []struct {
		name     string
		best     RankedPath
		current  RankedPath
		wantGain float64
	}{
		{
			name:     "p50 ties, p95 differs: gain from p95 position",
			best:     mk("best", rankVal(MetricRTTp50, AggP50, 10, true), rankVal(MetricRTTp50, AggP95, 20, true), rankVal(MetricThroughputDown, AggMean, 1, true)),
			current:  mk("cur", rankVal(MetricRTTp50, AggP50, 10, true), rankVal(MetricRTTp50, AggP95, 100, true), rankVal(MetricThroughputDown, AggMean, 1, true)),
			wantGain: 0.8,
		},
		{
			name:     "p50 differs first: p95 and third metric ignored",
			best:     mk("best", rankVal(MetricRTTp50, AggP50, 10, true), rankVal(MetricRTTp50, AggP95, 100, true), rankVal(MetricThroughputDown, AggMean, 1, true)),
			current:  mk("cur", rankVal(MetricRTTp50, AggP50, 20, true), rankVal(MetricRTTp50, AggP95, 20, true), rankVal(MetricThroughputDown, AggMean, 100, true)),
			wantGain: 0.5,
		},
		{
			name:     "higher-is-better third metric only",
			best:     mk("best", rankVal(MetricRTTp50, AggP50, 10, true), rankVal(MetricRTTp50, AggP95, 20, true), rankVal(MetricThroughputDown, AggMean, 20, true)),
			current:  mk("cur", rankVal(MetricRTTp50, AggP50, 10, true), rankVal(MetricRTTp50, AggP95, 20, true), rankVal(MetricThroughputDown, AggMean, 10, true)),
			wantGain: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gain, comparable := relativeGainLexicographic(tc.best, tc.current, keys)
			if !comparable {
				t.Fatal("expected comparable rank keys")
			}
			if math.Abs(gain-tc.wantGain) > 1e-12 {
				t.Fatalf("gain = %v, want %v", gain, tc.wantGain)
			}
		})
	}
}

// TestRelativeGainDoesNotSubstituteAnotherMetricForUnusableKey pins the
// sparse-RankKey safety rule: an unusable p95 position must be skipped, and a
// usable value of a different metric at the same position cannot replace it.
func TestRelativeGainDoesNotSubstituteAnotherMetricForUnusableKey(t *testing.T) {
	keys := []RankKey{
		{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
		{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP95},
		{Metric: MetricThroughputDown, Direction: HigherIsBetter, Aggregation: AggMean},
	}
	best := mkRankedWithKeys("best",
		rv(MetricRTTp50, 10, true),
		rv(MetricRTTp50, math.NaN(), true),
		rv(MetricThroughputDown, 100, true),
	)
	current := mkRankedWithKeys("cur",
		rv(MetricRTTp50, 10, true),
		rv(MetricThroughputDown, 1, true), // wrong metric at position 1
		rv(MetricThroughputDown, 10, true),
	)
	gain, comparable := relativeGainLexicographic(best, current, keys)
	if !comparable || math.Abs(gain-9) > 1e-12 {
		t.Fatalf("gain = %v comparable = %v, want 9 true", gain, comparable)
	}
	// Both unusable on the first differing position, third metric equal -> no gain.
	best2 := mkRankedWithKeys("best2",
		rv(MetricRTTp50, 10, true),
		rv(MetricRTTp50, 0, false),
		rv(MetricThroughputDown, 10, true),
	)
	current2 := mkRankedWithKeys("cur2",
		rv(MetricRTTp50, 10, true),
		rv(MetricRTTp50, math.Inf(1), true),
		rv(MetricThroughputDown, 10, true),
	)
	if gain, comparable := relativeGainLexicographic(best2, current2, keys); comparable || gain != 0 {
		t.Fatalf("unusable position 1 must not be replaced: gain = %v comparable = %v", gain, comparable)
	}
}

// TestHysteresisGainUsesP95RankKeyAfterP50Tie exercises the full Decide switch
// path: paths tie on p50 and differ on p95, with a switch margin that p95
// clears (80%) but a wrongly shared p50 aggregate (0%) could never clear.
func TestHysteresisGainUsesP95RankKeyAfterP50Tie(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	policy := rankAggregationPolicy([]RankKey{
		{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
		{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP95},
	})
	eng := rankAggregationEngine(t, now, policy, func(cfg *DecisionConfig) { cfg.SwitchMargin = 0.5 })

	mkCand := func(host string, p95 float64) PathCandidate {
		c := NewPathCandidate(testPath(t, host, ""))
		for _, v := range []float64{10, 10, 10, 10, p95} {
			addMetric(&c, MetricRTTp50, v, now)
		}
		return c
	}
	// Give B a better first-rank key (p50=9) so B ranks first on the first call
	// and becomes current, even though A already has the better p95 (20 vs 100).
	// On the second call B's p50 rises to 10 (tying A's p50); A now leads on
	// p95 and must beat the 50% switch margin via the 80% p95 gain.
	a := mkCand("p50-tie-a.example", 20)
	b := NewPathCandidate(testPath(t, "p50-tie-b.example", ""))
	for _, v := range []float64{9, 9, 9, 9, 100} {
		addMetric(&b, MetricRTTp50, v, now)
	}
	if rec, err := eng.Decide("t", policy.Workload, 1, []PathCandidate{a, b}); err != nil || rec.Selected == nil || rec.Selected.Path.ID != b.Path.ID {
		t.Fatalf("setup failed: selected=%+v err=%v", rec.Selected, err)
	}
	bWorseP50 := mkCand("p50-tie-b.example", 100)
	rec, err := eng.Decide("t", policy.Workload, 1, []PathCandidate{a, bWorseP50})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Ranked) != 2 || rec.Ranked[0].Path.ID != a.Path.ID || rec.Ranked[0].RankKey[0].Value != 10 || rec.Ranked[0].RankKey[1].Value != 20 {
		t.Fatalf("A must rank first with p50=10 p95=20: %+v", rec.Ranked)
	}
	if !rec.Switched || rec.Selected == nil {
		t.Fatalf("80%% p95 gain should clear the 50%% switch margin: reason=%q selected=%+v",
			rec.Reason, rec.Selected)
	}
}

// TestDefaultAggregationForMeanWhenNoRankKey covers aggregationFor's default:
// loss-rate-family metrics default to mean, not p50, when no explicit rank key
// names them, while an explicit rank key always wins.
func TestDefaultAggregationForMeanWhenNoRankKey(t *testing.T) {
	empty := WorkloadPolicy{}
	for _, metric := range []string{MetricLossRate, MetricJitter, MetricUDPLossRate, "throughput.download_bps"} {
		if got := aggregationFor(metric, empty); got != AggMean {
			t.Fatalf("aggregationFor(%s) = %s, want mean", metric, got)
		}
	}
	if got := aggregationFor(MetricRTTp50, empty); got != AggP50 {
		t.Fatalf("aggregationFor(%s) = %s, want p50", MetricRTTp50, got)
	}
	explicit := WorkloadPolicy{RankKeys: []RankKey{
		{Metric: MetricUDPLossRate, Direction: LowerIsBetter, Aggregation: AggP95},
	}}
	if got := aggregationFor(MetricUDPLossRate, explicit); got != AggP95 {
		t.Fatalf("explicit rank key must win: got %s, want p95", got)
	}
	if got := aggregationFor(MetricLossRate, explicit); got != AggMean {
		t.Fatalf("default loss rate must stay mean: got %s", got)
	}
}

// TestGameUDPLossConstraintUsesMean is the fixed red-green scenario for the
// game_udp hard constraint: samples 0 and 0.1 average 0.05 (5%), above the 2%
// threshold, while p50 of the same series is 0. The path must be excluded.
func TestGameUDPLossConstraintUsesMean(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := engineWithNow(now, nil)
	bad := NewPathCandidate(testPath(t, "udp-loss.example", ""))
	addMetric(&bad, MetricUDPReachable, 1, now)
	addMetric(&bad, MetricUDPBurstMax, 1, now)
	addMetric(&bad, MetricUDPRTTp95, 20, now)
	addMetric(&bad, MetricUDPJitter, 2, now)
	addMetric(&bad, MetricUDPLossRate, 0, now.Add(-time.Second))
	addMetric(&bad, MetricUDPLossRate, 0.1, now)

	ev := eng.evaluate(bad, mustPolicy(t, domain.WorkloadGameUDP), 1, now, 90*time.Second)
	if m := ev.metrics[MetricUDPLossRate]; m.Aggregation != AggMean || !m.Present || math.Abs(m.Value-0.05) > 1e-12 {
		t.Fatalf("metrics[%s] = %+v, want mean=0.05", MetricUDPLossRate, m)
	}
	rec, err := eng.Decide("t", domain.WorkloadGameUDP, 1, []PathCandidate{bad})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected != nil {
		t.Fatalf("mean UDP loss 0.05 must fail the 2%% game_udp constraint: selected=%+v", rec.Selected)
	}
	if len(rec.Excluded) != 1 || !strings.Contains(strings.Join(rec.Excluded[0].Reasons, "; "), "above maximum") {
		t.Fatalf("expected constraint exclusion, got %+v", rec.Excluded)
	}
	// Explicit rank key aggregation still takes precedence over the mean default
	// for the same metric.
	policy := rankAggregationPolicy([]RankKey{
		{Metric: MetricUDPLossRate, Direction: LowerIsBetter, Aggregation: AggP50},
	}, Constraint{Kind: ConstraintMax, Metric: MetricUDPLossRate, Value: 0.02})
	eng2 := rankAggregationEngine(t, now, policy, nil)
	ev2 := eng2.evaluate(bad, policy, 1, now, policy.MaxAge)
	if m := ev2.metrics[MetricUDPLossRate]; m.Aggregation != AggP50 || !m.Present || m.Value != 0 {
		t.Fatalf("explicit p50 rank key must override default mean: %+v", m)
	}
	if len(ev2.reasons) != 0 {
		t.Fatalf("p50=0 should pass the 0.02 constraint: %v", ev2.reasons)
	}
}

func mustPolicy(t *testing.T, w domain.Workload) WorkloadPolicy {
	t.Helper()
	p, ok := NewPolicyRegistry().Get(w)
	if !ok {
		t.Fatalf("no policy for %s", w)
	}
	return p
}
