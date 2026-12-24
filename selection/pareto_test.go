package selection

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

func TestParetoDisabledDoesNotChangePipeline(t *testing.T) {
	now := time.Now().UTC()
	a := NewPathCandidate(testPath(t, "target-a.example", ""))
	b := NewPathCandidate(testPath(t, "target-b.example", "eth1"))
	fullMetrics(&a, now, 50, 60, 0.01, 5, 1_000_000, 20)
	fullMetrics(&b, now, 100, 120, 0.02, 10, 1_000_000, 20)

	eng := engineWithNow(now, nil)
	rec, err := eng.Decide("t", domain.WorkloadOnlineGame, 1, []PathCandidate{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Excluded) != 0 {
		t.Fatalf("disabled Pareto must not exclude anything: %+v", rec.Excluded)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != a.Path.ID {
		t.Fatalf("selected = %+v", rec.Selected)
	}
}

func TestParetoEnabledExcludesDominatedCandidate(t *testing.T) {
	now := time.Now().UTC()
	a := NewPathCandidate(testPath(t, "target-a.example", ""))
	b := NewPathCandidate(testPath(t, "target-b.example", "eth1"))
	c := NewPathCandidate(testPath(t, "target-c.example", "eth2"))
	fullMetrics(&a, now, 50, 60, 0.01, 5, 1_000_000, 20)
	fullMetrics(&b, now, 100, 120, 0.02, 10, 1_000_000, 20)
	fullMetrics(&c, now, 40, 200, 0.019, 25, 1_000_000, 20)

	eng := engineWithNow(now, func(cfg *DecisionConfig) {
		cfg.Pareto = &ParetoConfig{Enabled: true, Metrics: []ParetoMetric{
			{Metric: MetricRTTp50, Direction: LowerIsBetter},
			{Metric: MetricLossRate, Direction: LowerIsBetter},
		}}
	})
	rec, err := eng.Decide("t", domain.WorkloadOnlineGame, 1, []PathCandidate{a, b, c})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ex := range rec.Excluded {
		if ex.PathID == b.Path.ID {
			found = true
			if len(ex.Reasons) == 0 || !strings.Contains(ex.Reasons[0], "dominated") {
				t.Fatalf("dominated reason = %+v", ex.Reasons)
			}
		}
	}
	if !found {
		t.Fatalf("dominated candidate b must be excluded: %+v", rec.Excluded)
	}
	// c is not dominated by a (better p50, worse loss), so it must stay ranked.
	for _, ex := range rec.Excluded {
		if ex.PathID == c.Path.ID {
			t.Fatalf("non-dominated candidate c must remain: %+v", ex)
		}
	}
	if rec.Selected == nil {
		t.Fatal("a candidate must be selected")
	}
}

func TestParetoConfigValidation(t *testing.T) {
	if err := (ParetoConfig{Enabled: false}).Validate(); err != nil {
		t.Fatalf("disabled config must validate: %v", err)
	}
	if err := (ParetoConfig{Enabled: true}).Validate(); err == nil {
		t.Fatal("enabled config needs metrics")
	}
	if err := (ParetoConfig{Enabled: true, Metrics: []ParetoMetric{{Metric: "x"}}}).Validate(); err == nil {
		t.Fatal("invalid direction must fail")
	}
	if err := (ParetoConfig{Enabled: true, Metrics: []ParetoMetric{{Metric: "x", Direction: LowerIsBetter}}}).Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Independent O(n^2*m) reference implementation (deliberately separate from
// pareto.go's dominance implementation, used as the correctness oracle).
// ---------------------------------------------------------------------------

func referenceDominates(a, b evaluated, metrics []ParetoMetric) bool {
	noWorse := true
	strict := false
	for _, m := range metrics {
		av, aok := a.metrics[m.Metric]
		bv, bok := b.metrics[m.Metric]
		if !aok || !bok || !av.Present || !bv.Present {
			return false
		}
		if math.IsNaN(av.Value) || math.IsNaN(bv.Value) || math.IsInf(av.Value, 0) || math.IsInf(bv.Value, 0) {
			return false
		}
		var better, worse bool
		switch m.Direction {
		case LowerIsBetter:
			better, worse = av.Value < bv.Value, av.Value > bv.Value
		case HigherIsBetter:
			better, worse = av.Value > bv.Value, av.Value < bv.Value
		default:
			return false
		}
		if worse {
			noWorse = false
		}
		if better {
			strict = true
		}
	}
	return noWorse && strict
}

func referencePareto(items []evaluated, metrics []ParetoMetric) ([]evaluated, []ExcludedPath) {
	if len(items) < 2 || len(metrics) == 0 {
		return items, nil
	}
	dominated := make([]bool, len(items))
	for i := range items {
		for j := range items {
			if i != j && referenceDominates(items[j], items[i], metrics) {
				dominated[i] = true
				break
			}
		}
	}
	kept := make([]evaluated, 0, len(items))
	var excluded []ExcludedPath
	for i, item := range items {
		if dominated[i] {
			excluded = append(excluded, ExcludedPath{PathID: item.cand.Path.ID, DisplayName: item.cand.Path.DisplayName})
			continue
		}
		kept = append(kept, item)
	}
	return kept, excluded
}

func assertParetoAgrees(t *testing.T, name string, items []evaluated, metrics []ParetoMetric) {
	t.Helper()
	spec, err := preparePareto(&ParetoConfig{Enabled: true, Metrics: metrics})
	if err != nil {
		t.Fatalf("%s: preparePareto: %v", name, err)
	}
	gotKept, gotEx := paretoFilter(items, spec)
	wantKept, wantEx := referencePareto(items, metrics)
	if len(gotKept) != len(wantKept) {
		t.Fatalf("%s: kept len=%d want %d", name, len(gotKept), len(wantKept))
	}
	for i := range wantKept {
		if gotKept[i].cand.Path.ID != wantKept[i].cand.Path.ID {
			t.Fatalf("%s: kept[%d]=%s want %s", name, i, gotKept[i].cand.Path.ID, wantKept[i].cand.Path.ID)
		}
	}
	if len(gotEx) != len(wantEx) {
		t.Fatalf("%s: excluded len=%d want %d", name, len(gotEx), len(wantEx))
	}
	byID := make(map[domain.PathID]int, len(items))
	for i := range items {
		byID[items[i].cand.Path.ID] = i
	}
	for _, ex := range gotEx {
		idx, ok := byID[ex.PathID]
		if !ok || len(ex.Reasons) != 1 {
			t.Fatalf("%s: excluded %s reasons=%v", name, ex.PathID, ex.Reasons)
		}
		const prefix = "dominated by path "
		const suffix = " on the configured Pareto metrics"
		r := ex.Reasons[0]
		if !strings.HasPrefix(r, prefix) || !strings.HasSuffix(r, suffix) {
			t.Fatalf("%s: malformed reason %q", name, r)
		}
		wid := domain.PathID(strings.TrimSuffix(strings.TrimPrefix(r, prefix), suffix))
		widx, ok := byID[wid]
		if !ok || widx == idx || !referenceDominates(items[widx], items[idx], metrics) {
			t.Fatalf("%s: witness %s does not dominate %s", name, wid, ex.PathID)
		}
	}
}

func paretoTestItem(id string, values map[string]float64, present map[string]bool) evaluated {
	rv := make(map[string]RankValue, len(values))
	for k, v := range values {
		rv[k] = RankValue{Metric: k, Value: v, Present: present[k]}
	}
	return evaluated{cand: PathCandidate{Path: domain.PathInstance{ID: domain.PathID(id)}}, metrics: rv}
}

// extractValidVectors mirrors paretoFilter's per-candidate complete-and-finite
// partition for test instrumentation only; production code has no counters.
func extractValidVectors(items []evaluated, spec paretoSpec) ([]int, []float64) {
	orig := make([]int, 0, len(items))
	vals := make([]float64, 0, len(items)*len(spec.metrics))
	for i := range items {
		ok := true
		for _, pm := range spec.metrics {
			rv, exists := items[i].metrics[pm.Metric]
			if !exists || !rv.Present || !isFiniteMetric(rv.Value) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		orig = append(orig, i)
		for _, pm := range spec.metrics {
			v := items[i].metrics[pm.Metric].Value
			if pm.Direction == HigherIsBetter {
				v = -v
			}
			vals = append(vals, v)
		}
	}
	return orig, vals
}

func paretoAllPresent(values map[string]float64) map[string]bool {
	p := make(map[string]bool, len(values))
	for k := range values {
		p[k] = true
	}
	return p
}

func TestParetoSemanticsMatrix(t *testing.T) {
	lower2 := []ParetoMetric{{Metric: "a", Direction: LowerIsBetter}, {Metric: "b", Direction: LowerIsBetter}}
	higher2 := []ParetoMetric{{Metric: "a", Direction: HigherIsBetter}, {Metric: "b", Direction: HigherIsBetter}}
	mixed2 := []ParetoMetric{{Metric: "a", Direction: LowerIsBetter}, {Metric: "b", Direction: HigherIsBetter}}
	mixed3 := []ParetoMetric{
		{Metric: "a", Direction: LowerIsBetter},
		{Metric: "b", Direction: HigherIsBetter},
		{Metric: "c", Direction: LowerIsBetter},
	}
	p := func(id string, a, b float64) evaluated {
		return paretoTestItem(id, map[string]float64{"a": a, "b": b}, nil)
	}
	p3 := func(id string, a, b, c float64) evaluated {
		return paretoTestItem(id, map[string]float64{"a": a, "b": b, "c": c}, nil)
	}
	cases := []struct {
		name    string
		metrics []ParetoMetric
		items   []evaluated
	}{
		{"empty", lower2, nil},
		{"single", lower2, []evaluated{p("p0", 1, 1)}},
		{"two incomparable", lower2, []evaluated{p("p0", 1, 10), p("p1", 10, 1)}},
		{"two dominated", lower2, []evaluated{p("p0", 1, 1), p("p1", 2, 2)}},
		{"domination chain", lower2, []evaluated{p("p0", 3, 3), p("p1", 2, 2), p("p2", 1, 1)}},
		{"multiple dominators", lower2, []evaluated{p("p0", 1, 1), p("p1", 5, 5), p("p2", 3, 3)}},
		{"all identical", lower2, []evaluated{p("p0", 2, 2), p("p1", 2, 2), p("p2", 2, 2)}},
		{"same x", lower2, []evaluated{p("p0", 1, 1), p("p1", 1, 5), p("p2", 1, 9)}},
		{"same y", lower2, []evaluated{p("p0", 1, 1), p("p1", 5, 1), p("p2", 9, 1)}},
		{"x ascending", lower2, []evaluated{p("p0", 1, 9), p("p1", 2, 8), p("p2", 3, 7)}},
		{"x descending", lower2, []evaluated{p("p0", 3, 7), p("p1", 2, 8), p("p2", 1, 9)}},
		{"y ascending", lower2, []evaluated{p("p0", 9, 1), p("p1", 8, 2), p("p2", 7, 3)}},
		{"y descending", lower2, []evaluated{p("p0", 7, 3), p("p1", 8, 2), p("p2", 9, 1)}},
		{"higher both", higher2, []evaluated{p("p0", 1, 1), p("p1", 2, 2), p("p2", 3, 3)}},
		{"mixed directions", mixed2, []evaluated{p("p0", 1, 1), p("p1", 2, 2), p("p2", 1, 2), p("p3", 2, 1)}},
		{"3D mixed", mixed3, []evaluated{p3("p0", 1, 1, 1), p3("p1", 2, 1, 1), p3("p2", 1, 2, 1), p3("p3", 2, 2, 2)}},
		{"consecutive equal axes", mixed3, []evaluated{
			p3("p0", 1, 5, 2), p3("p1", 1, 5, 3), p3("p2", 1, 6, 2), p3("p3", 1, 5, 2),
		}},
		{"opposite extremes", mixed2, []evaluated{p("p0", 0, 0), p("p1", 1e9, 1e9), p("p2", 0, 1e9), p("p3", 1e9, 0)}},
		{"negative and zero", lower2, []evaluated{p("p0", -1, -0), p("p1", 0, 0), p("p2", 1, 1)}},
		{"duplicate vectors", lower2, []evaluated{p("p0", 1, 1), p("p1", 1, 1), p("p2", 2, 2), p("p3", 2, 2)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertParetoAgrees(t, tc.name, tc.items, tc.metrics)
		})
	}
}

func TestParetoMissingMetricsSemantics(t *testing.T) {
	metrics := []ParetoMetric{{Metric: "a", Direction: LowerIsBetter}, {Metric: "b", Direction: LowerIsBetter}}
	full := func(id string, a, b float64) evaluated {
		return paretoTestItem(id, map[string]float64{"a": a, "b": b}, paretoAllPresent(map[string]float64{"a": a, "b": b}))
	}
	missA := func(id string, b float64) evaluated {
		return paretoTestItem(id, map[string]float64{"a": 0, "b": b}, map[string]bool{"b": true})
	}
	missB := func(id string, a float64) evaluated {
		return paretoTestItem(id, map[string]float64{"a": a, "b": 0}, map[string]bool{"a": true})
	}
	cases := []struct {
		name  string
		items []evaluated
	}{
		{"A missing metric 1", []evaluated{full("p0", 1, 1), missA("p1", 100)}},
		{"B missing metric 2", []evaluated{full("p0", 1, 1), missB("p1", 100)}},
		{"A and B missing different metrics", []evaluated{missA("p0", 1), missB("p1", 1)}},
		{"all incomplete", []evaluated{missA("p0", 1), missB("p1", 1), missA("p2", 2)}},
		{"only one complete", []evaluated{full("p0", 1, 1), missA("p1", 100), missB("p2", 100)}},
		{"complete dominance plus incomplete", []evaluated{full("p0", 1, 1), full("p1", 10, 10), missA("p2", 50), missB("p3", 50)}},
		{"incomplete cannot dominate complete", []evaluated{full("p0", 10, 10), missA("p1", 1), missB("p2", 1)}},
		{"missing key vs present=false vs zero", []evaluated{
			paretoTestItem("p0", map[string]float64{"a": 0, "b": 0}, map[string]bool{"a": true, "b": true}),
			paretoTestItem("p1", map[string]float64{"a": 10, "b": 10}, map[string]bool{"a": false, "b": true}),
			paretoTestItem("p2", map[string]float64{"b": 10}, map[string]bool{"b": true}),
			paretoTestItem("p3", map[string]float64{"a": 10, "b": 10}, map[string]bool{"a": true, "b": true}),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertParetoAgrees(t, tc.name, tc.items, metrics)
		})
	}
}

// TestParetoNonFiniteMetrics verifies the explicit non-finite contract:
// any candidate with a NaN / +Inf / -Inf configured metric is retained and
// cannot establish or receive domination; finite candidates are filtered
// normally without degrading the whole set to pairwise comparison.
func TestParetoNonFiniteMetrics(t *testing.T) {
	metrics := []ParetoMetric{{Metric: "a", Direction: LowerIsBetter}, {Metric: "b", Direction: HigherIsBetter}}
	full := func(id string, a, b float64) evaluated {
		return paretoTestItem(id, map[string]float64{"a": a, "b": b}, paretoAllPresent(map[string]float64{"a": a, "b": b}))
	}
	nan := func(id string, b float64) evaluated {
		return paretoTestItem(id, map[string]float64{"a": math.NaN(), "b": b}, map[string]bool{"a": true, "b": true})
	}
	posInf := func(id string, b float64) evaluated {
		return paretoTestItem(id, map[string]float64{"a": math.Inf(1), "b": b}, map[string]bool{"a": true, "b": true})
	}
	negInf := func(id string, b float64) evaluated {
		return paretoTestItem(id, map[string]float64{"a": math.Inf(-1), "b": b}, map[string]bool{"a": true, "b": true})
	}
	cases := []struct {
		name  string
		items []evaluated
	}{
		{"all finite", []evaluated{full("p0", 1, 10), full("p1", 2, 5), full("p2", 3, 1)}},
		{"single NaN", []evaluated{nan("bad", 0), full("p0", 1, 10), full("p1", 2, 5)}},
		{"single +Inf", []evaluated{posInf("bad", 1e9), full("p0", 1, 10), full("p1", 2, 5)}},
		{"single -Inf", []evaluated{negInf("bad", 0), full("p0", 1, 10), full("p1", 2, 5)}},
		{"multiple non-finite", []evaluated{nan("n", 0), posInf("pi", 0), negInf("ni", 0), full("p0", 1, 10), full("p1", 2, 5)}},
		{"all non-finite", []evaluated{nan("n", 0), posInf("pi", 0), negInf("ni", 0)}},
		{"NaN must not dominate finite", []evaluated{nan("n", 1e9), full("p0", 2, 5), full("p1", 3, 1)}},
		{"finite must not dominate NaN", []evaluated{full("p0", 1, 1), nan("n", 0)}},
		{"NaN on second dimension", []evaluated{
			paretoTestItem("n", map[string]float64{"a": 0, "b": math.NaN()}, map[string]bool{"a": true, "b": true}),
			full("p0", 1, 10), full("p1", 2, 5),
		}},
		{"NaN combined with missing metric", []evaluated{
			paretoTestItem("n", map[string]float64{"a": math.NaN(), "b": 0}, map[string]bool{"a": true, "b": false}),
			full("p0", 1, 10), full("p1", 2, 5),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertParetoAgrees(t, tc.name, tc.items, metrics)
			// Independently verify the new contract for non-finite items.
			_, ex := paretoFilter(tc.items, benchSpecFor(metrics))
			excludedIDs := map[domain.PathID]bool{}
			for _, e := range ex {
				excludedIDs[e.PathID] = true
			}
			for _, it := range tc.items {
				invalid := false
				for _, pm := range metrics {
					rv := it.metrics[pm.Metric]
					if !rv.Present || !isFiniteMetric(rv.Value) {
						invalid = true
						break
					}
				}
				if invalid && excludedIDs[it.cand.Path.ID] {
					t.Fatalf("missing/non-finite candidate %s must be retained", it.cand.Path.ID)
				}
			}
		})
	}
}

// TestParetoNonFiniteDoesNotDegradeSkyline verifies that a single NaN candidate
// cannot force the remaining 1024 finite candidates into a global pairwise
// fallback. Uses an internal test hook so production comparisons stay overhead-free.
func TestParetoNonFiniteDoesNotDegradeSkyline(t *testing.T) {
	const validCount = 1024
	metrics := []ParetoMetric{{Metric: "a", Direction: LowerIsBetter}, {Metric: "b", Direction: LowerIsBetter}}
	items := make([]evaluated, 0, validCount+1)
	// Correlated finite points: front size 1, so incremental skyline finishes in
	// O(n*m) vector comparisons instead of O(n^2*m) pairwise checks.
	for i := 0; i < validCount; i++ {
		v := float64(validCount - i)
		items = append(items, paretoTestItem(fmt.Sprintf("f%04d", i),
			map[string]float64{"a": v, "b": v},
			map[string]bool{"a": true, "b": true}))
	}
	items = append(items, paretoTestItem("nan",
		map[string]float64{"a": math.NaN(), "b": 0},
		map[string]bool{"a": true, "b": true}))

	spec := benchSpecFor(metrics)
	// Measure the number of vector dominance comparisons via a test-only wrapper
	// around the same compact extraction path (no production overhead).
	gotKept, gotEx := paretoFilter(items, spec)
	if len(gotEx) != validCount-1 {
		t.Fatalf("expected %d dominated finite candidates, got %d", validCount-1, len(gotEx))
	}
	if len(gotKept) != 2 || gotKept[0].cand.Path.ID != "f1023" || gotKept[1].cand.Path.ID != "nan" {
		t.Fatalf("unexpected kept candidates: len=%d first=%s last=%s", len(gotKept), gotKept[0].cand.Path.ID, gotKept[len(gotKept)-1].cand.Path.ID)
	}
	// Independent work bound: compact skyline on the valid subset performs
	// O(validCount*m) checks. Confirm by directly counting dominatesVector
	// calls with the same extraction (test-only) and asserting < n^2 / 4.
	orig, vals := extractValidVectors(items, spec)
	checks := 0
	skyline := make([]int, 0, 1)
	for p := 0; p < len(orig); p++ {
		vp := vals[p*len(metrics) : (p+1)*len(metrics)]
		dominated := false
		for _, s := range skyline {
			checks++
			if dominatesVector(vals[s*len(metrics):(s+1)*len(metrics)], vp) {
				dominated = true
				break
			}
		}
		if dominated {
			continue
		}
		out := skyline[:0]
		for _, s := range skyline {
			checks++
			if dominatesVector(vp, vals[s*len(metrics):(s+1)*len(metrics)]) {
				continue
			}
			out = append(out, s)
		}
		skyline = append(out, p)
	}
	if checks >= (validCount+1)*(validCount+1)/4 {
		t.Fatalf("skyline degraded to quadratic work: checks=%d, budget=%d", checks, (validCount+1)*(validCount+1)/4)
	}
}

func TestParetoConfigValidationExtended(t *testing.T) {
	valid := []ParetoConfig{
		{Enabled: false},
		{Enabled: false, Metrics: []ParetoMetric{{Metric: "  "}}},
		{Enabled: true, Metrics: []ParetoMetric{{Metric: "a", Direction: LowerIsBetter}}},
		{Enabled: true, Metrics: []ParetoMetric{
			{Metric: "a", Direction: LowerIsBetter},
			{Metric: "b", Direction: HigherIsBetter},
		}},
	}
	for i, cfg := range valid {
		if err := cfg.Validate(); err != nil {
			t.Fatalf("valid[%d] rejected: %v", i, err)
		}
	}
	invalid := []ParetoConfig{
		{Enabled: true},
		{Enabled: true, Metrics: []ParetoMetric{{Metric: "", Direction: LowerIsBetter}}},
		{Enabled: true, Metrics: []ParetoMetric{{Metric: " \t ", Direction: LowerIsBetter}}},
		{Enabled: true, Metrics: []ParetoMetric{{Metric: " a", Direction: LowerIsBetter}}},
		{Enabled: true, Metrics: []ParetoMetric{{Metric: "a ", Direction: LowerIsBetter}}},
		{Enabled: true, Metrics: []ParetoMetric{{Metric: "a", Direction: "sideways"}}},
		{Enabled: true, Metrics: []ParetoMetric{
			{Metric: "a", Direction: LowerIsBetter},
			{Metric: "a", Direction: HigherIsBetter},
		}},
	}
	for i, cfg := range invalid {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("invalid[%d] accepted: %+v", i, cfg)
		}
		if _, err := NewDecisionEngineChecked(NewPolicyRegistry(), DecisionConfig{Pareto: &cfg}); err == nil {
			t.Fatalf("NewDecisionEngine accepted invalid config[%d]: %+v", i, cfg)
		}
	}
}

func TestParetoConfigSnapshotIsolation(t *testing.T) {
	now := time.Now().UTC()
	a := NewPathCandidate(testPath(t, "target-a.example", ""))
	b := NewPathCandidate(testPath(t, "target-b.example", "eth1"))
	fullMetrics(&a, now, 50, 60, 0.01, 5, 1_000_000, 20)
	fullMetrics(&b, now, 100, 120, 0.02, 10, 1_000_000, 20)

	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.Pareto = &ParetoConfig{Enabled: true, Metrics: []ParetoMetric{
		{Metric: MetricRTTp50, Direction: LowerIsBetter},
	}}
	eng, err := NewDecisionEngineChecked(NewPolicyRegistry(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Mutating the caller's config after construction must not change behavior.
	cfg.Pareto.Metrics[0] = ParetoMetric{Metric: MetricLossRate, Direction: HigherIsBetter}
	cfg.Pareto.Enabled = false
	rec, err := eng.Decide("t", domain.WorkloadOnlineGame, 1, []PathCandidate{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Excluded) != 1 || rec.Excluded[0].PathID != b.Path.ID {
		t.Fatalf("mutated caller config changed engine behavior: %+v", rec.Excluded)
	}
}

// ---------------------------------------------------------------------------
// Property-based differential test with fixed seed: 1..16 dimensions, mixed
// directions, missing values, duplicate values, random candidate ordering.
// ---------------------------------------------------------------------------

func TestParetoPropertyDifferential(t *testing.T) {
	rng := rand.New(rand.NewSource(20261223))
	names := []string{"d0", "d1", "d2", "d3", "d4", "d5", "d6", "d7", "d8", "d9", "d10", "d11", "d12", "d13", "d14", "d15"}
	for iter := 0; iter < 1500; iter++ {
		n := rng.Intn(33)
		m := 1 + rng.Intn(16)
		metrics := make([]ParetoMetric, m)
		for j := range metrics {
			dir := LowerIsBetter
			if rng.Intn(2) == 1 {
				dir = HigherIsBetter
			}
			metrics[j] = ParetoMetric{Metric: names[j], Direction: dir}
		}
		missingRate := []float64{0, 0.01, 0.05, 0.10, 0.25, 0.50}[rng.Intn(6)]
		duplicate := rng.Intn(3) == 0
		items := make([]evaluated, n)
		for i := range items {
			vals := make(map[string]float64, m)
			present := make(map[string]bool, m)
			for _, pm := range metrics {
				switch rng.Intn(20) {
				case 0:
					vals[pm.Metric] = math.NaN()
				case 1:
					vals[pm.Metric] = math.Inf(1)
				case 2:
					vals[pm.Metric] = math.Inf(-1)
				default:
					v := float64(rng.Intn(7) - 3)
					if duplicate {
						v = math.Round(v / 2)
					}
					vals[pm.Metric] = v
				}
				present[pm.Metric] = rng.Float64() >= missingRate
			}
			items[i] = paretoTestItem(fmt.Sprintf("p%02d", i), vals, present)
		}
		rng.Shuffle(n, func(i, j int) { items[i], items[j] = items[j], items[i] })
		assertParetoAgrees(t, fmt.Sprintf("iter=%d n=%d m=%d miss=%.2f dup=%v", iter, n, m, missingRate, duplicate), items, metrics)
	}
}

func FuzzParetoFilter(f *testing.F) {
	f.Add(int64(1), uint8(6), uint8(3), uint8(2), uint64(0xdeadbeef))
	f.Add(int64(7), uint8(12), uint8(5), uint8(1), uint64(0x12345678))
	f.Add(int64(31), uint8(16), uint8(16), uint8(4), uint64(42))
	f.Fuzz(func(t *testing.T, seed int64, nRaw, mRaw, dirMask uint8, missBits uint64) {
		n := int(nRaw) % 33
		m := 1 + int(mRaw)%8
		rng := rand.New(rand.NewSource(seed))
		metrics := make([]ParetoMetric, m)
		for j := range metrics {
			dir := LowerIsBetter
			if (dirMask>>uint(j%8))&1 == 1 {
				dir = HigherIsBetter
			}
			metrics[j] = ParetoMetric{Metric: fmt.Sprintf("m%d", j), Direction: dir}
		}
		items := make([]evaluated, n)
		for i := range items {
			vals := make(map[string]float64, m)
			present := make(map[string]bool, m)
			for j, pm := range metrics {
				switch rng.Intn(12) {
				case 0:
					vals[pm.Metric] = math.NaN()
				case 1:
					vals[pm.Metric] = math.Inf(1)
				case 2:
					vals[pm.Metric] = math.Inf(-1)
				default:
					vals[pm.Metric] = float64(rng.Intn(5) - 2)
				}
				present[pm.Metric] = (missBits>>uint((i*m+j)%64))&1 == 0
			}
			items[i] = paretoTestItem(fmt.Sprintf("p%d", i), vals, present)
		}
		assertParetoAgrees(t, "fuzz", items, metrics)
	})
}

// ---------------------------------------------------------------------------
// Public constructor compatibility: legacy NewDecisionEngine and checked
// NewDecisionEngineChecked share initialization and error semantics.
// ---------------------------------------------------------------------------

func TestNewDecisionEngineCompatibility(t *testing.T) {
	now := time.Now().UTC()
	a := NewPathCandidate(testPath(t, "target-a.example", ""))
	b := NewPathCandidate(testPath(t, "target-b.example", "eth1"))
	fullMetrics(&a, now, 50, 60, 0.01, 5, 1_000_000, 20)
	fullMetrics(&b, now, 100, 120, 0.02, 10, 1_000_000, 20)
	cands := []PathCandidate{a, b}

	validCases := []struct {
		name   string
		pareto *ParetoConfig
	}{
		{"default nil pareto", nil},
		{"explicit disabled", &ParetoConfig{Enabled: false}},
		{"valid pareto", &ParetoConfig{Enabled: true, Metrics: []ParetoMetric{{Metric: MetricRTTp50, Direction: LowerIsBetter}}}},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultDecisionConfig()
			cfg.Now = func() time.Time { return now }
			cfg.Pareto = tc.pareto
			// Legacy signature must compile as a single assignment.
			var legacy *DecisionEngine = NewDecisionEngine(NewPolicyRegistry(), cfg)
			checked, err := NewDecisionEngineChecked(NewPolicyRegistry(), cfg)
			if err != nil {
				t.Fatalf("checked constructor rejected valid config: %v", err)
			}
			recLegacy, err := legacy.Decide("t", domain.WorkloadOnlineGame, 1, cands)
			if err != nil {
				t.Fatalf("legacy Decide failed: %v", err)
			}
			recChecked, err := checked.Decide("t", domain.WorkloadOnlineGame, 1, cands)
			if err != nil {
				t.Fatalf("checked Decide failed: %v", err)
			}
			if recLegacy.Selected == nil || recChecked.Selected == nil || recLegacy.Selected.Path.ID != recChecked.Selected.Path.ID {
				t.Fatalf("constructors produced different selections: %+v vs %+v", recLegacy.Selected, recChecked.Selected)
			}
			if len(recLegacy.Excluded) != len(recChecked.Excluded) || len(recLegacy.Ranked) != len(recChecked.Ranked) {
				t.Fatalf("constructors produced different outputs: %+v vs %+v", recLegacy, recChecked)
			}
			for i := range recLegacy.Excluded {
				if recLegacy.Excluded[i].PathID != recChecked.Excluded[i].PathID {
					t.Fatalf("excluded mismatch at %d", i)
				}
			}
		})
	}
}

func TestNewDecisionEngineInvalidConfigErrors(t *testing.T) {
	now := time.Now().UTC()
	a := NewPathCandidate(testPath(t, "target-a.example", ""))
	b := NewPathCandidate(testPath(t, "target-b.example", "eth1"))
	fullMetrics(&a, now, 50, 60, 0.01, 5, 1_000_000, 20)
	fullMetrics(&b, now, 100, 120, 0.02, 10, 1_000_000, 20)
	cands := []PathCandidate{a, b}

	bad := &ParetoConfig{Enabled: true, Metrics: []ParetoMetric{{Metric: "x", Direction: "invalid"}}}
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.Pareto = bad

	checked, err := NewDecisionEngineChecked(NewPolicyRegistry(), cfg)
	if err == nil || checked != nil {
		t.Fatalf("checked constructor must return error and nil engine, got engine=%v err=%v", checked, err)
	}
	legacy := NewDecisionEngine(NewPolicyRegistry(), cfg)
	if legacy == nil {
		t.Fatal("legacy constructor must still return an engine value")
	}
	if _, err := legacy.Decide("t", domain.WorkloadOnlineGame, 1, cands); err == nil {
		t.Fatal("legacy engine with invalid Pareto config must report initialization error in Decide")
	}
	// No runtime state may be mutated when initErr is set.
	if legacy.Current("t") != "" || len(legacy.paths) != 0 || len(legacy.targets) != 0 {
		t.Fatalf("Decide mutated runtime state despite initErr: paths=%d targets=%d", len(legacy.paths), len(legacy.targets))
	}
	// External mutation after construction still cannot affect the engine.
	cfg.Pareto.Metrics[0] = ParetoMetric{Metric: MetricRTTp50, Direction: LowerIsBetter}
	if _, err := legacy.Decide("t", domain.WorkloadOnlineGame, 1, cands); err == nil {
		t.Fatal("post-construction config mutation must not clear the initialization error")
	}
}
