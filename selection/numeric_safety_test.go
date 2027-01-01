package selection

import (
	"math"
	"math/rand"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

func numericRegistry(t *testing.T, policy WorkloadPolicy) *PolicyRegistry {
	t.Helper()
	reg := NewPolicyRegistry()
	if policy.Workload == "" {
		policy.Workload = numericWorkload
	}
	if err := reg.Register(policy); err != nil {
		t.Fatal(err)
	}
	return reg
}

func addMetricConf(c *PathCandidate, metric string, value, confidence float64, at time.Time) {
	prov := domain.Provenance{PathID: c.Path.ID, Source: domain.SourceActiveProbe, Observer: "local", Scope: domain.ScopePathEndToEnd}
	o := domain.NewMeasuredObservation(metric, value, "unit", at, prov)
	o.Confidence = confidence
	c.AddObservation(o)
}

func rv(metric string, value float64, present bool) RankValue {
	return RankValue{Metric: metric, Value: value, Present: present}
}

// ---------------------------------------------------------------------------
// compareRank / sortEvaluated strict weak ordering
// ---------------------------------------------------------------------------

func TestCompareRankStrictWeakOrder(t *testing.T) {
	values := []struct {
		name string
		rv   RankValue
	}{
		{"neginf", rv("m", math.Inf(-1), true)},
		{"neg100", rv("m", -100, true)},
		{"neg1", rv("m", -1, true)},
		{"negzero", rv("m", math.Copysign(0, -1), true)},
		{"poszero", rv("m", 0, true)},
		{"one", rv("m", 1, true)},
		{"hundred", rv("m", 100, true)},
		{"posinf", rv("m", math.Inf(1), true)},
		{"nan", rv("m", math.NaN(), true)},
		{"missing", rv("m", 0, false)},
		{"missing_with_value", rv("m", 5, false)},
		{"missing_nan", rv("m", math.NaN(), false)},
	}
	for _, dir := range []Direction{LowerIsBetter, HigherIsBetter} {
		keys := []RankKey{{Metric: "m", Direction: dir}}
		usable := func(i int) bool {
			v := values[i].rv.Value
			return values[i].rv.Present && !math.IsNaN(v) && !math.IsInf(v, 0)
		}
		for i := range values {
			if got := compareRank([]RankValue{values[i].rv}, []RankValue{values[i].rv}, keys); got != 0 {
				t.Fatalf("%s: irreflexivity violated for %s: %d", dir, values[i].name, got)
			}
		}
		for i := range values {
			for j := range values {
				cij := compareRank([]RankValue{values[i].rv}, []RankValue{values[j].rv}, keys)
				cji := compareRank([]RankValue{values[j].rv}, []RankValue{values[i].rv}, keys)
				if cij != -cji {
					t.Fatalf("%s: asymmetry violated for %s vs %s: %d vs %d", dir, values[i].name, values[j].name, cij, cji)
				}
				if usable(i) && !usable(j) && cij != -1 {
					t.Fatalf("%s: usable %s must sort before unusable %s: %d", dir, values[i].name, values[j].name, cij)
				}
				if !usable(i) && usable(j) && cij != 1 {
					t.Fatalf("%s: unusable %s must sort after usable %s: %d", dir, values[i].name, values[j].name, cij)
				}
			}
		}
		for i := range values {
			for j := range values {
				for k := range values {
					ij := compareRank([]RankValue{values[i].rv}, []RankValue{values[j].rv}, keys)
					jk := compareRank([]RankValue{values[j].rv}, []RankValue{values[k].rv}, keys)
					ik := compareRank([]RankValue{values[i].rv}, []RankValue{values[k].rv}, keys)
					if ij <= 0 && jk <= 0 && ik > 0 {
						t.Fatalf("%s: transitivity violated: %s(%d) %s(%d) %s(%d)", dir,
							values[i].name, ij, values[j].name, jk, values[k].name, ik)
					}
					if ij == 0 && jk == 0 && ik != 0 {
						t.Fatalf("%s: equivalence transitivity violated: %s/%s/%s", dir,
							values[i].name, values[j].name, values[k].name)
					}
				}
			}
		}
	}
}

func TestCompareRankMultiKeyStrictWeakOrderRandomized(t *testing.T) {
	rng := rand.New(rand.NewSource(424242))
	pool := []RankValue{
		rv("a", math.Inf(-1), true), rv("a", -2, true), rv("a", 0, true), rv("a", 2, true), rv("a", math.Inf(1), true),
		rv("a", math.NaN(), true), rv("a", 0, false), rv("a", math.NaN(), false),
	}
	poolB := []RankValue{
		rv("b", math.Inf(-1), true), rv("b", -1, true), rv("b", 1, true), rv("b", math.Inf(1), true),
		rv("b", math.NaN(), true), rv("b", 0, false),
	}
	keys := []RankKey{
		{Metric: "a", Direction: LowerIsBetter},
		{Metric: "b", Direction: HigherIsBetter},
	}
	mk := func(r *RankValue, r2 int) []RankValue {
		v := pool[rng.Intn(len(pool))]
		return []RankValue{v, poolB[r2]}
	}
	_ = mk
	for iter := 0; iter < 100; iter++ {
		n := 6 + rng.Intn(7)
		rows := make([][]RankValue, n)
		for i := range rows {
			rows[i] = []RankValue{pool[rng.Intn(len(pool))], poolB[rng.Intn(len(poolB))]}
		}
		for i := 0; i < n; i++ {
			if compareRank(rows[i], rows[i], keys) != 0 {
				t.Fatalf("iter %d: irreflexivity violated at %d", iter, i)
			}
			for j := 0; j < n; j++ {
				ij := compareRank(rows[i], rows[j], keys)
				ji := compareRank(rows[j], rows[i], keys)
				if ij != -ji {
					t.Fatalf("iter %d: asymmetry violated at %d/%d: %d vs %d", iter, i, j, ij, ji)
				}
				for k := 0; k < n; k++ {
					jk := compareRank(rows[j], rows[k], keys)
					ik := compareRank(rows[i], rows[k], keys)
					if ij <= 0 && jk <= 0 && ik > 0 {
						t.Fatalf("iter %d: transitivity violated at %d/%d/%d", iter, i, j, k)
					}
					if ij == 0 && jk == 0 && ik != 0 {
						t.Fatalf("iter %d: equivalence transitivity violated at %d/%d/%d", iter, i, j, k)
					}
				}
			}
		}
	}
}

func TestSortEvaluatedNonFiniteOrderAndStability(t *testing.T) {
	keys := []RankKey{
		{Metric: "a", Direction: LowerIsBetter},
		{Metric: "b", Direction: HigherIsBetter},
	}
	mk := func(id string, a RankValue, b RankValue) evaluated {
		ev := evaluated{
			cand:    PathCandidate{Path: domain.PathInstance{ID: domain.PathID(id)}},
			metrics: map[string]RankValue{"a": a, "b": b},
		}
		ev.rank = []RankValue{a, b}
		return ev
	}
	nan := rv("a", math.NaN(), true)
	posInf := rv("a", math.Inf(1), true)
	negInf := rv("a", math.Inf(-1), true)
	missing := rv("a", 0, false)
	goodA := rv("a", 1, true)
	goodB := rv("b", 5, true)
	goodA2 := rv("a", 2, true)

	items := []evaluated{
		mk("z-nan", nan, goodB),
		mk("y-posinf", posInf, goodB),
		mk("x-neginf", negInf, goodB),
		mk("w-missing", missing, goodB),
		mk("v-bad-b", goodA, rv("b", math.NaN(), true)),
		mk("u-good", goodA, goodB),
		mk("t-better", goodA2, goodB),
		mk("s-tie", goodA, goodB),
		// All keys unusable: ordered by PathID.
		mk("c-allbad", nan, rv("b", math.Inf(-1), true)),
		mk("a-allbad", missing, rv("b", math.NaN(), true)),
		mk("b-allbad", posInf, rv("b", 0, false)),
	}
	first := make([]evaluated, len(items))
	copy(first, items)
	sortEvaluated(first, keys)

	// Usable a values sort first in LowerIsBetter order: u-good (1) before
	// t-better (2); same a=1 groups use b usable (v-bad-b has NaN b -> after
	// u-good/s-tie), then all-unusable group by PathID.
	pos := func(items []evaluated, id string) int {
		for i := range items {
			if string(items[i].cand.Path.ID) == id {
				return i
			}
		}
		return -1
	}
	if pos(first, "u-good") >= pos(first, "t-better") || pos(first, "t-better") >= pos(first, "w-missing") {
		t.Fatalf("usable values not ordered correctly: %v", idsOf(first))
	}
	if pos(first, "w-missing") >= pos(first, "z-nan") {
		t.Fatalf("unusable group must follow usable group: %v", idsOf(first))
	}
	// All-unusable group ordered by PathID (a-allbad < b-allbad < c-allbad).
	if !(pos(first, "a-allbad") < pos(first, "b-allbad") && pos(first, "b-allbad") < pos(first, "c-allbad")) {
		t.Fatalf("all-unusable tie-break by PathID failed: %v", idsOf(first))
	}
	// Stability / repeatability.
	second := make([]evaluated, len(items))
	copy(second, items)
	sortEvaluated(second, keys)
	if !idsEqual(first, second) {
		t.Fatalf("repeated sort changed order: %v vs %v", idsOf(first), idsOf(second))
	}
	// Sorting already-sorted input must not change it.
	again := append([]evaluated(nil), first...)
	sortEvaluated(again, keys)
	if !idsEqual(first, again) {
		t.Fatalf("sort not idempotent: %v vs %v", idsOf(first), idsOf(again))
	}
}

func idsOf(items []evaluated) []string {
	out := make([]string, len(items))
	for i := range items {
		out[i] = string(items[i].cand.Path.ID)
	}
	return out
}

func idsEqual(a, b []evaluated) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].cand.Path.ID != b[i].cand.Path.ID {
			return false
		}
	}
	return true
}

func TestSortEvaluatedFiniteOrderUnchanged(t *testing.T) {
	rng := rand.New(rand.NewSource(777))
	keys := []RankKey{
		{Metric: "a", Direction: LowerIsBetter},
		{Metric: "b", Direction: HigherIsBetter},
	}
	items := make([]evaluated, 40)
	for i := range items {
		av := rv("a", float64(rng.Intn(5)), true)
		bv := rv("b", float64(rng.Intn(5)), true)
		// Path IDs deliberately run against the slice order (descending): within
		// a rank tie the expected order is ascending Path.ID, so a stable sort
		// that drops the explicit tie-break keeps the input order and is caught.
		items[i] = evaluated{
			cand:    PathCandidate{Path: domain.PathInstance{ID: domain.PathID("id-" + string(rune('a'+len(items)-1-i)))}},
			metrics: map[string]RankValue{"a": av, "b": bv},
			rank:    []RankValue{av, bv},
		}
	}
	want := append([]evaluated(nil), items...)
	sort.SliceStable(want, func(i, j int) bool {
		ai, bi := want[i].rank[0].Value, want[i].rank[1].Value
		aj, bj := want[j].rank[0].Value, want[j].rank[1].Value
		if ai != aj {
			return ai < aj
		}
		if bi != bj {
			return bi > bj
		}
		return want[i].cand.Path.ID < want[j].cand.Path.ID
	})
	got := append([]evaluated(nil), items...)
	sortEvaluated(got, keys)
	if !idsEqual(got, want) {
		t.Fatalf("finite ordering changed: got %v want %v", idsOf(got), idsOf(want))
	}
}

// ---------------------------------------------------------------------------
// aggregateMetric / aggregateValues / metricConfidence
// ---------------------------------------------------------------------------

func TestAggregateMetricIgnoresNonFinite(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	c := NewPathCandidate(testPath(t, "aggregate.example", ""))
	addMetric(&c, "m", 10, base.Add(-5*time.Second))
	addMetric(&c, "m", 12, base.Add(-4*time.Second))
	addMetric(&c, "m", math.NaN(), base.Add(-3*time.Second))
	addMetric(&c, "m", 14, base.Add(-2*time.Second))
	addMetric(&c, "m", math.Inf(1), base.Add(-1*time.Second))

	cases := []struct {
		agg  Aggregation
		want float64
	}{
		{AggMean, 12},
		{AggMedian, 12},
		{AggP50, 12},
		{AggP95, 14},
		{AggP99, 14},
		{AggMin, 10},
		{AggMax, 14},
		{AggLatest, 14}, // newest *finite* sample, not +Inf
	}
	for _, tc := range cases {
		got, invalid := aggregateMetricDetail(c, "m", tc.agg, base, time.Minute)
		if !got.Present || got.Value != tc.want {
			t.Fatalf("agg %s: got present=%v value=%v want %v", tc.agg, got.Present, got.Value, tc.want)
		}
		if !invalid {
			t.Fatalf("agg %s: expected invalid-sample flag to record non-finite samples", tc.agg)
		}
	}

	// All fresh samples non-finite -> not present, invalid; never zero.
	bad := NewPathCandidate(testPath(t, "aggregate-bad.example", ""))
	addMetric(&bad, "m", math.NaN(), base.Add(-3*time.Second))
	addMetric(&bad, "m", math.Inf(1), base.Add(-2*time.Second))
	addMetric(&bad, "m", math.Inf(-1), base.Add(-time.Second))
	for _, agg := range []Aggregation{AggLatest, AggMean, AggP50, AggMin, AggMax} {
		got, invalid := aggregateMetricDetail(bad, "m", agg, base, time.Minute)
		if got.Present {
			t.Fatalf("agg %s: all-non-finite series must stay absent: %+v", agg, got)
		}
		if !invalid {
			t.Fatalf("agg %s: expected invalid flag for all-non-finite series", agg)
		}
		if got.Value != 0 {
			t.Fatalf("agg %s: absent value must not carry a fabricated numeric value: %v", agg, got.Value)
		}
	}

	// Measured zero remains a valid present value.
	zero := NewPathCandidate(testPath(t, "aggregate-zero.example", ""))
	addMetric(&zero, "m", 0, base)
	got, invalid := aggregateMetricDetail(zero, "m", AggMean, base, time.Minute)
	if !got.Present || got.Value != 0 || invalid {
		t.Fatalf("zero sample: got present=%v value=%v invalid=%v", got.Present, got.Value, invalid)
	}

	// Aggregation overflow from finite inputs stays absent.
	over := NewPathCandidate(testPath(t, "aggregate-overflow.example", ""))
	max := math.MaxFloat64
	addMetric(&over, "m", max, base.Add(-2*time.Second))
	addMetric(&over, "m", max, base.Add(-time.Second))
	got, invalid = aggregateMetricDetail(over, "m", AggMean, base, time.Minute)
	if got.Present || !invalid {
		t.Fatalf("overflow: got present=%v value=%v invalid=%v", got.Present, got.Value, invalid)
	}

	// Stale non-finite samples do not invalidate fresh finite data.
	stale := NewPathCandidate(testPath(t, "aggregate-stale.example", ""))
	addMetric(&stale, "m", 5, base.Add(-10*time.Second))
	addMetric(&stale, "m", math.NaN(), base.Add(-5*time.Minute))
	got, invalid = aggregateMetricDetail(stale, "m", AggMean, base, 30*time.Second)
	if !got.Present || got.Value != 5 || invalid {
		t.Fatalf("stale non-finite sample affected fresh aggregation: %+v invalid=%v", got, invalid)
	}
}

func TestMetricConfidenceIgnoresNonFinite(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	c := NewPathCandidate(testPath(t, "conf.example", ""))
	addMetricConf(&c, "m", math.NaN(), 1.0, base.Add(-3*time.Second))
	addMetricConf(&c, "m", 10, 0.5, base.Add(-2*time.Second))
	addMetricConf(&c, "m", math.Inf(1), 0.1, base.Add(-time.Second))
	conf, ok := metricConfidence(c, "m", base, time.Minute)
	if !ok || conf != 0.5 {
		t.Fatalf("confidence = %v ok=%v, want 0.5 true (invalid samples ignored)", conf, ok)
	}

	// Only non-finite values -> no usable confidence evidence.
	onlyBad := NewPathCandidate(testPath(t, "conf-bad.example", ""))
	addMetricConf(&onlyBad, "m", math.NaN(), 1.0, base)
	if _, ok := metricConfidence(onlyBad, "m", base, time.Minute); ok {
		t.Fatal("non-finite values must not yield usable confidence")
	}

	// Non-finite confidence itself is not used.
	badConf := NewPathCandidate(testPath(t, "conf-nan.example", ""))
	addMetricConf(&badConf, "m", 10, math.NaN(), base)
	if _, ok := metricConfidence(badConf, "m", base, time.Minute); ok {
		t.Fatal("NaN confidence must not be considered valid evidence")
	}

	// Finite valid samples with finite confidence keep the original min rule.
	mixed := NewPathCandidate(testPath(t, "conf-mixed.example", ""))
	addMetricConf(&mixed, "m", 1, 0.9, base.Add(-2*time.Second))
	addMetricConf(&mixed, "m", 2, 0.4, base.Add(-time.Second))
	if conf, ok := metricConfidence(mixed, "m", base, time.Minute); !ok || conf != 0.4 {
		t.Fatalf("finite confidence min rule changed: %v %v", conf, ok)
	}
}

// ---------------------------------------------------------------------------
// outcome / runtime health
// ---------------------------------------------------------------------------

func TestOutcomeIgnoresNonFinite(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	mk := func(add func(*PathCandidate)) PathCandidate {
		c := NewPathCandidate(testPath(t, "outcome.example", ""))
		add(&c)
		return c
	}
	nan := math.NaN()
	pinf := math.Inf(1)
	ninf := math.Inf(-1)
	cases := []struct {
		name       string
		add        func(*PathCandidate)
		wantFailed bool
		wantKnown  bool
	}{
		{"reach NaN only", func(c *PathCandidate) { addMetric(c, MetricReachability, nan, base) }, false, false},
		{"reach +Inf only", func(c *PathCandidate) { addMetric(c, MetricReachability, pinf, base) }, false, false},
		{"reach -Inf only", func(c *PathCandidate) { addMetric(c, MetricReachability, ninf, base) }, false, false},
		{"loss NaN only", func(c *PathCandidate) { addMetric(c, MetricLossRate, nan, base) }, false, false},
		{"loss +Inf only", func(c *PathCandidate) { addMetric(c, MetricLossRate, pinf, base) }, false, false},
		{"loss -Inf only", func(c *PathCandidate) { addMetric(c, MetricLossRate, ninf, base) }, false, false},
		{"other metric NaN only", func(c *PathCandidate) { addMetric(c, MetricRTTp50, nan, base) }, false, false},
		{"reach NaN falls back to finite loss failure", func(c *PathCandidate) {
			addMetric(c, MetricReachability, nan, base.Add(-2*time.Second))
			addMetric(c, MetricLossRate, 1.0, base.Add(-time.Second))
		}, true, true},
		{"reach NaN falls back to finite loss success", func(c *PathCandidate) {
			addMetric(c, MetricReachability, nan, base.Add(-2*time.Second))
			addMetric(c, MetricLossRate, 0.5, base.Add(-time.Second))
		}, false, true},
		{"latest rtt NaN skipped for older finite rtt", func(c *PathCandidate) {
			addMetric(c, MetricRTTp50, 5, base.Add(-2*time.Second))
			addMetric(c, MetricRTTp50, nan, base.Add(-time.Second))
		}, false, true},
		{"finite reach success", func(c *PathCandidate) { addMetric(c, MetricReachability, 1, base) }, false, true},
		{"finite reach failure", func(c *PathCandidate) { addMetric(c, MetricReachability, 0, base) }, true, true},
		{"finite loss success", func(c *PathCandidate) { addMetric(c, MetricLossRate, 0.5, base) }, false, true},
		{"finite loss failure", func(c *PathCandidate) { addMetric(c, MetricLossRate, 1, base) }, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := mk(tc.add)
			failed, known, _ := outcome(c, base, time.Minute)
			if failed != tc.wantFailed || known != tc.wantKnown {
				t.Fatalf("outcome = (%v,%v), want (%v,%v)", failed, known, tc.wantFailed, tc.wantKnown)
			}
		})
	}
}

func TestRuntimeHealthIgnoresNonFinite(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	policy := WorkloadPolicy{
		ID: "numeric-health", Workload: numericWorkload, TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		Constraints: []Constraint{{Kind: ConstraintPresent, Metric: MetricRTTp50}},
		RankKeys:    []RankKey{{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50}},
	}
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return base }
	cfg.FailureThreshold = 2
	cfg.RecoveryThreshold = 2
	cfg.MinDwell = 0
	cfg.Cooldown = 0
	cfg.SwitchMargin = 0.1
	cfg.Confirmations = 1
	eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
	if err != nil {
		t.Fatal(err)
	}
	now := base
	eng.cfg.Now = func() time.Time { return now }

	a := NewPathCandidate(testPath(t, "target.example", ""))
	b := NewPathCandidate(testPath(t, "target.example", "eth1"))
	addMetric(&a, MetricRTTp50, 100, base)
	addMetric(&b, MetricRTTp50, 150, base)
	if rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{a, b}); err != nil || rec.Selected.Path.ID != a.Path.ID {
		t.Fatalf("initial = %+v err=%v", rec, err)
	}

	// NaN observation must not count as a success: a degraded path stays degraded.
	for i := 1; i <= 2; i++ {
		now = base.Add(time.Duration(i) * time.Second)
		aFail := NewPathCandidate(a.Path)
		addMetric(&aFail, MetricRTTp50, 100, now)
		addMetric(&aFail, MetricReachability, 0, now) // finite failure
		bNow := NewPathCandidate(b.Path)
		addMetric(&bNow, MetricRTTp50, 150, now)
		if _, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{aFail, bNow}); err != nil {
			t.Fatal(err)
		}
	}
	rt := eng.pathRuntime(a.Path.ID)
	if !rt.degraded || rt.failures != 2 {
		t.Fatalf("expected degraded after 2 finite failures: %+v", *rt)
	}
	// NaN reachability/loss at a newer timestamp must not produce a recovery success.
	now = base.Add(3 * time.Second)
	// The candidate carries only non-finite evidence: no new finite observation
	// exists that could legitimately count as a success.
	aNaN := NewPathCandidate(a.Path)
	addMetric(&aNaN, MetricReachability, math.NaN(), now)
	addMetric(&aNaN, MetricLossRate, math.NaN(), now)
	bNow := NewPathCandidate(b.Path)
	addMetric(&bNow, MetricRTTp50, 150, now)
	rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{aNaN, bNow})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != b.Path.ID {
		t.Fatalf("degraded path with NaN evidence must stay excluded: %+v", rec)
	}
	if rt.successes != 0 || !rt.degraded || rt.failures != 2 {
		t.Fatalf("NaN evidence changed runtime health: %+v", *rt)
	}
	// Fresh finite recovery samples still recover after RecoveryThreshold.
	for i := 4; i <= 5; i++ {
		now = base.Add(time.Duration(i) * time.Second)
		aOk := NewPathCandidate(a.Path)
		addMetric(&aOk, MetricRTTp50, 100, now)
		addMetric(&aOk, MetricReachability, 1, now)
		bNow := NewPathCandidate(b.Path)
		addMetric(&bNow, MetricRTTp50, 150, now)
		if _, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{aOk, bNow}); err != nil {
			t.Fatal(err)
		}
	}
	if rt.degraded || rt.failures != 0 {
		t.Fatalf("finite recovery samples did not recover path: %+v", *rt)
	}
}

func TestRuntimeHealthNaNDoesNotChangeFailureCount(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	policy := WorkloadPolicy{
		ID: "numeric-failure", Workload: numericWorkload, TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		Constraints: []Constraint{{Kind: ConstraintPresent, Metric: MetricRTTp50}},
		RankKeys:    []RankKey{{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50}},
	}
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return base }
	cfg.FailureThreshold = 2
	eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
	if err != nil {
		t.Fatal(err)
	}
	now := base
	eng.cfg.Now = func() time.Time { return now }
	a := NewPathCandidate(testPath(t, "target.example", ""))
	for i := 1; i <= 5; i++ {
		now = base.Add(time.Duration(i) * time.Second)
		c := NewPathCandidate(a.Path)
		addMetric(&c, MetricRTTp50, 100, now)
		addMetric(&c, MetricReachability, math.NaN(), now)
		if _, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{c}); err != nil {
			t.Fatal(err)
		}
	}
	rt := eng.pathRuntime(a.Path.ID)
	if rt.degraded || rt.failures != 0 {
		t.Fatalf("NaN observations must not count as failures: %+v", *rt)
	}
}

// ---------------------------------------------------------------------------
// constraints / policy validation
// ---------------------------------------------------------------------------

func TestConstraintNonFiniteFailClosed(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	badValues := []struct {
		name string
		v    float64
	}{
		{"NaN", math.NaN()},
		{"+Inf", math.Inf(1)},
		{"-Inf", math.Inf(-1)},
	}
	for _, kind := range []struct {
		name string
		c    Constraint
	}{
		{"Present", Constraint{Kind: ConstraintPresent, Metric: "m"}},
		{"Min", Constraint{Kind: ConstraintMin, Metric: "m", Value: 1}},
		{"Max", Constraint{Kind: ConstraintMax, Metric: "m", Value: 10}},
	} {
		for _, bv := range badValues {
			t.Run(kind.name+"/"+bv.name, func(t *testing.T) {
				policy := WorkloadPolicy{
					ID: "constraint-bad", Workload: numericWorkload, TopN: 3,
					MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
					Constraints: []Constraint{kind.c},
					RankKeys:    []RankKey{{Metric: "m", Direction: LowerIsBetter, Aggregation: AggP50}},
				}
				cfg := DefaultDecisionConfig()
				cfg.Now = func() time.Time { return base }
				eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
				if err != nil {
					t.Fatal(err)
				}
				c := NewPathCandidate(testPath(t, "constraint.example", ""))
				addMetric(&c, "m", bv.v, base)
				rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{c})
				if err != nil {
					t.Fatal(err)
				}
				if rec.Selected != nil || len(rec.Excluded) != 1 {
					t.Fatalf("non-finite value must be excluded: selected=%+v excluded=%+v", rec.Selected, rec.Excluded)
				}
				joined := strings.Join(rec.Excluded[0].Reasons, "; ")
				if !strings.Contains(joined, "invalid non-finite metric: m") {
					t.Fatalf("expected invalid-non-finite reason, got %q", joined)
				}
				if strings.Contains(joined, "missing metric m") {
					t.Fatalf("invalid value must not be reported as missing: %q", joined)
				}
			})
		}
	}
}

func TestConstraintValidateRejectsNonFiniteThresholds(t *testing.T) {
	bad := []float64{math.NaN(), math.Inf(1), math.Inf(-1)}
	for _, kind := range []ConstraintKind{ConstraintMin, ConstraintMax} {
		for _, v := range bad {
			c := Constraint{Kind: kind, Metric: "m", Value: v}
			if err := c.Validate(); err == nil {
				t.Fatalf("%s with value %v must be rejected", kind, v)
			}
		}
		c := Constraint{Kind: kind, Metric: "m", Value: 0}
		if err := c.Validate(); err != nil {
			t.Fatalf("finite threshold rejected: %v", err)
		}
	}
	// Present does not use Value; NaN in an unused field is harmless.
	if err := (Constraint{Kind: ConstraintPresent, Metric: "m", Value: math.NaN()}).Validate(); err != nil {
		t.Fatalf("present constraint rejected: %v", err)
	}
}

func TestWorkloadPolicyValidateRejectsNaNMinConfidence(t *testing.T) {
	p := WorkloadPolicy{
		ID: "p", Workload: numericWorkload,
		RankKeys:      []RankKey{{Metric: "m", Direction: LowerIsBetter, Aggregation: AggP50}},
		MinConfidence: math.NaN(),
	}
	if err := p.Validate(); err == nil {
		t.Fatal("NaN MinConfidence must be rejected")
	}
	p.MinConfidence = 0.3
	if err := p.Validate(); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
}

// ---------------------------------------------------------------------------
// relativeGainLexicographic
// ---------------------------------------------------------------------------

func mkRankedWithKeys(id string, keys ...RankValue) RankedPath {
	return RankedPath{
		Path:    domain.PathInstance{ID: domain.PathID(id)},
		RankKey: keys,
	}
}

func TestRelativeGainLexicographicNonFinite(t *testing.T) {
	keys := []RankKey{
		{Metric: "a", Direction: LowerIsBetter},
		{Metric: "b", Direction: LowerIsBetter},
		{Metric: "c", Direction: LowerIsBetter},
	}
	nan := math.NaN()
	cases := []struct {
		name     string
		best     RankedPath
		current  RankedPath
		wantGain float64
		wantCmp  bool
	}{
		{
			name:     "best first key NaN, second key better",
			best:     mkRankedWithKeys("b", rv("a", nan, true), rv("b", 0.5, true), rv("c", 1, true)),
			current:  mkRankedWithKeys("c", rv("a", 1, true), rv("b", 1, true), rv("c", 1, true)),
			wantGain: 0.5, wantCmp: true,
		},
		{
			name:     "current first key NaN, second key better",
			best:     mkRankedWithKeys("b", rv("a", 1, true), rv("b", 0.5, true), rv("c", 1, true)),
			current:  mkRankedWithKeys("c", rv("a", nan, true), rv("b", 1, true), rv("c", 1, true)),
			wantGain: 0.5, wantCmp: true,
		},
		{
			name:     "both first key NaN, second key equal -> not comparable",
			best:     mkRankedWithKeys("b", rv("a", nan, true), rv("b", 1, true)),
			current:  mkRankedWithKeys("c", rv("a", nan, true), rv("b", 1, true)),
			wantGain: 0, wantCmp: false,
		},
		{
			name:     "all non-finite -> not comparable",
			best:     mkRankedWithKeys("b", rv("a", nan, true), rv("b", math.Inf(1), true), rv("c", math.Inf(-1), true)),
			current:  mkRankedWithKeys("c", rv("a", nan, true), rv("b", 1, true), rv("c", 1, true)),
			wantGain: 0, wantCmp: false,
		},
		{
			name:     "all missing -> not comparable",
			best:     mkRankedWithKeys("b", rv("a", 0, false), rv("b", 0, false), rv("c", 0, false)),
			current:  mkRankedWithKeys("c", rv("a", 0, false), rv("b", 0, false), rv("c", 0, false)),
			wantGain: 0, wantCmp: false,
		},
		{
			name:     "first invalid, second equal, third better",
			best:     mkRankedWithKeys("b", rv("a", nan, true), rv("b", 1, true), rv("c", 0.5, true)),
			current:  mkRankedWithKeys("c", rv("a", 1, true), rv("b", 1, true), rv("c", 1, true)),
			wantGain: 0.5, wantCmp: true,
		},
		{
			name:     "both finite, normal gain unchanged",
			best:     mkRankedWithKeys("b", rv("a", 80, true)),
			current:  mkRankedWithKeys("c", rv("a", 100, true)),
			wantGain: 0.2, wantCmp: true,
		},
		{
			name:     "finite zero current yields +Inf immediate-gain signal",
			best:     mkRankedWithKeys("b", rv("a", -1, true)),
			current:  mkRankedWithKeys("c", rv("a", 0, true)),
			wantGain: math.Inf(1), wantCmp: true,
		},
		{
			name:     "NaN best against zero current is not comparable (not +Inf)",
			best:     mkRankedWithKeys("b", rv("a", nan, true)),
			current:  mkRankedWithKeys("c", rv("a", 0, true)),
			wantGain: 0, wantCmp: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gain, comparable := relativeGainLexicographic(tc.best, tc.current, keys)
			if comparable != tc.wantCmp {
				t.Fatalf("comparable = %v, want %v (gain=%v)", comparable, tc.wantCmp, gain)
			}
			if tc.wantCmp {
				if math.IsNaN(gain) {
					t.Fatalf("gain must never be NaN")
				}
				if tc.wantGain == math.Inf(1) {
					if !math.IsInf(gain, 1) {
						t.Fatalf("gain = %v, want +Inf", gain)
					}
				} else if math.Abs(gain-tc.wantGain) > 1e-12 {
					t.Fatalf("gain = %v, want %v", gain, tc.wantGain)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// assignWeights
// ---------------------------------------------------------------------------

func TestAssignWeightsFiniteOnly(t *testing.T) {
	policy := WorkloadPolicy{WeightMetric: "w", WeightDirection: HigherIsBetter}
	mk := func(vals []float64, present []bool) []RankedPath {
		out := make([]RankedPath, len(vals))
		for i := range out {
			out[i] = RankedPath{
				Path:    domain.PathInstance{ID: domain.PathID("p" + string(rune('a'+i)))},
				Metrics: map[string]RankValue{"w": rv("w", vals[i], present[i])},
			}
		}
		return out
	}
	check := func(t *testing.T, paths []RankedPath) {
		t.Helper()
		sum := 0.0
		for i, p := range paths {
			if math.IsNaN(p.Weight) || math.IsInf(p.Weight, 0) {
				t.Fatalf("path %d weight is non-finite: %v", i, p.Weight)
			}
			if p.Weight < 0 {
				t.Fatalf("path %d weight negative: %v", i, p.Weight)
			}
			sum += p.Weight
		}
		if math.Abs(sum-1) > 1e-9 {
			t.Fatalf("weights do not sum to 1: %v", sum)
		}
	}

	t.Run("NaN weight excluded", func(t *testing.T) {
		paths := mk([]float64{math.NaN(), 1, 3}, []bool{true, true, true})
		assignWeights(paths, policy)
		check(t, paths)
		if paths[0].Weight != 0 || math.Abs(paths[1].Weight-0.25) > 1e-12 || math.Abs(paths[2].Weight-0.75) > 1e-12 {
			t.Fatalf("NaN weight polluted others: %+v", weightsOf(paths))
		}
	})
	t.Run("Inf weights excluded", func(t *testing.T) {
		paths := mk([]float64{math.Inf(1), 2, math.Inf(-1), 6}, []bool{true, true, true, true})
		assignWeights(paths, policy)
		check(t, paths)
		if paths[0].Weight != 0 || paths[2].Weight != 0 || math.Abs(paths[1].Weight-0.25) > 1e-12 || math.Abs(paths[3].Weight-0.75) > 1e-12 {
			t.Fatalf("Inf weights polluted others: %+v", weightsOf(paths))
		}
	})
	t.Run("all invalid falls back to equal weights", func(t *testing.T) {
		paths := mk([]float64{math.NaN(), math.Inf(1), math.Inf(-1)}, []bool{true, true, true})
		assignWeights(paths, policy)
		check(t, paths)
		for i := range paths {
			if math.Abs(paths[i].Weight-1.0/3.0) > 1e-12 {
				t.Fatalf("equal fallback broken: %+v", weightsOf(paths))
			}
		}
	})
	t.Run("missing weight metric falls back to equal weights", func(t *testing.T) {
		paths := make([]RankedPath, 4)
		for i := range paths {
			paths[i] = RankedPath{Path: domain.PathInstance{ID: domain.PathID("p")}, Metrics: map[string]RankValue{}}
		}
		assignWeights(paths, policy)
		for i := range paths {
			if math.Abs(paths[i].Weight-0.25) > 1e-12 {
				t.Fatalf("equal fallback broken: %+v", weightsOf(paths))
			}
		}
	})
	t.Run("LowerIsBetter finite behavior unchanged", func(t *testing.T) {
		low := WorkloadPolicy{WeightMetric: "w", WeightDirection: LowerIsBetter}
		paths := mk([]float64{0.1, 0.2}, []bool{true, true})
		assignWeights(paths, low)
		check(t, paths)
		// 1/0.1 = 10, 1/0.2 = 5 -> 2/3, 1/3.
		if math.Abs(paths[0].Weight-2.0/3.0) > 1e-12 || math.Abs(paths[1].Weight-1.0/3.0) > 1e-12 {
			t.Fatalf("lower-is-better weights changed: %+v", weightsOf(paths))
		}
	})
	t.Run("LowerIsBetter zero/negative finite stays finite", func(t *testing.T) {
		low := WorkloadPolicy{WeightMetric: "w", WeightDirection: LowerIsBetter}
		paths := mk([]float64{0, -1, 0.5}, []bool{true, true, true})
		assignWeights(paths, low)
		check(t, paths)
	})
	t.Run("empty WeightMetric keeps equal weights", func(t *testing.T) {
		paths := mk([]float64{1, 2}, []bool{true, true})
		assignWeights(paths, WorkloadPolicy{})
		check(t, paths)
	})
}

func weightsOf(paths []RankedPath) []float64 {
	out := make([]float64, len(paths))
	for i := range paths {
		out[i] = paths[i].Weight
	}
	return out
}

// ---------------------------------------------------------------------------
// Decide hysteresis with non-finite data
// ---------------------------------------------------------------------------

func TestDecideNoComparableRankKeysDoesNotSwitch(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	policy := WorkloadPolicy{
		ID: "numeric-hyst", Workload: numericWorkload, TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		RankKeys: []RankKey{
			{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
			{Metric: MetricLossRate, Direction: LowerIsBetter, Aggregation: AggMean},
		},
	}
	// Determine which path ID sorts first so we can put the "current" on the
	// higher-ID candidate while all rank values tie.
	a := NewPathCandidate(testPath(t, "tie-a.example", ""))
	b := NewPathCandidate(testPath(t, "tie-b.example", ""))
	lower, higher := a, b
	if lower.Path.ID > higher.Path.ID {
		lower, higher = b, a
	}
	addMetric(&lower, MetricRTTp50, 50, base)
	addMetric(&lower, MetricLossRate, 0.01, base)
	addMetric(&higher, MetricRTTp50, 50, base)
	addMetric(&higher, MetricLossRate, 0.01, base)

	for _, margin := range []float64{0, 0.2} {
		cfg := DefaultDecisionConfig()
		cfg.Now = func() time.Time { return base }
		cfg.SwitchMargin = margin
		cfg.MinDwell = 0
		cfg.Cooldown = 0
		cfg.Confirmations = 1
		eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
		if err != nil {
			t.Fatal(err)
		}
		// Establish higher-ID path as current.
		rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{higher})
		if err != nil || rec.Selected == nil || rec.Selected.Path.ID != higher.Path.ID {
			t.Fatalf("setup selection failed: %+v err=%v", rec, err)
		}
		for i := 0; i < 3; i++ {
			rec, err = eng.Decide("t", numericWorkload, 1, []PathCandidate{higher, lower})
			if err != nil {
				t.Fatal(err)
			}
			if rec.Selected == nil || rec.Selected.Path.ID != higher.Path.ID || rec.Switched {
				t.Fatalf("margin=%v call %d: must retain current when no comparable key differs: selected=%+v switched=%v reason=%q",
					margin, i, rec.Selected, rec.Switched, rec.Reason)
			}
			if !strings.Contains(rec.Reason, "no comparable") {
				t.Fatalf("margin=%v: reason = %q", margin, rec.Reason)
			}
			st := eng.targets["t"]
			if st.pending != "" || st.pendingWins != 0 {
				t.Fatalf("margin=%v call %d: pending must not accumulate: pending=%q wins=%d", margin, i, st.pending, st.pendingWins)
			}
		}
	}
}

func TestDecideNonFiniteDoesNotBypassSwitchMargin(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	policy := WorkloadPolicy{
		ID: "numeric-margin", Workload: numericWorkload, TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		RankKeys: []RankKey{
			{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
			{Metric: MetricLossRate, Direction: LowerIsBetter, Aggregation: AggMean},
		},
	}
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return base }
	cfg.SwitchMargin = 0.5
	cfg.MinDwell = 0
	cfg.Cooldown = 0
	cfg.Confirmations = 1
	eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
	if err != nil {
		t.Fatal(err)
	}
	cur := NewPathCandidate(testPath(t, "cur.example", ""))
	addMetric(&cur, MetricRTTp50, 100, base)
	addMetric(&cur, MetricLossRate, 0.01, base)
	if rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{cur}); err != nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("setup failed: %+v err=%v", rec, err)
	}
	// Challenger is 10% better on p50 (<50% margin) and has NaN on the second
	// key; it must not bypass the margin via NaN.
	ch := NewPathCandidate(testPath(t, "ch.example", ""))
	addMetric(&ch, MetricRTTp50, 90, base)
	addMetric(&ch, MetricLossRate, math.NaN(), base)
	rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{cur, ch})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != cur.Path.ID || rec.Switched {
		t.Fatalf("NaN challenger must not switch: selected=%+v switched=%v reason=%q", rec.Selected, rec.Switched, rec.Reason)
	}
	if !strings.Contains(rec.Reason, "switch margin not met") {
		t.Fatalf("reason = %q", rec.Reason)
	}
	// Challenger with NaN on the first key and better second key: unusable first
	// key cannot make it rank first, so current stays best.
	ch2 := NewPathCandidate(testPath(t, "ch2.example", ""))
	addMetric(&ch2, MetricRTTp50, math.NaN(), base)
	addMetric(&ch2, MetricLossRate, 0.001, base)
	rec, err = eng.Decide("t", numericWorkload, 1, []PathCandidate{cur, ch2})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != cur.Path.ID || rec.Switched {
		t.Fatalf("unusable first rank key must not win: selected=%+v switched=%v reason=%q", rec.Selected, rec.Switched, rec.Reason)
	}
}

// ---------------------------------------------------------------------------
// End-to-end Decide regression
// ---------------------------------------------------------------------------

func assertFiniteOutput(t *testing.T, rec Recommendation) {
	t.Helper()
	if math.IsNaN(rec.Confidence) || math.IsInf(rec.Confidence, 0) {
		t.Fatalf("recommendation confidence non-finite: %v", rec.Confidence)
	}
	checkPath := func(label string, rp RankedPath) {
		if math.IsNaN(rp.Weight) || math.IsInf(rp.Weight, 0) || rp.Weight < 0 {
			t.Fatalf("%s weight invalid: %v", label, rp.Weight)
		}
		if math.IsNaN(rp.Confidence) || math.IsInf(rp.Confidence, 0) {
			t.Fatalf("%s confidence non-finite: %v", label, rp.Confidence)
		}
		for _, k := range rp.RankKey {
			if k.Present && (math.IsNaN(k.Value) || math.IsInf(k.Value, 0)) {
				t.Fatalf("%s present rank key non-finite: %+v", label, k)
			}
		}
		for _, m := range rp.Metrics {
			if m.Present && (math.IsNaN(m.Value) || math.IsInf(m.Value, 0)) {
				t.Fatalf("%s present metric non-finite: %+v", label, m)
			}
		}
	}
	for i, rp := range rec.Ranked {
		checkPath("ranked", rp)
		_ = i
	}
	for _, rp := range rec.Exploration {
		checkPath("exploration", rp)
	}
	if rec.Selected != nil {
		checkPath("selected", *rec.Selected)
	}
}

func TestDecideNonFiniteEndToEnd(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	policy := WorkloadPolicy{
		ID: "numeric-e2e", Workload: numericWorkload, TopN: 10,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		Constraints: []Constraint{
			{Kind: ConstraintPresent, Metric: MetricLossRate},
			{Kind: ConstraintMin, Metric: MetricRTTp50, Value: 1},
		},
		RankKeys: []RankKey{
			{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
			{Metric: MetricLossRate, Direction: LowerIsBetter, Aggregation: AggMean},
			{Metric: MetricJitter, Direction: LowerIsBetter, Aggregation: AggMean},
		},
		WeightMetric: MetricThroughputDown, WeightDirection: HigherIsBetter,
	}
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return base }
	cfg.TopN = 10
	cfg.Pareto = &ParetoConfig{Enabled: true, Metrics: []ParetoMetric{
		{Metric: MetricTTFBp95, Direction: LowerIsBetter},
		{Metric: MetricThroughputDown, Direction: HigherIsBetter},
	}}
	eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(host string, p50, loss, jitter, throughput, ttfb float64) PathCandidate {
		c := NewPathCandidate(testPath(t, host, ""))
		addMetric(&c, MetricRTTp50, p50, base)
		addMetric(&c, MetricLossRate, loss, base)
		addMetric(&c, MetricJitter, jitter, base)
		addMetric(&c, MetricThroughputDown, throughput, base)
		addMetric(&c, MetricTTFBp95, ttfb, base)
		return c
	}
	// Pareto trade-offs: (ttfb lower, throughput higher) -> none of good1,
	// good2 and partial dominates another.
	good1 := mk("good1.example", 10, 0.01, 2, 1000, 20)
	good2 := mk("good2.example", 20, 0.02, 1, 4000, 40)
	badP50Nan := mk("bad-p50-nan.example", math.NaN(), 0.01, 2, 1000, 30)
	badP50Inf := mk("bad-p50-inf.example", math.Inf(1), 0.01, 2, 1000, 30)
	badP50NegInf := mk("bad-p50-neginf.example", math.Inf(-1), 0.01, 2, 1000, 30)
	badLossNan := mk("bad-loss-nan.example", 10, math.NaN(), 2, 1000, 30)
	badLossInf := mk("bad-loss-inf.example", 10, math.Inf(1), 2, 1000, 30)
	missingP50 := NewPathCandidate(testPath(t, "missing-p50.example", ""))
	addMetric(&missingP50, MetricLossRate, 0.01, base)
	// Partial: first two rank keys tie with good2 but jitter is NaN (unusable).
	partial := mk("partial.example", 20, 0.02, math.NaN(), 3000, 30)
	// Pareto non-finite candidate: TTFB NaN, retained by the Pareto contract.
	paretoBad := mk("pareto-bad.example", 30, 0.03, 3, 1500, math.NaN())

	all := []PathCandidate{good1, good2, badP50Nan, badP50Inf, badP50NegInf, badLossNan, badLossInf, missingP50, partial, paretoBad}
	rec, err := eng.Decide("t", numericWorkload, 1, all)
	if err != nil {
		t.Fatal(err)
	}
	assertFiniteOutput(t, rec)

	// Invalid candidates excluded with invalid reason (not missing).
	excluded := map[domain.PathID]ExcludedPath{}
	for _, ex := range rec.Excluded {
		excluded[ex.PathID] = ex
	}
	for _, c := range []PathCandidate{badP50Nan, badP50Inf, badP50NegInf, badLossNan, badLossInf} {
		ex, ok := excluded[c.Path.ID]
		if !ok {
			t.Fatalf("candidate %s must be excluded", c.Path.DisplayName)
		}
		joined := strings.Join(ex.Reasons, "; ")
		if !strings.Contains(joined, "invalid non-finite metric") {
			t.Fatalf("candidate %s reason = %q", c.Path.DisplayName, joined)
		}
	}
	if ex, ok := excluded[missingP50.Path.ID]; !ok || !strings.Contains(strings.Join(ex.Reasons, "; "), "missing metric rtt.p50_ms") {
		t.Fatalf("missing p50 candidate should be excluded as missing: %+v", ex)
	}
	// Good candidates, partial and pareto-bad are ranked (eligible), with usable
	// values ordered before unusable: at equal p50/loss, good2 (jitter=1) before
	// partial (jitter=NaN).
	rankedIDs := map[domain.PathID]int{}
	for i, rp := range rec.Ranked {
		rankedIDs[rp.Path.ID] = i
	}
	for i, c := range []PathCandidate{good1, good2, partial, paretoBad} {
		if _, ok := rankedIDs[c.Path.ID]; !ok {
			t.Fatalf("candidate idx=%d id=%s should remain ranked; ranked=%v exploration=%d excluded=%d", i, c.Path.ID, rankedIDs, len(rec.Exploration), len(rec.Excluded))
		}
	}
	if rankedIDs[good2.Path.ID] > rankedIDs[partial.Path.ID] {
		t.Fatalf("usable jitter must sort before unusable jitter: good2=%d partial=%d", rankedIDs[good2.Path.ID], rankedIDs[partial.Path.ID])
	}
	if rec.Selected == nil || rec.Selected.Path.ID != good1.Path.ID {
		t.Fatalf("best finite candidate should be selected: %+v", rec.Selected)
	}
	// Weights sum to 1 and finite; sum of weights over ranked set.
	wsum := 0.0
	for _, rp := range rec.Ranked {
		wsum += rp.Weight
	}
	if math.Abs(wsum-1) > 1e-9 {
		t.Fatalf("ranked weights sum = %v", wsum)
	}
	// MissingMetrics must contain rtt.p50_ms only because of the genuinely
	// missing candidate, never fabricated from invalid-only data.
	missing := map[string]bool{}
	for _, m := range rec.MissingMetrics {
		missing[m] = true
	}
	if !missing[MetricRTTp50] {
		t.Fatalf("expected rtt.p50_ms in MissingMetrics due to missing-p50 candidate: %v", rec.MissingMetrics)
	}
}

func TestDecideAllInvalidRankKeysGoesToExploration(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	policy := WorkloadPolicy{
		ID: "numeric-explore", Workload: numericWorkload, TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		RankKeys: []RankKey{
			{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
			{Metric: MetricLossRate, Direction: LowerIsBetter, Aggregation: AggMean},
		},
	}
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return base }
	eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
	if err != nil {
		t.Fatal(err)
	}
	good := NewPathCandidate(testPath(t, "good.example", ""))
	addMetric(&good, MetricRTTp50, 10, base)
	addMetric(&good, MetricLossRate, 0.01, base)
	bad := NewPathCandidate(testPath(t, "bad.example", ""))
	addMetric(&bad, MetricRTTp50, math.NaN(), base)
	addMetric(&bad, MetricLossRate, math.Inf(1), base)

	rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{good, bad})
	if err != nil {
		t.Fatal(err)
	}
	assertFiniteOutput(t, rec)
	if rec.Selected == nil || rec.Selected.Path.ID != good.Path.ID {
		t.Fatalf("good candidate must be selected: %+v", rec.Selected)
	}
	if len(rec.Exploration) != 1 || rec.Exploration[0].Path.ID != bad.Path.ID {
		t.Fatalf("all-invalid candidate must enter exploration, got %+v", rec.Exploration)
	}

	// Cold start with only the invalid-rank candidate: provisional exploration,
	// never a healthy candidate.
	cfg2 := DefaultDecisionConfig()
	cfg2.Now = func() time.Time { return base }
	eng2, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg2)
	if err != nil {
		t.Fatal(err)
	}
	rec2, err := eng2.Decide("t", numericWorkload, 1, []PathCandidate{bad})
	if err != nil {
		t.Fatal(err)
	}
	assertFiniteOutput(t, rec2)
	if rec2.Selected == nil || !rec2.Provisional || len(rec2.Exploration) != 1 {
		t.Fatalf("cold start with invalid data must be provisional exploration: %+v", rec2)
	}
}

// ---------------------------------------------------------------------------
// Property test / fuzz over DecisionEngine with non-finite values
// ---------------------------------------------------------------------------

func numericValuePool(rng *rand.Rand) float64 {
	switch rng.Intn(12) {
	case 0:
		return math.NaN()
	case 1:
		return math.Inf(1)
	case 2:
		return math.Inf(-1)
	case 3:
		return math.Copysign(0, -1)
	case 4:
		return 0
	case 5:
		return math.MaxFloat64
	case 6:
		return -math.MaxFloat64
	case 7:
		return math.SmallestNonzeroFloat64
	default:
		return float64(rng.Intn(21) - 10)
	}
}

func TestDecisionEngineNonFiniteProperty(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	rng := rand.New(rand.NewSource(20261223))
	metrics := []string{MetricRTTp50, MetricLossRate, MetricJitter, MetricThroughputDown}
	for iter := 0; iter < 400; iter++ {
		policy := WorkloadPolicy{
			ID: "numeric-prop", Workload: numericWorkload, TopN: 1 + rng.Intn(3),
			MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
			RankKeys: []RankKey{
				{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
				{Metric: MetricLossRate, Direction: LowerIsBetter, Aggregation: AggMean},
			},
			WeightMetric: MetricThroughputDown, WeightDirection: HigherIsBetter,
		}
		if rng.Intn(2) == 0 {
			policy.Constraints = []Constraint{{Kind: ConstraintPresent, Metric: MetricLossRate}}
		}
		cfg := DefaultDecisionConfig()
		cfg.Now = func() time.Time { return base }
		cfg.SwitchMargin = []float64{0, 0.1, 0.5}[rng.Intn(3)]
		cfg.MinDwell = 0
		cfg.Cooldown = 0
		cfg.Confirmations = 1 + rng.Intn(2)
		eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
		if err != nil {
			t.Fatal(err)
		}
		n := 1 + rng.Intn(6)
		cands := make([]PathCandidate, n)
		for i := range cands {
			c := NewPathCandidate(testPath(t, "p.example", []string{"", "e1", "e2", "e3", "e4", "e5"}[i]))
			for _, m := range metrics {
				if rng.Intn(4) == 0 {
					continue // missing
				}
				v := numericValuePool(rng)
				conf := []float64{1, 0.5, 0.1, math.NaN()}[rng.Intn(4)]
				addMetricConf(&c, m, v, conf, base)
			}
			cands[i] = c
		}
		rec, err := eng.Decide("t", numericWorkload, 1, cands)
		if err != nil {
			t.Fatalf("iter %d: Decide error: %v", iter, err)
		}
		assertFiniteOutput(t, rec)
		// Repeated invocation with identical inputs/now must not panic and must
		// keep output invariants.
		rec2, err := eng.Decide("t", numericWorkload, 1, cands)
		if err != nil {
			t.Fatalf("iter %d: second Decide error: %v", iter, err)
		}
		assertFiniteOutput(t, rec2)
		// Fresh engine with the same inputs must produce the same selection set.
		engB, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
		if err != nil {
			t.Fatal(err)
		}
		recB, err := engB.Decide("t", numericWorkload, 1, cands)
		if err != nil {
			t.Fatal(err)
		}
		assertFiniteOutput(t, recB)
		if (rec.Selected == nil) != (recB.Selected == nil) ||
			(rec.Selected != nil && rec.Selected.Path.ID != recB.Selected.Path.ID) {
			t.Fatalf("iter %d: non-deterministic selection", iter)
		}
	}
}

func FuzzDecideNonFinite(f *testing.F) {
	f.Add(int64(1), uint8(4), uint8(3), uint16(0xbeef))
	f.Add(int64(7), uint8(6), uint8(2), uint16(0x1234))
	f.Add(int64(99), uint8(8), uint8(4), uint16(0xffff))
	f.Fuzz(func(t *testing.T, seed int64, nRaw, mRaw uint8, missBits uint16) {
		base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
		n := 1 + int(nRaw)%6
		_ = mRaw
		rng := rand.New(rand.NewSource(seed))
		policy := WorkloadPolicy{
			ID: "fuzz-numeric", Workload: numericWorkload, TopN: 3,
			MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
			RankKeys: []RankKey{
				{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
				{Metric: MetricLossRate, Direction: LowerIsBetter, Aggregation: AggMean},
			},
			WeightMetric: MetricThroughputDown, WeightDirection: HigherIsBetter,
		}
		cfg := DefaultDecisionConfig()
		cfg.Now = func() time.Time { return base }
		eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
		if err != nil {
			t.Fatal(err)
		}
		metrics := []string{MetricRTTp50, MetricLossRate, MetricJitter, MetricThroughputDown}
		cands := make([]PathCandidate, n)
		for i := range cands {
			c := NewPathCandidate(testPath(t, "p.example", []string{"", "e1", "e2", "e3", "e4", "e5"}[i]))
			for j, m := range metrics {
				if (missBits>>uint((i*len(metrics)+j)%16))&1 == 1 {
					continue
				}
				v := numericValuePool(rng)
				addMetricConf(&c, m, v, []float64{1, 0.5, 0.1, math.NaN()}[rng.Intn(4)], base)
			}
			cands[i] = c
		}
		rec, err := eng.Decide("t", numericWorkload, 1, cands)
		if err != nil {
			t.Fatalf("Decide error: %v", err)
		}
		assertFiniteOutput(t, rec)
	})
}

// ---------------------------------------------------------------------------
// DecisionConfig threshold validation (round 4)
// ---------------------------------------------------------------------------

func TestDecisionConfigValidate(t *testing.T) {
	base := DefaultDecisionConfig()
	if err := base.Validate(); err != nil {
		t.Fatalf("default config rejected: %v", err)
	}
	// Zero-value config: MinConfidence=0 and SwitchMargin=0 are legal finite
	// boundaries with existing meanings (no gate / any gain passes).
	if err := (DecisionConfig{}).Validate(); err != nil {
		t.Fatalf("zero-value config rejected: %v", err)
	}
	valid := []DecisionConfig{
		{MinConfidence: 0, SwitchMargin: 0},
		{MinConfidence: 1, SwitchMargin: 1},
		{MinConfidence: 0.3, SwitchMargin: 0.15},
		{MinConfidence: math.SmallestNonzeroFloat64, SwitchMargin: 1},
	}
	for i, cfg := range valid {
		if err := cfg.Validate(); err != nil {
			t.Fatalf("valid[%d] rejected: %v", i, err)
		}
	}
	invalid := []struct {
		name   string
		mutate func(*DecisionConfig)
	}{
		{"MinConfidence NaN", func(c *DecisionConfig) { c.MinConfidence = math.NaN() }},
		{"MinConfidence +Inf", func(c *DecisionConfig) { c.MinConfidence = math.Inf(1) }},
		{"MinConfidence -Inf", func(c *DecisionConfig) { c.MinConfidence = math.Inf(-1) }},
		{"MinConfidence >1", func(c *DecisionConfig) { c.MinConfidence = 1.01 }},
		{"MinConfidence <0", func(c *DecisionConfig) { c.MinConfidence = -0.01 }},
		{"SwitchMargin NaN", func(c *DecisionConfig) { c.SwitchMargin = math.NaN() }},
		{"SwitchMargin +Inf", func(c *DecisionConfig) { c.SwitchMargin = math.Inf(1) }},
		{"SwitchMargin -Inf", func(c *DecisionConfig) { c.SwitchMargin = math.Inf(-1) }},
		{"SwitchMargin >1", func(c *DecisionConfig) { c.SwitchMargin = 2 }},
		{"SwitchMargin <0", func(c *DecisionConfig) { c.SwitchMargin = -0.5 }},
	}
	for _, tc := range invalid {
		cfg := DefaultDecisionConfig()
		tc.mutate(&cfg)
		if err := cfg.Validate(); err == nil {
			t.Fatalf("%s accepted", tc.name)
		}
	}
}

func TestNewDecisionEngineCheckedRejectsNonFiniteThresholds(t *testing.T) {
	mutators := []func(*DecisionConfig){
		func(c *DecisionConfig) { c.MinConfidence = math.NaN() },
		func(c *DecisionConfig) { c.MinConfidence = math.Inf(1) },
		func(c *DecisionConfig) { c.MinConfidence = math.Inf(-1) },
		func(c *DecisionConfig) { c.SwitchMargin = math.NaN() },
		func(c *DecisionConfig) { c.SwitchMargin = math.Inf(1) },
		func(c *DecisionConfig) { c.SwitchMargin = math.Inf(-1) },
		func(c *DecisionConfig) { c.MinConfidence = math.NaN(); c.SwitchMargin = math.NaN() },
	}
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	for i, mutate := range mutators {
		cfg := DefaultDecisionConfig()
		cfg.Now = func() time.Time { return now }
		mutate(&cfg)
		eng, err := NewDecisionEngineChecked(NewPolicyRegistry(), cfg)
		if err == nil || eng != nil {
			t.Fatalf("case %d: checked constructor must return (nil, error), got (%v, %v)", i, eng, err)
		}
		if !strings.Contains(err.Error(), "invalid decision configuration") {
			t.Fatalf("case %d: error = %v", i, err)
		}
		// Legacy constructor keeps its signature and defers the same error to
		// Decide without touching runtime state.
		legacy := NewDecisionEngine(NewPolicyRegistry(), cfg)
		if legacy == nil {
			t.Fatalf("case %d: legacy constructor returned nil", i)
		}
		a := NewPathCandidate(testPath(t, "cfg.example", ""))
		addMetric(&a, MetricRTTp50, 10, now)
		addMetric(&a, MetricLossRate, 0.01, now)
		if _, err := legacy.Decide("t", domain.WorkloadOnlineGame, 1, []PathCandidate{a}); err == nil {
			t.Fatalf("case %d: legacy Decide must report initialization error", i)
		}
		if len(legacy.paths) != 0 || len(legacy.targets) != 0 {
			t.Fatalf("case %d: Decide mutated runtime state despite initErr", i)
		}
	}
}

// TestNaNMinConfidenceCannotBypassGate is the red-green proof for the
// MinConfidence=NaN bypass: with the old unchecked path a confidence-0.1
// candidate reached the eligible set (Decide selected it as healthy), because
// `confidence < NaN` is always false. With validation the engine refuses to
// decide at all.
func TestNaNMinConfidenceCannotBypassGate(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	low := NewPathCandidate(testPath(t, "lowconf.example", ""))
	prov := domain.Provenance{PathID: low.Path.ID, Source: domain.SourceActiveProbe, Observer: "local", Scope: domain.ScopePathEndToEnd}
	o := domain.NewMeasuredObservation(MetricRTTp50, 20, "ms", now, prov)
	o.Confidence = 0.1 // below the 0.3 default gate
	low.AddObservation(o)
	addMetric(&low, MetricLossRate, 0.001, now)
	addMetric(&low, MetricRTTp95, 25, now)
	addMetric(&low, MetricJitter, 1, now)

	// Baseline (finite gate): the candidate goes to Exploration, never Selected
	// as a verified path.
	gate := engineWithNow(now, nil)
	rec, err := gate.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{low})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected != nil && !rec.Provisional {
		t.Fatalf("finite gate must not select a low-confidence candidate as verified: %+v", rec)
	}

	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.MinConfidence = math.NaN()
	if _, err := NewDecisionEngineChecked(NewPolicyRegistry(), cfg); err == nil {
		t.Fatal("NaN MinConfidence accepted")
	}
	legacy := NewDecisionEngine(NewPolicyRegistry(), cfg)
	if _, err := legacy.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{low}); err == nil {
		t.Fatal("NaN MinConfidence gate must not be usable")
	}
}

// TestNaNMarginCannotBypassSwitchGate proves the SwitchMargin=NaN bypass:
// `gain < NaN` is always false, so the old code fell through to dwell/cooldown/
// confirmation and could switch on a candidate that does not beat the margin.
// The validated engine refuses to decide.
func TestNaNMarginCannotBypassSwitchGate(t *testing.T) {
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return base }
	cfg.SwitchMargin = math.NaN()
	cfg.MinDwell = 0
	cfg.Cooldown = 0
	cfg.Confirmations = 1
	eng, err := NewDecisionEngineChecked(NewPolicyRegistry(), cfg)
	if err == nil || eng != nil {
		t.Fatalf("NaN SwitchMargin must fail construction: eng=%v err=%v", eng, err)
	}
	legacy := NewDecisionEngine(NewPolicyRegistry(), cfg)
	a := NewPathCandidate(testPath(t, "m-a.example", ""))
	b := NewPathCandidate(testPath(t, "m-b.example", ""))
	addMetric(&a, MetricRTTp50, 100, base)
	addMetric(&a, MetricLossRate, 0.001, base)
	addMetric(&a, MetricRTTp95, 110, base)
	addMetric(&a, MetricJitter, 2, base)
	addMetric(&b, MetricRTTp50, 150, base)
	addMetric(&b, MetricLossRate, 0.001, base)
	addMetric(&b, MetricRTTp95, 160, base)
	addMetric(&b, MetricJitter, 2, base)
	if _, err := legacy.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{a, b}); err == nil {
		t.Fatal("NaN SwitchMargin must be reported by Decide")
	}
	// Finite contrast: with the default 0.15 margin the 50%-better candidate
	// behaves through the normal gate chain (existing tests cover switching);
	// here we only assert the engine still decides normally.
	finite := engineWithNow(base, func(c *DecisionConfig) { c.MinDwell = 0 })
	if _, err := finite.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{a, b}); err != nil {
		t.Fatalf("finite margin engine must decide: %v", err)
	}
}

// TestPolicyFallbackToInvalidConfigRejected covers the policy/global fallback:
// a policy MinConfidence of 0 falls back to cfg.MinConfidence, and that
// fallback target must itself be valid (enforced at construction).
func TestPolicyFallbackToInvalidConfigRejected(t *testing.T) {
	now := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	policy := WorkloadPolicy{
		ID: "fallback", Workload: "fallback_workload", TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0, DecisionTTL: 30 * time.Second,
		RankKeys: []RankKey{{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50}},
	}
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.MinConfidence = math.Inf(1) // would become the effective gate via fallback
	if _, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg); err == nil {
		t.Fatal("fallback target must be validated at construction")
	}
	// Finite fallback works: policy 0 -> cfg 0.3 applied normally.
	cfg2 := DefaultDecisionConfig()
	cfg2.Now = func() time.Time { return now }
	eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg2)
	if err != nil {
		t.Fatal(err)
	}
	c := NewPathCandidate(testPath(t, "fb.example", ""))
	prov := domain.Provenance{PathID: c.Path.ID, Source: domain.SourceActiveProbe, Observer: "local", Scope: domain.ScopePathEndToEnd}
	o := domain.NewMeasuredObservation(MetricRTTp50, 20, "ms", now, prov)
	o.Confidence = 0.1
	c.AddObservation(o)
	rec, err := eng.Decide("t", "fallback_workload", 1, []PathCandidate{c})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected != nil && !rec.Provisional {
		t.Fatalf("fallback gate 0.3 must route confidence 0.1 away from verified selection: %+v", rec)
	}
	if len(rec.Exploration) == 0 {
		t.Fatalf("low-confidence candidate must go to exploration with fallback gate: %+v", rec)
	}
}

// TestFiniteConfigBehaviorUnchanged guards the [0,1] contract against changing
// existing supported finite behavior: margin 0 and gate 0 still work exactly as
// before (switch on any gain, no confidence gate).
func TestFiniteConfigBehaviorUnchanged(t *testing.T) {
	base := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	now := base
	// A policy MinConfidence of 0 falls back to cfg.MinConfidence, so the zero
	// gate is the effective gate only because this policy does not pin its own
	// value: the built-in general-vpn policy pins 0.3 and would override it.
	policy := WorkloadPolicy{
		ID: "finite-zero", Workload: numericWorkload, TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0, DecisionTTL: 30 * time.Second,
		RankKeys: []RankKey{{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50}},
	}
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.MinConfidence = 0
	cfg.SwitchMargin = 0
	cfg.MinDwell = 0
	cfg.Cooldown = 0
	cfg.Confirmations = 1
	eng, err := NewDecisionEngineChecked(numericRegistry(t, policy), cfg)
	if err != nil {
		t.Fatal(err)
	}
	a := NewPathCandidate(testPath(t, "fin-a.example", ""))
	b := NewPathCandidate(testPath(t, "fin-b.example", ""))
	addMetricConf(&a, MetricRTTp50, 100, 0, now)  // legal zero confidence must pass the zero gate
	addMetricConf(&b, MetricRTTp50, 99.9, 0, now) // marginally better than a
	// Round 1 establishes a as the current path; round 2 exercises the switch-margin branch.
	if _, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{a}); err != nil {
		t.Fatal(err)
	}
	rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{b, a})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Provisional || !rec.Switched {
		t.Fatalf("margin 0 / gate 0 must switch to the better candidate as a verified selection: %+v", rec)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != b.Path.ID {
		t.Fatalf("margin 0 must accept the better candidate immediately: %+v", rec)
	}
}
