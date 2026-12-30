package selection

import (
	"math"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

func weightedPaths(metrics ...map[string]RankValue) []RankedPath {
	out := make([]RankedPath, len(metrics))
	for i, m := range metrics {
		out[i] = RankedPath{
			Path:    domain.PathInstance{ID: domain.PathID("p" + string(rune('a'+i)))},
			Metrics: m,
		}
	}
	return out
}

func weightMetric(v float64, present bool) map[string]RankValue {
	return map[string]RankValue{"w": rv("w", v, present)}
}

func weightedRankedPaths(vals ...RankValue) []RankedPath {
	out := make([]RankedPath, len(vals))
	for i, v := range vals {
		out[i] = RankedPath{
			Path:    domain.PathInstance{ID: domain.PathID("p" + string(rune('a'+i)))},
			Metrics: map[string]RankValue{"w": v},
		}
	}
	return out
}

func assertWeightsNear(t *testing.T, paths []RankedPath, want []float64) {
	t.Helper()
	if len(paths) != len(want) {
		t.Fatalf("got %d paths, want %d", len(paths), len(want))
	}
	sum := 0.0
	for i, p := range paths {
		if math.IsNaN(p.Weight) || math.IsInf(p.Weight, 0) || p.Weight < 0 {
			t.Fatalf("path %d weight invalid: %v (all=%v)", i, p.Weight, weightsOf(paths))
		}
		if math.Abs(p.Weight-want[i]) > 1e-12 {
			t.Fatalf("weights = %v, want %v", weightsOf(paths), want)
		}
		sum += p.Weight
	}
	if math.Abs(sum-1) > 1e-9 {
		t.Fatalf("weights do not sum to 1: %v (all=%v)", sum, weightsOf(paths))
	}
}

// TestAssignWeightsOverflowPreservesRatios covers the regression where finite
// positive weights whose sum overflows to +Inf fell back to equal weights,
// giving missing or invalid paths a non-zero share and distorting the ratios.
func TestAssignWeightsOverflowPreservesRatios(t *testing.T) {
	high := WorkloadPolicy{WeightMetric: "w", WeightDirection: HigherIsBetter}
	max := math.MaxFloat64

	t.Run("Max and Max/2 with missing weight metric", func(t *testing.T) {
		paths := weightedPaths(
			weightMetric(max, true),
			weightMetric(max/2, true),
			map[string]RankValue{},
		)
		assignWeights(paths, high)
		assertWeightsNear(t, paths, []float64{2.0 / 3.0, 1.0 / 3.0, 0})
	})

	t.Run("Max and Max/2 with present=false weight", func(t *testing.T) {
		paths := weightedPaths(
			weightMetric(max, true),
			weightMetric(max/2, true),
			weightMetric(0, false),
		)
		assignWeights(paths, high)
		assertWeightsNear(t, paths, []float64{2.0 / 3.0, 1.0 / 3.0, 0})
	})

	t.Run("overflow excludes invalid entries", func(t *testing.T) {
		paths := weightedPaths(
			weightMetric(max, true),
			weightMetric(math.NaN(), true),
			weightMetric(max/2, true),
			weightMetric(math.Inf(1), true),
			weightMetric(math.Inf(-1), true),
			weightMetric(-1, true),
			map[string]RankValue{},
		)
		assignWeights(paths, high)
		assertWeightsNear(t, paths, []float64{2.0 / 3.0, 0, 1.0 / 3.0, 0, 0, 0, 0})
	})

	t.Run("largest weight not first", func(t *testing.T) {
		paths := weightedPaths(
			weightMetric(max/2, true),
			weightMetric(max, true),
			map[string]RankValue{},
		)
		assignWeights(paths, high)
		assertWeightsNear(t, paths, []float64{1.0 / 3.0, 2.0 / 3.0, 0})
	})

	t.Run("three positive weights overflow", func(t *testing.T) {
		paths := weightedPaths(
			weightMetric(max, true),
			weightMetric(max/2, true),
			weightMetric(max/2, true),
			map[string]RankValue{},
		)
		assignWeights(paths, high)
		assertWeightsNear(t, paths, []float64{0.5, 0.25, 0.25, 0})
	})

	t.Run("equal Max weights normalize", func(t *testing.T) {
		paths := weightedPaths(weightMetric(max, true), weightMetric(max, true))
		assignWeights(paths, high)
		assertWeightsNear(t, paths, []float64{0.5, 0.5})
	})
}

// TestAssignWeightsOverflowMatchesOrdinaryScale checks that rescaling only on
// overflow preserves the ratios of the ordinary-scale weights.
func TestAssignWeightsOverflowMatchesOrdinaryScale(t *testing.T) {
	high := WorkloadPolicy{WeightMetric: "w", WeightDirection: HigherIsBetter}
	max := math.MaxFloat64
	cases := []struct {
		name     string
		overflow []RankValue
		ordinary []RankValue
	}{
		{
			name:     "two positive plus missing",
			overflow: []RankValue{rv("w", max, true), rv("w", max/2, true), rv("w", 0, false)},
			ordinary: []RankValue{rv("w", 4, true), rv("w", 2, true), rv("w", 0, false)},
		},
		{
			name:     "three positive plus missing",
			overflow: []RankValue{rv("w", max, true), rv("w", max/2, true), rv("w", max/4, true), rv("w", 0, false)},
			ordinary: []RankValue{rv("w", 8, true), rv("w", 4, true), rv("w", 2, true), rv("w", 0, false)},
		},
		{
			name:     "non-overflow large scale",
			overflow: []RankValue{rv("w", max/4, true), rv("w", max/8, true), rv("w", 0, false)},
			ordinary: []RankValue{rv("w", 4, true), rv("w", 2, true), rv("w", 0, false)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			overflow := weightedRankedPaths(tc.overflow...)
			ordinary := weightedRankedPaths(tc.ordinary...)
			assignWeights(overflow, high)
			assignWeights(ordinary, high)
			assertWeightsNear(t, overflow, weightsOf(ordinary))
		})
	}
}

func TestAssignWeightsFallbackUnchanged(t *testing.T) {
	high := WorkloadPolicy{WeightMetric: "w", WeightDirection: HigherIsBetter}

	t.Run("all invalid stays equal", func(t *testing.T) {
		paths := weightedPaths(
			weightMetric(math.NaN(), true),
			weightMetric(math.Inf(1), true),
			weightMetric(math.Inf(-1), true),
			weightMetric(-1, true),
			map[string]RankValue{},
		)
		assignWeights(paths, high)
		assertWeightsNear(t, paths, []float64{0.2, 0.2, 0.2, 0.2, 0.2})
	})

	t.Run("all zero stays equal", func(t *testing.T) {
		paths := weightedPaths(weightMetric(0, true), weightMetric(0, true), weightMetric(0, true))
		assignWeights(paths, high)
		assertWeightsNear(t, paths, []float64{1.0 / 3.0, 1.0 / 3.0, 1.0 / 3.0})
	})

	t.Run("ordinary finite denominator unchanged", func(t *testing.T) {
		paths := weightedPaths(weightMetric(1, true), weightMetric(3, true))
		assignWeights(paths, high)
		if paths[0].Weight != 0.25 || paths[1].Weight != 0.75 {
			t.Fatalf("ordinary weights = %v, want [0.25 0.75]", weightsOf(paths))
		}
	})

	t.Run("lower-is-better reciprocal unchanged", func(t *testing.T) {
		low := WorkloadPolicy{WeightMetric: "w", WeightDirection: LowerIsBetter}
		paths := weightedPaths(weightMetric(0.1, true), weightMetric(0.2, true))
		assignWeights(paths, low)
		assertWeightsNear(t, paths, []float64{2.0 / 3.0, 1.0 / 3.0})
	})
}

func TestDecideWeightsOverflowKeepsMissingAtZero(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	policy := WorkloadPolicy{
		ID: "weight-overflow", Workload: numericWorkload, TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		RankKeys:     []RankKey{{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50}},
		WeightMetric: MetricThroughputDown, WeightDirection: HigherIsBetter,
	}
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return base }
	eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
	if err != nil {
		t.Fatal(err)
	}
	a := NewPathCandidate(testPath(t, "overflow-a.example", ""))
	b := NewPathCandidate(testPath(t, "overflow-b.example", ""))
	c := NewPathCandidate(testPath(t, "overflow-c.example", ""))
	addMetric(&a, MetricRTTp50, 10, base)
	addMetric(&a, MetricThroughputDown, math.MaxFloat64, base)
	addMetric(&b, MetricRTTp50, 20, base)
	addMetric(&b, MetricThroughputDown, math.MaxFloat64/2, base)
	addMetric(&c, MetricRTTp50, 30, base) // weight metric missing

	rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{a, b, c})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Ranked) != 3 {
		t.Fatalf("ranked = %d, want 3", len(rec.Ranked))
	}
	want := map[domain.PathID]float64{
		a.Path.ID: 2.0 / 3.0,
		b.Path.ID: 1.0 / 3.0,
		c.Path.ID: 0,
	}
	sum := 0.0
	for _, rp := range rec.Ranked {
		w, ok := want[rp.Path.ID]
		if !ok {
			t.Fatalf("unexpected ranked path %s", rp.Path.ID)
		}
		if math.Abs(rp.Weight-w) > 1e-12 {
			t.Fatalf("path %s weight = %v, want %v", rp.Path.ID, rp.Weight, w)
		}
		sum += rp.Weight
	}
	if math.Abs(sum-1) > 1e-9 {
		t.Fatalf("ranked weights sum = %v", sum)
	}
}
