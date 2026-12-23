package selection

import (
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

// Numeric-safety benchmarks: measure the cost of the finite-value guards on
// the decision pipeline. Distributions cover fully finite input (the normal
// case) and 1%, 10%, 50% and 100% non-finite samples.
//
// Test-only: production code has no benchmark hooks or counters.

const numericWorkload = domain.Workload("numeric_safety")

var numericBenchNow = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

var numericBenchDists = []struct {
	name string
	bad  float64
}{
	{"finite", 0},
	{"nonfinite1", 0.01},
	{"nonfinite10", 0.10},
	{"nonfinite50", 0.50},
	{"allinvalid", 1.0},
}

func numericBenchBadValue(rng *rand.Rand) float64 {
	switch rng.Intn(3) {
	case 0:
		return math.NaN()
	case 1:
		return math.Inf(1)
	default:
		return math.Inf(-1)
	}
}

func numericBenchSeries(badRate float64, seed int64) PathCandidate {
	rng := rand.New(rand.NewSource(seed))
	c := NewPathCandidate(benchPath(0))
	for i := 0; i < 8; i++ {
		v := float64(10 + i*2)
		if badRate > 0 && rng.Float64() < badRate {
			v = numericBenchBadValue(rng)
		}
		addMetric(&c, "m", v, numericBenchNow.Add(-time.Duration(8-i)*time.Second))
	}
	return c
}

func BenchmarkAggregateMetric(b *testing.B) {
	for _, dist := range numericBenchDists {
		c := numericBenchSeries(dist.bad, 1)
		b.Run(dist.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_ = aggregateMetric(c, "m", AggMean, numericBenchNow, time.Minute)
			}
		})
	}
}

func BenchmarkAggregateMetricLatest(b *testing.B) {
	for _, dist := range numericBenchDists {
		c := numericBenchSeries(dist.bad, 1)
		b.Run(dist.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_ = aggregateMetric(c, "m", AggLatest, numericBenchNow, time.Minute)
			}
		})
	}
}

func BenchmarkMetricConfidence(b *testing.B) {
	for _, dist := range numericBenchDists {
		c := numericBenchSeries(dist.bad, 1)
		b.Run(dist.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_, _ = metricConfidence(c, "m", numericBenchNow, time.Minute)
			}
		})
	}
}

func numericBenchRankItems(n int, badRate float64, seed int64) []evaluated {
	rng := rand.New(rand.NewSource(seed))
	keys := []string{"a", "b", "c"}
	items := make([]evaluated, n)
	for i := range items {
		rank := make([]RankValue, len(keys))
		metrics := make(map[string]RankValue, len(keys))
		for j, k := range keys {
			v := float64(rng.Intn(100))
			if badRate > 0 && rng.Float64() < badRate {
				v = numericBenchBadValue(rng)
			}
			rvv := RankValue{Metric: k, Value: v, Present: true}
			rank[j] = rvv
			metrics[k] = rvv
		}
		items[i] = evaluated{
			cand:    PathCandidate{Path: benchPath(i)},
			rank:    rank,
			metrics: metrics,
		}
	}
	return items
}

func numericBenchKeys() []RankKey {
	return []RankKey{
		{Metric: "a", Direction: LowerIsBetter},
		{Metric: "b", Direction: HigherIsBetter},
		{Metric: "c", Direction: LowerIsBetter},
	}
}

func BenchmarkCompareRank(b *testing.B) {
	keys := numericBenchKeys()
	for _, dist := range numericBenchDists {
		items := numericBenchRankItems(64, dist.bad, 2)
		b.Run(dist.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				for x := 0; x < len(items); x++ {
					for y := 0; y < len(items); y++ {
						_ = compareRank(items[x].rank, items[y].rank, keys)
					}
				}
			}
		})
	}
}

func BenchmarkSortEvaluated(b *testing.B) {
	keys := numericBenchKeys()
	for _, dist := range numericBenchDists {
		src := numericBenchRankItems(64, dist.bad, 2)
		b.Run(dist.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				items := append([]evaluated(nil), src...)
				sortEvaluated(items, keys)
			}
		})
	}
}

func BenchmarkAssignWeights(b *testing.B) {
	policy := WorkloadPolicy{WeightMetric: "w", WeightDirection: HigherIsBetter}
	for _, dist := range numericBenchDists {
		rng := rand.New(rand.NewSource(3))
		paths := make([]RankedPath, 16)
		for i := range paths {
			v := float64(1 + rng.Intn(100))
			if dist.bad > 0 && rng.Float64() < dist.bad {
				v = numericBenchBadValue(rng)
			}
			paths[i] = RankedPath{
				Path:    benchPath(i),
				Metrics: map[string]RankValue{"w": {Metric: "w", Value: v, Present: true}},
			}
		}
		b.Run(dist.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				clone := append([]RankedPath(nil), paths...)
				assignWeights(clone, policy)
			}
		})
	}
}

func BenchmarkRelativeGainLexicographic(b *testing.B) {
	keys := numericBenchKeys()
	for _, dist := range numericBenchDists {
		rng := rand.New(rand.NewSource(4))
		mk := func(id string) RankedPath {
			rk := make([]RankValue, len(keys))
			for j, k := range keys {
				v := float64(1 + rng.Intn(100))
				if dist.bad > 0 && rng.Float64() < dist.bad {
					v = numericBenchBadValue(rng)
				}
				rk[j] = RankValue{Metric: k.Metric, Value: v, Present: true}
			}
			return RankedPath{Path: benchPath(0), RankKey: rk}
		}
		best := mk("best")
		current := mk("current")
		b.Run(dist.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				_ = benchRelativeGain(best, current, keys)
			}
		})
	}
}

// benchRelativeGain adapts the relative-gain helper to a single return value
// so the same benchmark harness can run against the pre-change and post-change
// implementations (the post-change signature returns (gain, comparable)).
func benchRelativeGain(best, current RankedPath, keys []RankKey) float64 {
	g, _ := relativeGainLexicographic(best, current, keys)
	return g
}

func numericBenchEngine(b *testing.B) *DecisionEngine {
	b.Helper()
	reg := NewPolicyRegistry()
	policy := WorkloadPolicy{
		ID: "numeric-bench", Workload: numericWorkload, TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		Constraints: []Constraint{{Kind: ConstraintPresent, Metric: MetricLossRate}},
		RankKeys: []RankKey{
			{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
			{Metric: MetricLossRate, Direction: LowerIsBetter, Aggregation: AggMean},
		},
		WeightMetric: MetricThroughputDown, WeightDirection: HigherIsBetter,
	}
	if err := reg.Register(policy); err != nil {
		b.Fatal(err)
	}
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return numericBenchNow }
	eng, err := NewDecisionEngineChecked(reg, cfg)
	if err != nil {
		b.Fatal(err)
	}
	return eng
}

func numericBenchCandidates(n int, badRate float64, seed int64) []PathCandidate {
	rng := rand.New(rand.NewSource(seed))
	now := numericBenchNow
	cands := make([]PathCandidate, n)
	metrics := []string{MetricRTTp50, MetricLossRate, MetricJitter, MetricThroughputDown}
	for i := 0; i < n; i++ {
		c := NewPathCandidate(benchPath(i))
		for _, m := range metrics {
			v := float64(5 + rng.Intn(95))
			if badRate > 0 && rng.Float64() < badRate {
				v = numericBenchBadValue(rng)
			}
			addMetric(&c, m, v, now)
		}
		cands[i] = c
	}
	return cands
}

func BenchmarkDecisionEngineNonFinite(b *testing.B) {
	for _, dist := range numericBenchDists {
		cands := numericBenchCandidates(64, dist.bad, 5)
		b.Run(dist.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				eng := numericBenchEngine(b)
				if _, err := eng.Decide("t", numericWorkload, 1, cands); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
