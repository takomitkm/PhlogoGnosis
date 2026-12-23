package selection

import (
	"fmt"
	"math"
	"math/rand"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

// ---------------------------------------------------------------------------
// Deterministic synthetic data harness for Pareto experiments.
//
// Everything in this file is test-only: production code is untouched. The
// frozen Oracle (paretoFilterOriginal / dominatesOriginal) is a verbatim copy
// of the baseline pareto.go so experiments can compare against it even after
// production paretoFilter is optimized.
// ---------------------------------------------------------------------------

const (
	benchBaseSeed       int64 = 20261223
	benchPathPoolSize         = 4096
	benchDecideTarget         = "bench-target"
	benchDecideWorkload       = domain.Workload("bench_pareto_workload")
)

// paretoBenchSpec describes one synthetic dataset.
type paretoBenchSpec struct {
	N            int
	M            int
	Dist         string
	MissingRate  float64
	DirectionMix string // "lower", "higher", "mixed", "half"
	Business     bool   // use real metric names/scales from decision.go
	Seed         int64
}

// benchMetricSpec is a business-like metric derived from decision.go constants.
type benchMetricSpec struct {
	Name        string
	Direction   Direction
	Aggregation Aggregation
	Low         float64 // value when quality is worst (q=1 for lower, q=0 for higher)
	High        float64 // value when quality is best (q=0 for lower, q=1 for higher)
}

// benchBusinessMetrics returns 16 real contract metrics with realistic ranges.
// Directions and aggregations follow the built-in workload policies.
func benchBusinessMetrics() []benchMetricSpec {
	return []benchMetricSpec{
		{MetricRTTp50, LowerIsBetter, AggP50, 15, 220},
		{MetricLossRate, LowerIsBetter, AggMean, 0, 0.04},
		{MetricRTTp95, LowerIsBetter, AggP95, 25, 400},
		{MetricJitter, LowerIsBetter, AggMean, 0.5, 25},
		{MetricTTFBp95, LowerIsBetter, AggP95, 60, 1200},
		{MetricThroughputDown, HigherIsBetter, AggMean, 1e6, 40e6},
		{MetricThroughputUp, HigherIsBetter, AggMean, 0.2e6, 8e6},
		{MetricLossBurstMax, LowerIsBetter, AggMax, 1, 12},
		{MetricLossBurstMean, LowerIsBetter, AggMean, 0.2, 5},
		{MetricLossBurstCount, LowerIsBetter, AggMean, 0, 20},
		{MetricUDPRTTp50, LowerIsBetter, AggP50, 18, 200},
		{MetricUDPLossRate, LowerIsBetter, AggMean, 0, 0.04},
		{MetricUDPRTTp95, LowerIsBetter, AggP95, 30, 350},
		{MetricUDPJitter, LowerIsBetter, AggMean, 0.5, 20},
		{MetricUDPBurstMax, LowerIsBetter, AggMax, 1, 10},
		{MetricUDPBurstCount, LowerIsBetter, AggMean, 0, 15},
	}
}

// benchParetoOnlyMetrics are real metric names deliberately absent from the
// benchmark Decide policy's Constraints/RankKeys/WeightMetric. They expose the
// metric-aggregation gap: evaluate() only aggregates policy-listed metrics, so
// Pareto-only metrics are missing from ev.metrics before that bug is fixed.
func benchParetoOnlyMetrics() []benchMetricSpec {
	return []benchMetricSpec{
		{MetricLossRate, LowerIsBetter, AggMean, 0, 0.04},
		{MetricJitter, LowerIsBetter, AggMean, 0.5, 25},
		{MetricTTFBp95, LowerIsBetter, AggP95, 60, 1200},
		{MetricThroughputDown, HigherIsBetter, AggMean, 1e6, 40e6},
		{MetricThroughputUp, HigherIsBetter, AggMean, 0.2e6, 8e6},
		{MetricRTTp95, LowerIsBetter, AggP95, 25, 400},
		{MetricLossBurstMax, LowerIsBetter, AggMax, 1, 12},
		{MetricLossBurstMean, LowerIsBetter, AggMean, 0.2, 5},
		{MetricLossBurstCount, LowerIsBetter, AggMean, 0, 20},
		{MetricUDPRTTp50, LowerIsBetter, AggP50, 18, 200},
		{MetricUDPLossRate, LowerIsBetter, AggMean, 0, 0.04},
		{MetricUDPJitter, LowerIsBetter, AggMean, 0.5, 20},
		{MetricUDPBurstMax, LowerIsBetter, AggMax, 1, 10},
		{MetricUDPBurstMean, LowerIsBetter, AggMean, 0.2, 5},
		{MetricUDPBurstCount, LowerIsBetter, AggMean, 0, 15},
		{MetricUDPRTTp95, LowerIsBetter, AggP95, 30, 350},
	}
}

var benchDistributions = []string{
	"correlated", "anti-correlated", "random", "sorted",
	"partially-sorted", "duplicate", "chain",
}

var benchMissingRates = []float64{0, 0.01, 0.05, 0.10, 0.25, 0.50}

var benchDimensions = []int{2, 3, 4, 8, 16}

var benchDirectionMixes = []string{"lower", "higher", "mixed", "half"}

func benchShort() bool {
	return testing.Short() || os.Getenv("PARETO_BENCH_SHORT") != ""
}

// benchPRNG returns a deterministic PRNG for one fixed-seed experiment.
func benchPRNG(seed int64) *rand.Rand {
	return rand.New(rand.NewSource(seed))
}

func benchSpec(n, m int, dist string, missing float64, dirMix string, business bool) paretoBenchSpec {
	h := benchBaseSeed
	h = h*31 + int64(n)
	h = h*31 + int64(m)
	for _, r := range dist {
		h = h*31 + int64(r)
	}
	h = h*31 + int64(math.Round(missing*1000))
	for _, r := range dirMix {
		h = h*31 + int64(r)
	}
	if business {
		h = h*31 + 1
	}
	return paretoBenchSpec{
		N: n, M: m, Dist: dist, MissingRate: missing,
		DirectionMix: dirMix, Business: business, Seed: h,
	}
}

func benchName(spec paretoBenchSpec) string {
	name := fmt.Sprintf("n%d_m%d_%s_miss%03d_%s", spec.N, spec.M, spec.Dist,
		int(math.Round(spec.MissingRate*100)), spec.DirectionMix)
	if spec.Business {
		name += "_biz"
	}
	return name
}

// benchPathPool builds valid domain.PathInstance values once. Each entry has a
// distinct structural fingerprint and therefore a distinct domain.PathID.
var benchPathPool = sync.OnceValue(func() []domain.PathInstance {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	hop, err := domain.NewHop(domain.HopExit, domain.HopDescriptor{
		Protocol:    domain.ProtocolTrojan,
		Endpoint:    domain.Endpoint{Host: "exit.example", Port: 443},
		IdentityKey: "bench-identity-key",
	}, "", "")
	if err != nil {
		panic(err)
	}
	out := make([]domain.PathInstance, benchPathPoolSize)
	for i := range out {
		tpl := domain.PathTemplate{
			ID:        "bench-tpl",
			Name:      fmt.Sprintf("bench-path-%04d", i),
			Entry:     domain.EntryInterface{Kind: domain.EntryKindInterface, Name: fmt.Sprintf("eth%d", i)},
			Hops:      []domain.Hop{hop},
			Transport: domain.Transport{Kind: "tcp"},
		}
		p, err := domain.NewPathInstance(tpl, domain.TargetScope{
			Kind: domain.TargetEndpoint, Endpoint: &domain.Endpoint{Host: "target.example", Port: 443},
		}, nil, "bench-ref", 1, now)
		if err != nil {
			panic(err)
		}
		out[i] = p
	}
	return out
})

// benchPath returns a distinct valid path for index i (wrapping at pool size).
func benchPath(i int) domain.PathInstance {
	pool := benchPathPool()
	return pool[((i%len(pool))+len(pool))%len(pool)]
}

func benchDirections(m int, mix string) []Direction {
	out := make([]Direction, m)
	for j := range out {
		switch mix {
		case "higher":
			out[j] = HigherIsBetter
		case "mixed":
			if j%2 == 1 {
				out[j] = HigherIsBetter
			} else {
				out[j] = LowerIsBetter
			}
		case "half":
			if j >= m/2 {
				out[j] = HigherIsBetter
			} else {
				out[j] = LowerIsBetter
			}
		default:
			out[j] = LowerIsBetter
		}
	}
	return out
}

func benchParetoMetrics(spec paretoBenchSpec) ([]ParetoMetric, []benchMetricSpec) {
	if spec.Business {
		cat := benchBusinessMetrics()[:spec.M]
		out := make([]ParetoMetric, len(cat))
		for j, s := range cat {
			out[j] = ParetoMetric{Metric: s.Name, Direction: s.Direction}
		}
		return out, cat
	}
	dirs := benchDirections(spec.M, spec.DirectionMix)
	out := make([]ParetoMetric, spec.M)
	for j := range out {
		out[j] = ParetoMetric{Metric: fmt.Sprintf("bench.m%d", j), Direction: dirs[j]}
	}
	return out, nil
}

func benchClamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// benchQuality produces normalized quality coordinates (lower = better) and a
// present flag per (item, dimension). All randomness flows through the seeded
// PRNG, so identical specs always produce byte-identical datasets.
func benchQuality(spec paretoBenchSpec, rng *rand.Rand) ([][]float64, [][]bool) {
	n, m := spec.N, spec.M
	q := make([][]float64, n)
	present := make([][]bool, n)
	var pool [][]float64
	if spec.Dist == "duplicate" {
		k := 8
		if n < k {
			k = n
		}
		pool = make([][]float64, k)
		for i := range pool {
			pool[i] = make([]float64, m)
			for j := range pool[i] {
				pool[i][j] = rng.Float64()
			}
		}
	}
	block := max(4, n/8)
	blocks := max(1, (n+block-1)/block)
	for i := 0; i < n; i++ {
		q[i] = make([]float64, m)
		present[i] = make([]bool, m)
		t := float64(i) / float64(max(1, n))
		base := rng.Float64()
		for j := 0; j < m; j++ {
			var v float64
			switch spec.Dist {
			case "correlated":
				v = benchClamp01(base + 0.06*(rng.Float64()-0.5))
			case "anti-correlated":
				if j%2 == 0 {
					v = base
				} else {
					v = 1 - base
				}
				v = benchClamp01(v + 0.02*(rng.Float64()-0.5))
			case "random":
				v = rng.Float64()
			case "sorted":
				v = benchClamp01(float64(i)/float64(max(1, n-1)) + 0.001*float64(j))
			case "partially-sorted":
				v = benchClamp01(0.60*float64(i%block)/float64(block) +
					0.30*rng.Float64() + 0.10*float64(i/block)/float64(blocks))
			case "duplicate":
				v = pool[i%len(pool)][j]
			case "chain":
				v = math.Mod(t+float64(j)/float64(m), 1.0)
			default:
				v = rng.Float64()
			}
			q[i][j] = v
			present[i][j] = rng.Float64() >= spec.MissingRate
		}
	}
	return q, present
}

func benchRawValue(j int, q float64, dir Direction, cat []benchMetricSpec) float64 {
	if cat != nil {
		s := cat[j]
		span := s.High - s.Low
		if s.Direction == HigherIsBetter {
			return s.High - span*q
		}
		return s.Low + span*q
	}
	if dir == HigherIsBetter {
		return 1 - q
	}
	return q
}

// benchEvaluated constructs one evaluated item with a real domain.PathID on
// cand.Path.ID; usable from both tests and benchmarks without *testing.T.
func benchEvaluated(i int, metrics []ParetoMetric, q []float64, present []bool, cat []benchMetricSpec, now time.Time) evaluated {
	values := make(map[string]RankValue, len(metrics))
	rank := make([]RankValue, 0, len(metrics))
	for j, pm := range metrics {
		rv := RankValue{
			Metric:      pm.Metric,
			Direction:   pm.Direction,
			Aggregation: AggP50,
			Value:       benchRawValue(j, q[j], pm.Direction, cat),
			Present:     present[j],
			State:       domain.MetricUnknown,
			At:          now,
		}
		if present[j] {
			rv.State = domain.MetricMeasured
		}
		values[pm.Metric] = rv
		rank = append(rank, rv)
	}
	return evaluated{
		cand:       NewPathCandidate(benchPath(i)),
		rank:       rank,
		metrics:    values,
		confidence: 1,
		freshness:  0,
	}
}

// buildEvaluated creates the full synthetic []evaluated dataset plus the
// ParetoMetric configuration for a spec.
func buildEvaluated(spec paretoBenchSpec, now time.Time) ([]evaluated, []ParetoMetric) {
	metrics, cat := benchParetoMetrics(spec)
	q, present := benchQuality(spec, benchPRNG(spec.Seed))
	items := make([]evaluated, spec.N)
	for i := 0; i < spec.N; i++ {
		items[i] = benchEvaluated(i, metrics, q[i], present[i], cat, now)
	}
	return items, metrics
}

func benchAddObservation(c *PathCandidate, metric string, value float64, present bool, at time.Time) {
	prov := domain.Provenance{
		PathID: c.Path.ID, Source: domain.SourceActiveProbe,
		Observer: "bench", Scope: domain.ScopePathEndToEnd,
	}
	if !present {
		c.AddObservation(domain.NewUnknownObservation(metric, at, prov, "not measured"))
		return
	}
	c.AddObservation(domain.NewMeasuredObservation(metric, value, "unit", at, prov))
}

// buildCandidates creates []PathCandidate with both policy-listed metrics and
// Pareto-only metrics as fresh observation series, ready for Decide().
func buildCandidates(spec paretoBenchSpec, now time.Time) ([]PathCandidate, []ParetoMetric, []RankKey) {
	q, present := benchQuality(spec, benchPRNG(spec.Seed))
	cat := benchParetoOnlyMetrics()[:spec.M]
	metrics := make([]ParetoMetric, len(cat))
	for j, s := range cat {
		metrics[j] = ParetoMetric{Metric: s.Name, Direction: s.Direction}
	}
	keys := []RankKey{{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50}}
	cands := make([]PathCandidate, spec.N)
	for i := 0; i < spec.N; i++ {
		c := NewPathCandidate(benchPath(i))
		// Policy key uses the first quality coordinate, scaled to realistic RTT ms.
		benchAddObservation(&c, MetricRTTp50, 10+200*q[i][0], present[i][0], now)
		for j, s := range cat {
			benchAddObservation(&c, s.Name, benchRawValue(j, q[i][j], s.Direction, cat), present[i][j], now)
		}
		cands[i] = c
	}
	return cands, metrics, keys
}

// ---------------------------------------------------------------------------
// Frozen baseline Oracle (verbatim copy of selection/pareto.go).
// Do not modify: it stays frozen as the reference implementation.
// ---------------------------------------------------------------------------

func benchSpecFor(metrics []ParetoMetric) paretoSpec {
	spec := paretoSpec{metrics: metrics, sign: make([]float64, len(metrics))}
	for i, m := range metrics {
		if m.Direction == HigherIsBetter {
			spec.sign[i] = -1
		} else {
			spec.sign[i] = 1
		}
	}
	return spec
}

// paretoFilterOriginalSpec adapts the frozen pairwise Oracle to the shared
// decideWithPareto pipeline signature (benchmark reference only).
func paretoFilterOriginalSpec(items []evaluated, spec paretoSpec) ([]evaluated, []ExcludedPath) {
	return paretoFilterOriginal(items, spec.metrics)
}

func paretoFilterOriginal(items []evaluated, metrics []ParetoMetric) ([]evaluated, []ExcludedPath) {
	if len(items) < 2 || len(metrics) == 0 {
		return items, nil
	}
	dominatedBy := make([][]domain.PathID, len(items))
	for i := range items {
		for j := range items {
			if i == j {
				continue
			}
			if dominatesOriginal(items[j], items[i], metrics) {
				dominatedBy[i] = append(dominatedBy[i], items[j].cand.Path.ID)
			}
		}
	}
	kept := make([]evaluated, 0, len(items))
	var excluded []ExcludedPath
	for i, item := range items {
		if len(dominatedBy[i]) > 0 {
			reasons := make([]string, 0, len(dominatedBy[i]))
			for _, id := range dominatedBy[i] {
				reasons = append(reasons, "dominated by path "+string(id)+" on the configured Pareto metrics")
			}
			excluded = append(excluded, ExcludedPath{
				PathID:      item.cand.Path.ID,
				DisplayName: item.cand.Path.DisplayName,
				Reasons:     reasons,
			})
			continue
		}
		kept = append(kept, item)
	}
	if len(kept) == 0 {
		return items, nil
	}
	return kept, excluded
}

func dominatesOriginal(a, b evaluated, metrics []ParetoMetric) bool {
	strict := false
	for _, metric := range metrics {
		av, aok := a.metrics[metric.Metric]
		bv, bok := b.metrics[metric.Metric]
		if !aok || !bok || !av.Present || !bv.Present {
			return false
		}
		switch metric.Direction {
		case LowerIsBetter:
			if av.Value > bv.Value {
				return false
			}
			if av.Value < bv.Value {
				strict = true
			}
		case HigherIsBetter:
			if av.Value < bv.Value {
				return false
			}
			if av.Value > bv.Value {
				strict = true
			}
		default:
			return false
		}
	}
	return strict
}

// paretoFilterOriginalCounted is the instrumented Oracle: it mirrors
// paretoFilterOriginal while counting pair dominates() calls and per-dimension
// metric comparisons in local variables, without touching production code.
func paretoFilterOriginalCounted(items []evaluated, metrics []ParetoMetric) ([]evaluated, []ExcludedPath, int, int) {
	if len(items) < 2 || len(metrics) == 0 {
		return items, nil, 0, 0
	}
	pairComparisons, metricComparisons := 0, 0
	dominatedBy := make([][]domain.PathID, len(items))
	for i := range items {
		for j := range items {
			if i == j {
				continue
			}
			pairComparisons++
			if dominatesOriginalCounted(items[j], items[i], metrics, &metricComparisons) {
				dominatedBy[i] = append(dominatedBy[i], items[j].cand.Path.ID)
			}
		}
	}
	kept := make([]evaluated, 0, len(items))
	var excluded []ExcludedPath
	for i, item := range items {
		if len(dominatedBy[i]) > 0 {
			reasons := make([]string, 0, len(dominatedBy[i]))
			for _, id := range dominatedBy[i] {
				reasons = append(reasons, "dominated by path "+string(id)+" on the configured Pareto metrics")
			}
			excluded = append(excluded, ExcludedPath{
				PathID:      item.cand.Path.ID,
				DisplayName: item.cand.Path.DisplayName,
				Reasons:     reasons,
			})
			continue
		}
		kept = append(kept, item)
	}
	if len(kept) == 0 {
		return items, nil, pairComparisons, metricComparisons
	}
	return kept, excluded, pairComparisons, metricComparisons
}

func dominatesOriginalCounted(a, b evaluated, metrics []ParetoMetric, metricComparisons *int) bool {
	strict := false
	for _, metric := range metrics {
		(*metricComparisons)++
		av, aok := a.metrics[metric.Metric]
		bv, bok := b.metrics[metric.Metric]
		if !aok || !bok || !av.Present || !bv.Present {
			return false
		}
		switch metric.Direction {
		case LowerIsBetter:
			if av.Value > bv.Value {
				return false
			}
			if av.Value < bv.Value {
				strict = true
			}
		case HigherIsBetter:
			if av.Value < bv.Value {
				return false
			}
			if av.Value > bv.Value {
				strict = true
			}
		default:
			return false
		}
	}
	return strict
}

// reportParetoShape exposes front size and comparison counts through
// b.ReportMetric. Call after b.StopTimer() so both the instrumented Oracle
// overhead and the reported metrics stay out of the measured ns/op.
type paretoShape struct {
	frontSize         float64
	dominatesCalls    float64
	metricComparisons float64
}

var benchShapeCache sync.Map // paretoBenchSpec -> paretoShape

func computeParetoShape(spec paretoBenchSpec, items []evaluated, metrics []ParetoMetric) paretoShape {
	if v, ok := benchShapeCache.Load(spec); ok {
		return v.(paretoShape)
	}
	kept, _, pairs, cmps := paretoFilterOriginalCounted(items, metrics)
	shape := paretoShape{
		frontSize:         float64(len(kept)),
		dominatesCalls:    float64(pairs),
		metricComparisons: float64(cmps),
	}
	benchShapeCache.Store(spec, shape)
	return shape
}

func reportParetoShape(b *testing.B, spec paretoBenchSpec, items []evaluated, metrics []ParetoMetric) {
	shape := computeParetoShape(spec, items, metrics)
	b.ReportMetric(shape.frontSize, "front-size")
	b.ReportMetric(shape.dominatesCalls, "dominates/op")
	b.ReportMetric(shape.metricComparisons, "metric-cmp/op")
}

// ---------------------------------------------------------------------------
// Benchmarks
// ---------------------------------------------------------------------------

// fairParetoSpecs returns the exact same deterministic cases for both the
// frozen pairwise Oracle and the production incremental skyline, so every
// Original/Optimized comparison shares n, m, distribution, missing rate,
// directions, seed, input order and []evaluated contents.
func fairParetoSpecs() []paretoBenchSpec {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	_ = now
	specs := make([]paretoBenchSpec, 0, 64)
	add := func(n, m int, dist string, miss float64, dirMix string, business bool) {
		s := benchSpec(n, m, dist, miss, dirMix, business)
		if benchShort() && n > 256 {
			return
		}
		specs = append(specs, s)
	}
	// Required comparison matrix: n = 16, 64, 256, 1024 (4096 handled separately below).
	for _, n := range []int{16, 64, 256, 1024} {
		for _, m := range []int{2, 4, 8} {
			add(n, m, "correlated", 0, "mixed", false)
			add(n, m, "random", 0, "mixed", false)
			add(n, m, "anti-correlated", 0, "mixed", false)
		}
	}
	// Dimension sweep at fixed n/miss/dir (skip 256/m4 already covered by n sweep).
	for _, m := range []int{2, 3, 8, 16} {
		add(256, m, "random", 0, "lower", false)
	}
	// Missing-rate sweep at fixed n/m/dist/dir (miss=0 covered by n sweep).
	for _, miss := range []float64{0.01, 0.05, 0.10, 0.25, 0.50} {
		add(256, 4, "random", miss, "lower", false)
	}
	// Sorted / partially-sorted / duplicate / chain at fixed n/m.
	for _, dist := range []string{"sorted", "partially-sorted", "duplicate", "chain"} {
		add(256, 4, dist, 0, "mixed", false)
	}
	// Business-like real metric names and scales.
	for _, n := range []int{64, 256, 1024} {
		for _, m := range []int{2, 4, 8} {
			add(n, m, "partially-sorted", 0.05, "lower", true)
		}
	}
	return specs
}

func runParetoBench(b *testing.B, fn func([]evaluated, []ParetoMetric)) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	specs := fairParetoSpecs()
	if strings.HasPrefix(b.Name(), "BenchmarkParetoLarge") {
		// Large-n benchmarks measure ONLY the 4096-case matrix, identically for
		// Original and Optimized; they are kept separate from the strict speedup
		// matrix because the pairwise Oracle takes seconds per operation here.
		specs = nil
		if !benchShort() {
			for _, dist := range []string{"correlated", "random", "anti-correlated"} {
				specs = append(specs, benchSpec(4096, 4, dist, 0, "mixed", false))
			}
		}
	}
	for _, spec := range specs {
		spec := spec
		b.Run(benchName(spec), func(b *testing.B) {
			items, metrics := buildEvaluated(spec, now)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				fn(items, metrics)
			}
			b.StopTimer()
			reportParetoShape(b, spec, items, metrics)
		})
	}
}

// BenchmarkParetoOriginalFilter measures the frozen pairwise Oracle on the
// exact same cases as BenchmarkParetoFilter.
func BenchmarkParetoOriginalFilter(b *testing.B) {
	runParetoBench(b, func(items []evaluated, metrics []ParetoMetric) {
		_, _ = paretoFilterOriginal(items, metrics)
	})
}

// BenchmarkParetoFilter measures the production incremental skyline on the
// exact same cases as BenchmarkParetoOriginalFilter.
func BenchmarkParetoFilter(b *testing.B) {
	runParetoBench(b, func(items []evaluated, metrics []ParetoMetric) {
		_, _ = paretoFilter(items, benchSpecFor(metrics))
	})
}

// BenchmarkParetoLargeOriginal / BenchmarkParetoLargeOptimized report isolated
// large-n (4096) timings for the same spec. These benchmarks are deliberately
// separate from the strict speedup matrix because the pairwise Oracle takes
// seconds per operation at n=4096.
func BenchmarkParetoLargeOriginal(b *testing.B) {
	runParetoBench(b, func(items []evaluated, metrics []ParetoMetric) {
		_, _ = paretoFilterOriginal(items, metrics)
	})
}

func BenchmarkParetoLargeOptimized(b *testing.B) {
	runParetoBench(b, func(items []evaluated, metrics []ParetoMetric) {
		_, _ = paretoFilter(items, benchSpecFor(metrics))
	})
}

func benchPolicyRegistry() *PolicyRegistry {
	reg := NewPolicyRegistry()
	policy := WorkloadPolicy{
		ID: "bench-pareto-v1", Workload: benchDecideWorkload, TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		Constraints: []Constraint{{Kind: ConstraintPresent, Metric: MetricRTTp50}},
		RankKeys:    []RankKey{{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50}},
		// Empty WeightMetric => evaluate() only aggregates MetricRTTp50. All
		// configured Pareto metrics are Pareto-only and thus missing in ev.metrics.
		WeightMetric: "",
	}
	if err := reg.Register(policy); err != nil {
		panic(err)
	}
	return reg
}

func benchDecideEngine(now time.Time, pareto []ParetoMetric) *DecisionEngine {
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.Pareto = &ParetoConfig{Enabled: true, Metrics: pareto}
	eng, err := NewDecisionEngineChecked(benchPolicyRegistry(), cfg)
	if err != nil {
		panic(err)
	}
	return eng
}

// benchIdealEvaluated builds evaluated items with the full Pareto metric map so
// reportParetoShape can expose the expected front size independently of the
// aggregation gap under test.
func benchIdealEvaluated(cands []PathCandidate, metrics []ParetoMetric, keys []RankKey, now time.Time) []evaluated {
	cat := benchParetoOnlyMetrics()
	items := make([]evaluated, len(cands))
	for i, cand := range cands {
		ev := evaluated{cand: cand, metrics: map[string]RankValue{}, confidence: 1}
		for _, key := range keys {
			rv := aggregateMetric(cand, key.Metric, key.Aggregation, now, time.Minute)
			ev.rank = append(ev.rank, rv)
			ev.metrics[rv.Metric] = rv
		}
		for j, pm := range metrics {
			agg := cat[j].Aggregation
			rv := aggregateMetric(cand, pm.Metric, agg, now, time.Minute)
			ev.metrics[pm.Metric] = rv
		}
		items[i] = ev
	}
	return items
}

// decideFairSpecs returns identical deterministic cases for both the
// pairwise Oracle baseline and the production skyline in the full Decide
// pipeline. Both perform the same Pareto-only metric aggregation, confidence,
// sort, hysteresis and output construction; only the Pareto algorithm differs.
func decideFairSpecs() []paretoBenchSpec {
	specs := make([]paretoBenchSpec, 0, 32)
	add := func(n, m int, dist string, miss float64) {
		s := benchSpec(n, m, dist, miss, "lower", true)
		if benchShort() && n > 256 {
			return
		}
		specs = append(specs, s)
	}
	for _, n := range []int{16, 64, 256, 1024} {
		for _, dist := range []string{"random", "anti-correlated", "correlated"} {
			add(n, 4, dist, 0)
		}
	}
	for _, miss := range []float64{0.05, 0.25} {
		add(256, 4, "random", miss)
	}
	for _, m := range []int{2, 8, 16} {
		add(256, m, "anti-correlated", 0)
	}
	return specs
}

func runDecideBench(b *testing.B, filter paretoFilterFunc) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	for _, spec := range decideFairSpecs() {
		spec := spec
		b.Run(benchName(spec), func(b *testing.B) {
			cands, pareto, keys := buildCandidates(spec, now)
			eng := benchDecideEngine(now, pareto)
			// Validate baseline equivalence once (outside timed region).
			recOpt, err := eng.Decide(benchDecideTarget, benchDecideWorkload, 1, cands)
			if err != nil {
				b.Fatal(err)
			}
			recBase, err := eng.decideWithPareto(benchDecideTarget, benchDecideWorkload, 1, cands, filter)
			if err != nil {
				b.Fatal(err)
			}
			if len(recOpt.Excluded) != len(recBase.Excluded) || len(recOpt.Ranked) != len(recBase.Ranked) ||
				(recOpt.Selected == nil) != (recBase.Selected == nil) ||
				(recOpt.Selected != nil && recOpt.Selected.Path.ID != recBase.Selected.Path.ID) {
				b.Fatalf("baseline/output mismatch: excluded %d vs %d, ranked %d vs %d",
					len(recOpt.Excluded), len(recBase.Excluded), len(recOpt.Ranked), len(recBase.Ranked))
			}
			ideal := benchIdealEvaluated(cands, pareto, keys, now)
			b.ResetTimer()
			var excludedTotal, rankedTotal float64
			for i := 0; i < b.N; i++ {
				rec, err := eng.decideWithPareto(benchDecideTarget, benchDecideWorkload, 1, cands, filter)
				if err != nil {
					b.Fatal(err)
				}
				excludedTotal += float64(len(rec.Excluded))
				rankedTotal += float64(len(rec.Ranked))
			}
			b.StopTimer()
			reportParetoShape(b, spec, ideal, pareto)
			b.ReportMetric(excludedTotal/float64(b.N), "excluded")
			b.ReportMetric(rankedTotal/float64(b.N), "ranked")
		})
	}
}

// BenchmarkDecideParetoOriginal uses the frozen pairwise Pareto algorithm with
// the exact same full DecisionEngine pipeline as BenchmarkDecidePareto.
func BenchmarkDecideParetoOriginal(b *testing.B) {
	runDecideBench(b, paretoFilterOriginalSpec)
}

// BenchmarkDecidePareto uses the production incremental skyline on the exact
// same full DecisionEngine pipeline and inputs as BenchmarkDecideParetoOriginal.
func BenchmarkDecidePareto(b *testing.B) {
	runDecideBench(b, paretoFilter)
}

// benchAggregateParetoSort runs the aggregation + lexicographic sort + Pareto
// pipeline with the provided Pareto implementation (benchmark reference only).
func benchAggregateParetoSort(cands []PathCandidate, keys []RankKey, metrics []ParetoMetric, now time.Time, filter paretoFilterFunc) {
	cat := benchParetoOnlyMetrics()
	items := make([]evaluated, 0, len(cands))
	for _, cand := range cands {
		ev := evaluated{cand: cand, metrics: make(map[string]RankValue, len(keys)+len(metrics)), confidence: 1}
		for _, key := range keys {
			rv := aggregateMetric(cand, key.Metric, key.Aggregation, now, time.Minute)
			ev.rank = append(ev.rank, rv)
			ev.metrics[rv.Metric] = rv
		}
		for j, pm := range metrics {
			rv := aggregateMetric(cand, pm.Metric, cat[j].Aggregation, now, time.Minute)
			ev.metrics[pm.Metric] = rv
		}
		items = append(items, ev)
	}
	sortEvaluated(items, keys)
	items, _ = filter(items, benchSpecFor(metrics))
	sortEvaluated(items, keys)
	_ = items
}

func aggregateFairSpecs() []paretoBenchSpec {
	specs := make([]paretoBenchSpec, 0, 24)
	for _, n := range []int{16, 64, 256, 1024} {
		for _, m := range []int{2, 4, 8} {
			s := benchSpec(n, m, "random", 0, "lower", true)
			if benchShort() && n > 256 {
				continue
			}
			specs = append(specs, s)
		}
	}
	return specs
}

func runAggregateBench(b *testing.B, filter paretoFilterFunc) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	for _, spec := range aggregateFairSpecs() {
		spec := spec
		b.Run(benchName(spec), func(b *testing.B) {
			cands, metrics, keys := buildCandidates(spec, now)
			ideal := benchIdealEvaluated(cands, metrics, keys, now)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchAggregateParetoSort(cands, keys, metrics, now, filter)
			}
			b.StopTimer()
			reportParetoShape(b, spec, ideal, metrics)
		})
	}
}

// BenchmarkAggregatePlusParetoPlusSortOriginal uses the frozen pairwise Oracle.
func BenchmarkAggregatePlusParetoPlusSortOriginal(b *testing.B) {
	runAggregateBench(b, paretoFilterOriginalSpec)
}

// BenchmarkAggregatePlusParetoPlusSort uses the production skyline.
func BenchmarkAggregatePlusParetoPlusSort(b *testing.B) {
	runAggregateBench(b, paretoFilter)
}

// ---------------------------------------------------------------------------
// Harness sanity checks (run with normal `go test ./selection`).
// ---------------------------------------------------------------------------

func TestParetoBenchHarnessSanity(t *testing.T) {
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	spec := benchSpec(32, 4, "mixed", 0.10, "mixed", true)
	spec.Dist = "random"
	a, ma := buildEvaluated(spec, now)
	b, mb := buildEvaluated(spec, now)
	if len(a) != 32 || len(ma) != 4 || len(b) != 32 || len(mb) != 4 {
		t.Fatalf("unexpected dataset size: %d/%d", len(a), len(ma))
	}
	for i := range a {
		if a[i].cand.Path.ID != b[i].cand.Path.ID {
			t.Fatalf("non-deterministic path id at %d", i)
		}
		if err := a[i].cand.Path.Validate(); err != nil {
			t.Fatalf("synthetic path invalid: %v", err)
		}
		for j, pm := range ma {
			if a[i].metrics[pm.Metric] != b[i].metrics[pm.Metric] {
				t.Fatalf("non-deterministic metric at (%d,%d)", i, j)
			}
		}
	}
	keptA, exA := paretoFilter(a, benchSpecFor(ma))
	keptB, exB := paretoFilterOriginal(b, mb)
	keptC, exC, pairs, cmps := paretoFilterOriginalCounted(b, mb)
	if len(keptA) != len(keptB) || len(keptA) != len(keptC) {
		t.Fatalf("oracle mismatch: kept %d/%d/%d", len(keptA), len(keptB), len(keptC))
	}
	if len(exA) != len(exB) || len(exA) != len(exC) {
		t.Fatalf("oracle exclusion mismatch: %d/%d/%d", len(exA), len(exB), len(exC))
	}
	for i := range keptA {
		if keptA[i].cand.Path.ID != keptB[i].cand.Path.ID || keptA[i].cand.Path.ID != keptC[i].cand.Path.ID {
			t.Fatalf("oracle kept order mismatch at %d", i)
		}
	}
	for i := range exA {
		if exA[i].PathID != exB[i].PathID || exA[i].PathID != exC[i].PathID {
			t.Fatalf("oracle excluded order mismatch at %d", i)
		}
	}
	if pairs != 32*31 || cmps == 0 {
		t.Fatalf("unexpected comparison counts: pairs=%d cmps=%d", pairs, cmps)
	}
	cands, pareto, keys := buildCandidates(benchSpec(16, 4, "random", 0.05, "lower", true), now)
	if len(cands) != 16 || len(pareto) != 4 || len(keys) != 1 {
		t.Fatalf("unexpected candidate dataset: %d/%d/%d", len(cands), len(pareto), len(keys))
	}
	for _, c := range cands {
		if err := c.Path.Validate(); err != nil {
			t.Fatalf("candidate path invalid: %v", err)
		}
	}
	eng := benchDecideEngine(now, pareto)
	rec, err := eng.Decide(benchDecideTarget, benchDecideWorkload, 1, cands)
	if err != nil || rec.Selected == nil {
		t.Fatalf("Decide failed: err=%v rec=%+v", err, rec)
	}
	// Verify Pareto-only metrics are aggregated for dominance without entering
	// confidence, ranking, or missing-metric reporting.
	policy, _ := eng.policies.Get(benchDecideWorkload)
	ev := eng.evaluate(cands[0], policy, 1, now, policy.MaxAge)
	policyMetrics := map[string]bool{}
	for _, c := range policy.Constraints {
		policyMetrics[c.Metric] = true
	}
	for _, k := range policy.RankKeys {
		policyMetrics[k.Metric] = true
	}
	if policy.WeightMetric != "" {
		policyMetrics[policy.WeightMetric] = true
	}
	for _, pm := range pareto {
		_, ok := ev.metrics[pm.Metric]
		if !ok {
			t.Fatalf("expected Pareto-only metric %q to be aggregated", pm.Metric)
		}
		if !policyMetrics[pm.Metric] {
			c, found := metricConfidence(cands[0], pm.Metric, now, policy.MaxAge)
			if found && c < 1 && c < ev.confidence {
				t.Fatalf("Pareto-only metric %q affected confidence", pm.Metric)
			}
		}
	}
	if len(rec.MissingMetrics) != 0 {
		t.Fatalf("Pareto-only metrics must not appear in MissingMetrics: %v", rec.MissingMetrics)
	}
	// Verify fair Decide baseline performs the same functional work as Decide().
	recBase, err := eng.decideWithPareto(benchDecideTarget, benchDecideWorkload, 1, cands, paretoFilterOriginalSpec)
	if err != nil {
		t.Fatalf("fair Decide baseline failed: %v", err)
	}
	if len(rec.Excluded) != len(recBase.Excluded) || len(rec.Ranked) != len(recBase.Ranked) {
		t.Fatalf("fair Decide baseline mismatch: excluded %d vs %d, ranked %d vs %d",
			len(rec.Excluded), len(recBase.Excluded), len(rec.Ranked), len(recBase.Ranked))
	}
	if (rec.Selected == nil) != (recBase.Selected == nil) ||
		(rec.Selected != nil && rec.Selected.Path.ID != recBase.Selected.Path.ID) {
		t.Fatal("fair Decide baseline selected different path")
	}
	baseSet := map[domain.PathID]bool{}
	for _, ex := range recBase.Excluded {
		baseSet[ex.PathID] = true
	}
	for _, ex := range rec.Excluded {
		if !baseSet[ex.PathID] {
			t.Fatalf("fair Decide baseline excluded set mismatch: %s", ex.PathID)
		}
	}
	// Verify benchmark data generation is deterministic and PathIDs unique.
	c2, p2, k2 := buildCandidates(benchSpec(16, 4, "random", 0.05, "lower", true), now)
	if len(p2) != len(pareto) || len(k2) != len(keys) {
		t.Fatal("non-deterministic candidate spec")
	}
	seen := map[domain.PathID]bool{}
	for i := range cands {
		if cands[i].Path.ID != c2[i].Path.ID {
			t.Fatalf("non-deterministic PathID at %d", i)
		}
		if seen[c2[i].Path.ID] {
			t.Fatalf("duplicate PathID at %d", i)
		}
		seen[c2[i].Path.ID] = true
	}
	// Verify both Original and Optimized filter paths produce identical sets on
	// the same []evaluated input (single witness contract aside).
	items, pm := buildEvaluated(spec, now)
	ko, exo := paretoFilterOriginal(items, pm)
	kn, exn := paretoFilter(items, benchSpecFor(pm))
	if len(ko) != len(kn) || len(exo) != len(exn) {
		t.Fatalf("Original/Optimized filter mismatch: kept %d/%d excluded %d/%d", len(ko), len(kn), len(exo), len(exn))
	}
	sortEvaluated(nil, keys)
}

// TestFairBenchmarkConfigurations verifies that Original and Optimized
// benchmark harnesses share identical input specs and that Pareto-only metrics
// are aggregated on both sides of the Decide baseline.
func TestFairBenchmarkConfigurations(t *testing.T) {
	fSpecs := fairParetoSpecs()
	dSpecs := decideFairSpecs()
	aSpecs := aggregateFairSpecs()
	if len(fSpecs) == 0 || len(dSpecs) == 0 || len(aSpecs) == 0 {
		t.Fatal("empty benchmark spec matrix")
	}
	seen := map[string]bool{}
	for _, s := range fSpecs {
		name := benchName(s)
		if seen[name] {
			t.Fatalf("duplicate filter benchmark case: %s", name)
		}
		seen[name] = true
	}
	now := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	for _, s := range []paretoBenchSpec{
		fSpecs[0], fSpecs[len(fSpecs)/2], dSpecs[0], aSpecs[0],
	} {
		i1, m1 := buildEvaluated(s, now)
		i2, m2 := buildEvaluated(s, now)
		if len(i1) != len(i2) || len(m1) != len(m2) {
			t.Fatal("non-deterministic evaluated input")
		}
		for j := range i1 {
			if i1[j].cand.Path.ID != i2[j].cand.Path.ID {
				t.Fatal("non-deterministic PathID")
			}
			for k := range m1 {
				if i1[j].metrics[m1[k].Metric] != i2[j].metrics[m2[k].Metric] {
					t.Fatal("non-deterministic metric")
				}
			}
		}
	}
	// Pareto-only aggregation must be present in both Decide paths.
	s := dSpecs[0]
	cands, pareto, _ := buildCandidates(s, now)
	eng := benchDecideEngine(now, pareto)
	policy, _ := eng.policies.Get(benchDecideWorkload)
	ev := eng.evaluate(cands[0], policy, 1, now, policy.MaxAge)
	for _, pm := range pareto {
		if rv, ok := ev.metrics[pm.Metric]; !ok || !rv.Present {
			t.Fatalf("Pareto-only metric %q not aggregated for fair Decide baseline", pm.Metric)
		}
	}
}
