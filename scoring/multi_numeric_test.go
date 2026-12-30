package scoring

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"
)

// Multi-metric numeric-safety tests (fix/pg1230-multi).
//
// Failure families pinned here:
//   F1 non-finite weights (NaN/+Inf/-Inf) are rejected into Invalid and never
//      pollute another metric's weighted average;
//   F2 invalid ranges (reversed bounds, non-finite bounds) are rejected and
//      never turn a broken metric into a Valid component;
//   F3 freshness exponential underflow never yields a 0/0 Raw; samples whose
//      freshness underflows to zero are not valid evidence and do not satisfy
//      MinSamples;
//   F4 finite weights whose effective sum overflows are rescaled by the largest
//      effective weight so relative proportions are preserved;
//   F5 unrepresentable aggregates (non-finite Raw/effective weight) are
//      rejected into Invalid; no emitted float field is NaN/±Inf (JSON-safe);
//   F6 valid finite extreme values (full-range finite bounds, extreme weights)
//      stay valid and keep their exact ratio;
//   F7 existing finite-normal semantics, ordering and zero/negative weight
//      disabling are unchanged (guard tests);
//   F8 the range→[0,1] mapping has one implementation in this package, the
//      public Normalize: ComputeMulti must not keep a private copy, so every
//      validated (raw, Min, Max) must yield the same position Normalize does
//      (inverted for lower-is-better, then clamped fail-closed). A private
//      re-implementation that drifts from Normalize — such as one that rescales
//      a spanning range Normalize leaves collapsed — turns this red;
//   F9 the weight rescale must be driven by the actual accumulated weight sum,
//      not by a bound on the largest weight: MaxFloat64/3 taken three times is
//      below every such bound yet its sum overflows, while MaxFloat64/2 (twice)
//      and MaxFloat64/4 (four times) divide exactly and stay on the direct path.

func TestComputeMultiPositionMatchesPublicNormalize(t *testing.T) {
	// F8: ComputeMulti keeps no range->[0,1] mapping of its own; every validated
	// (raw, Min, Max) must yield exactly the position the public Normalize
	// gives, inverted for lower-is-better metrics and then clamped fail-closed
	// by clamp01. Reading the oracle from Normalize (instead of pinning
	// constants) keeps this green whatever the public Normalize contract audit
	// settles on for a spanning range, while a private copy that drifts from
	// Normalize turns it red (the removed normalizedPosition rescaled a
	// spanning range that baseline Normalize leaves collapsed).
	now := time.Unix(1700000000, 0).UTC()
	max := math.MaxFloat64
	ranges := []struct {
		name   string
		lo, hi float64
		values []float64
	}{
		{"ordinary", 0, 100, []float64{-10, 0, 25, 50, 100, 250}},
		{"extreme finite", 0, max, []float64{0, max / 4, max / 2, max}},
		{"spanning symmetric", -max, max, []float64{-max, -max / 2, 0, max / 2, max}},
		{"spanning asymmetric low", -max, max / 2, []float64{-max, -max / 2, 0, max / 2, max}},
		{"spanning asymmetric high", -max / 2, max, []float64{-max, -max / 2, 0, max / 2, max}},
		{"subnormal span", 0, math.SmallestNonzeroFloat64, []float64{0, math.SmallestNonzeroFloat64}},
	}
	for _, r := range ranges {
		for _, value := range r.values {
			for _, lower := range []bool{false, true} {
				name := fmt.Sprintf("%s/%g/lower=%v", r.name, value, lower)
				t.Run(name, func(t *testing.T) {
					score := ComputeMulti(
						map[string][]MetricSample{"x": {{Value: value, Valid: true, Timestamp: now}}},
						now,
						MultiConfig{
							Weights:        map[string]float64{"x": 1},
							Ranges:         map[string]MetricRange{"x": {Min: r.lo, Max: r.hi}},
							HigherIsBetter: map[string]bool{"x": !lower},
							MinSamples:     1,
						},
					)
					assertFiniteAndJSON(t, score)
					if len(score.Invalid) != 0 {
						t.Fatalf("Invalid = %v, want none (valid finite range)", score.Invalid)
					}
					c := componentByMetric(t, score, "x")
					if !c.Valid {
						t.Fatalf("component must stay valid: %+v", c)
					}
					want := Normalize(value, r.lo, r.hi)
					if lower {
						want = 1 - want
					}
					want = clamp01(want)
					if c.Normalized < 0 || c.Normalized > 1 {
						t.Fatalf("Normalized = %.17g, want within [0,1]", c.Normalized)
					}
					if c.Normalized != want {
						t.Fatalf("Normalized = %.17g, want %.17g (= clamp01(flip(Normalize(raw, Min, Max))))", c.Normalized, want)
					}
					if score.Value != want {
						t.Fatalf("Value = %.17g, want %.17g", score.Value, want)
					}
				})
			}
		}
	}
}

func TestComputeMultiEqualSplitWeightsKeepRatio(t *testing.T) {
	// F9: MaxFloat64/3 taken three times never exceeds any bound on the largest
	// weight (the first-pass "largest > MaxFloat64/len" pre-check stays false),
	// yet the running sum overflows and the aggregate silently dropped to 0.
	// Assert the real ratio, not just finiteness. MaxFloat64/2 (twice) and
	// MaxFloat64/4 (four times) divide exactly, so their sums stay finite: those
	// two are guard cases that stay green on the baseline.
	now := time.Unix(1700000000, 0).UTC()
	max := math.MaxFloat64
	cases := []struct {
		name      string
		weights   map[string]float64
		values    map[string]float64
		wantValue float64
	}{
		{
			name:    "three at MaxFloat64/3",
			weights: map[string]float64{"a": max / 3, "b": max / 3, "c": max / 3},
			values:  map[string]float64{"a": 100, "b": 50, "c": 0},
			// (1 + 0.5 + 0) / 3
			wantValue: 0.5,
		},
		{
			name:      "three at MaxFloat64/3 skewed low",
			weights:   map[string]float64{"a": max / 3, "b": max / 3, "c": max / 3},
			values:    map[string]float64{"a": 0, "b": 0, "c": 100},
			wantValue: 1.0 / 3.0,
		},
		{
			name:      "two at MaxFloat64/2",
			weights:   map[string]float64{"a": max / 2, "b": max / 2},
			values:    map[string]float64{"a": 100, "b": 0},
			wantValue: 0.5,
		},
		{
			name:      "four at MaxFloat64/4",
			weights:   map[string]float64{"a": max / 4, "b": max / 4, "c": max / 4, "d": max / 4},
			values:    map[string]float64{"a": 100, "b": 75, "c": 50, "d": 25},
			wantValue: 0.625,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ranges := make(map[string]MetricRange, len(tc.weights))
			for m := range tc.weights {
				ranges[m] = MetricRange{Min: 0, Max: 100}
			}
			samples := make(map[string][]MetricSample, len(tc.weights))
			for m, v := range tc.values {
				samples[m] = []MetricSample{{Value: v, Valid: true, Timestamp: now}}
			}
			score := ComputeMulti(samples, now, MultiConfig{
				Weights:    tc.weights,
				Ranges:     ranges,
				MinSamples: 1,
			})
			assertFiniteAndJSON(t, score)
			if len(score.Invalid) != 0 {
				t.Fatalf("Invalid = %v, want none", score.Invalid)
			}
			if math.Abs(score.Value-tc.wantValue) > 1e-12 {
				t.Fatalf("Value = %.17g, want %.17g", score.Value, tc.wantValue)
			}
		})
	}
}

func TestComputeMultiNonFiniteWeightRejectedWithoutPollution(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	samples := map[string][]MetricSample{
		"good":   {{Value: 50, Valid: true, Timestamp: now}},
		"badNaN": {{Value: 50, Valid: true, Timestamp: now}},
		"badInf": {{Value: 50, Valid: true, Timestamp: now}},
		"badNeg": {{Value: 50, Valid: true, Timestamp: now}},
	}
	cfg := MultiConfig{
		Weights: map[string]float64{
			"good":   1,
			"badNaN": math.NaN(),
			"badInf": math.Inf(1),
			"badNeg": math.Inf(-1),
		},
		Ranges: map[string]MetricRange{
			"good":   {Min: 0, Max: 100},
			"badNaN": {Min: 0, Max: 100},
			"badInf": {Min: 0, Max: 100},
			"badNeg": {Min: 0, Max: 100},
		},
		MinSamples: 1,
	}
	score := ComputeMulti(samples, now, cfg)
	assertFiniteAndJSON(t, score)
	if score.Value != 0.5 {
		t.Fatalf("Value = %v, want 0.5 from the only finite-weight metric", score.Value)
	}
	if want := []string{"badInf", "badNaN", "badNeg"}; !equalStrings(score.Invalid, want) {
		t.Fatalf("Invalid = %v, want %v", score.Invalid, want)
	}
	for _, metric := range []string{"badNaN", "badInf", "badNeg"} {
		c := componentByMetric(t, score, metric)
		if c.Valid {
			t.Fatalf("%s must be invalid, got %+v", metric, c)
		}
		if c.Reason == "" {
			t.Fatalf("%s invalid component needs a reason: %+v", metric, c)
		}
	}
	good := componentByMetric(t, score, "good")
	if !good.Valid || good.Normalized != 0.5 {
		t.Fatalf("good component = %+v, want Valid with Normalized 0.5", good)
	}
}

func TestComputeMultiInvalidRangeRejected(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	cases := []struct {
		name string
		rng  MetricRange
	}{
		{"reversed", MetricRange{Min: 100, Max: 0}},
		{"min NaN", MetricRange{Min: math.NaN(), Max: 100}},
		{"max NaN", MetricRange{Min: 0, Max: math.NaN()}},
		{"min +Inf", MetricRange{Min: math.Inf(1), Max: 100}},
		{"max +Inf", MetricRange{Min: 0, Max: math.Inf(1)}},
		{"both +Inf", MetricRange{Min: math.Inf(1), Max: math.Inf(1)}},
		{"min -Inf", MetricRange{Min: math.Inf(-1), Max: 100}},
		{"max -Inf", MetricRange{Min: 0, Max: math.Inf(-1)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			score := ComputeMulti(
				map[string][]MetricSample{"rtt": {{Value: 50, Valid: true, Timestamp: now}}},
				now,
				MultiConfig{
					Weights:    map[string]float64{"rtt": 1},
					Ranges:     map[string]MetricRange{"rtt": tc.rng},
					MinSamples: 1,
				},
			)
			assertFiniteAndJSON(t, score)
			if len(score.Invalid) != 1 || score.Invalid[0] != "rtt" {
				t.Fatalf("Invalid = %v, want [rtt]", score.Invalid)
			}
			if score.Value != 0 {
				t.Fatalf("Value = %v, want 0 when no metric is valid", score.Value)
			}
			c := componentByMetric(t, score, "rtt")
			if c.Valid {
				t.Fatalf("invalid range %+v must not yield a Valid component: %+v", tc.rng, c)
			}
			if c.Reason == "" {
				t.Fatalf("invalid range component needs a reason: %+v", c)
			}
		})
	}
}

func TestComputeMultiFreshnessUnderflowIsInvalidNotNaN(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	score := ComputeMulti(
		map[string][]MetricSample{"rtt": {{Value: 50, Valid: true, Timestamp: now.Add(-time.Hour)}}},
		now,
		MultiConfig{
			Weights:    map[string]float64{"rtt": 1},
			Ranges:     map[string]MetricRange{"rtt": {Min: 0, Max: 100}},
			Freshness:  time.Second, // exp(-3600) underflows to 0
			MinSamples: 1,
		},
	)
	assertFiniteAndJSON(t, score)
	if len(score.Invalid) != 1 || score.Invalid[0] != "rtt" {
		t.Fatalf("Invalid = %v, want [rtt]", score.Invalid)
	}
	if score.SampleCount != 0 {
		t.Fatalf("SampleCount = %d, want 0 (stale sample contributes nothing)", score.SampleCount)
	}
	if score.Value != 0 {
		t.Fatalf("Value = %v, want 0", score.Value)
	}
	c := componentByMetric(t, score, "rtt")
	if c.Valid {
		t.Fatalf("zero-evidence component must be invalid: %+v", c)
	}
	if c.Reason == "" {
		t.Fatalf("zero-evidence component needs a reason: %+v", c)
	}
}

func TestComputeMultiStaleSamplesDoNotSatisfyMinSamples(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	fresh := MetricSample{Value: 20, Valid: true, Timestamp: now}
	stale := MetricSample{Value: 100, Valid: true, Timestamp: now.Add(-time.Hour)}
	cfg := MultiConfig{
		Weights:    map[string]float64{"rtt": 1},
		Ranges:     map[string]MetricRange{"rtt": {Min: 0, Max: 100}},
		Freshness:  time.Second, // stale freshness underflows to 0
		MinSamples: 2,
	}
	samples := map[string][]MetricSample{"rtt": {fresh, stale}}

	score := ComputeMulti(samples, now, cfg)
	assertFiniteAndJSON(t, score)
	if len(score.Invalid) != 1 || score.Invalid[0] != "rtt" {
		t.Fatalf("Invalid = %v, want [rtt] (stale sample must not satisfy MinSamples)", score.Invalid)
	}
	if score.SampleCount != 0 {
		t.Fatalf("SampleCount = %d, want 0", score.SampleCount)
	}

	cfg.MinSamples = 1
	score = ComputeMulti(samples, now, cfg)
	assertFiniteAndJSON(t, score)
	if len(score.Invalid) != 0 {
		t.Fatalf("Invalid = %v, want none with one contributing sample", score.Invalid)
	}
	if score.SampleCount != 1 {
		t.Fatalf("SampleCount = %d, want 1 (stale sample is not valid evidence)", score.SampleCount)
	}
	c := componentByMetric(t, score, "rtt")
	if !c.Valid || c.Raw != 20 || c.Normalized != 0.2 {
		t.Fatalf("component = %+v, want Valid Raw 20 Normalized 0.2", c)
	}
}

func TestComputeMultiWeightOverflowPreservesProportions(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	max := math.MaxFloat64
	cases := []struct {
		name      string
		weights   map[string]float64
		samples   map[string][]MetricSample
		wantValue float64
	}{
		{
			name:    "two huge weights 2:1 high",
			weights: map[string]float64{"a": max, "b": max / 2},
			samples: map[string][]MetricSample{
				"a": {{Value: 100, Valid: true, Timestamp: now}}, // normalized 1
				"b": {{Value: 0, Valid: true, Timestamp: now}},   // normalized 0
			},
			wantValue: 1 / 1.5,
		},
		{
			name:    "two huge weights 2:1 low",
			weights: map[string]float64{"a": max, "b": max / 2},
			samples: map[string][]MetricSample{
				"a": {{Value: 0, Valid: true, Timestamp: now}},
				"b": {{Value: 100, Valid: true, Timestamp: now}},
			},
			wantValue: 0.5 / 1.5,
		},
		{
			name:    "three equal huge weights",
			weights: map[string]float64{"a": max, "b": max, "c": max},
			samples: map[string][]MetricSample{
				"a": {{Value: 100, Valid: true, Timestamp: now}},
				"b": {{Value: 50, Valid: true, Timestamp: now}},
				"c": {{Value: 0, Valid: true, Timestamp: now}},
			},
			wantValue: (1 + 0.5 + 0) / 3,
		},
		{
			name:    "finite extreme 5:1 ratio",
			weights: map[string]float64{"a": 1.5e308, "b": 3e307}, // sum 1.8e308 > MaxFloat64
			samples: map[string][]MetricSample{
				"a": {{Value: 100, Valid: true, Timestamp: now}},
				"b": {{Value: 0, Valid: true, Timestamp: now}},
			},
			wantValue: 1 / 1.2,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ranges := make(map[string]MetricRange, len(tc.weights))
			for m := range tc.weights {
				ranges[m] = MetricRange{Min: 0, Max: 100}
			}
			score := ComputeMulti(tc.samples, now, MultiConfig{
				Weights:    tc.weights,
				Ranges:     ranges,
				MinSamples: 1,
			})
			assertFiniteAndJSON(t, score)
			if len(score.Invalid) != 0 {
				t.Fatalf("Invalid = %v, want none", score.Invalid)
			}
			if math.Abs(score.Value-tc.wantValue) > 1e-12 {
				t.Fatalf("Value = %.17g, want %.17g", score.Value, tc.wantValue)
			}
		})
	}
}

func TestComputeMultiUnrepresentableAggregateRejected(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	max := math.MaxFloat64
	score := ComputeMulti(
		map[string][]MetricSample{"x": {
			{Value: max, Valid: true, Timestamp: now},
			{Value: max, Valid: true, Timestamp: now},
		}},
		now,
		MultiConfig{
			Weights:    map[string]float64{"x": 1},
			Ranges:     map[string]MetricRange{"x": {Min: 0, Max: max}},
			MinSamples: 1,
		},
	)
	assertFiniteAndJSON(t, score)
	if len(score.Invalid) != 1 || score.Invalid[0] != "x" {
		t.Fatalf("Invalid = %v, want [x] (sum of MaxFloat64 samples overflows)", score.Invalid)
	}
	if score.Value != 0 {
		t.Fatalf("Value = %v, want 0", score.Value)
	}
	c := componentByMetric(t, score, "x")
	if c.Valid {
		t.Fatalf("unrepresentable aggregate must not be Valid: %+v", c)
	}
	if c.Reason == "" {
		t.Fatalf("unrepresentable aggregate needs a reason: %+v", c)
	}
}

func TestComputeMultiEffectiveWeightUnderflowRejected(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	// Smallest positive subnormal weight times exp(-1) freshness underflows to
	// zero: a Valid component with zero effective weight would silently
	// contribute nothing.
	score := ComputeMulti(
		map[string][]MetricSample{"x": {{Value: 50, Valid: true, Timestamp: now.Add(-time.Second)}}},
		now,
		MultiConfig{
			Weights:    map[string]float64{"x": math.SmallestNonzeroFloat64},
			Ranges:     map[string]MetricRange{"x": {Min: 0, Max: 100}},
			Freshness:  time.Second,
			MinSamples: 1,
		},
	)
	assertFiniteAndJSON(t, score)
	if len(score.Invalid) != 1 || score.Invalid[0] != "x" {
		t.Fatalf("Invalid = %v, want [x] (effective weight underflowed to zero)", score.Invalid)
	}
	c := componentByMetric(t, score, "x")
	if c.Valid {
		t.Fatalf("zero effective weight must not be Valid: %+v", c)
	}
	if c.Reason == "" {
		t.Fatalf("zero effective weight needs a reason: %+v", c)
	}
}

func TestComputeMultiExtremeFiniteRangeKeepsExactRatio(t *testing.T) {
	// Guard: a valid finite range with extreme finite values must stay Valid with
	// its exact ratio. Over-rejecting legitimate extreme values is a regression.
	now := time.Unix(1700000000, 0).UTC()
	max := math.MaxFloat64
	cases := []struct {
		name     string
		value    float64
		wantNorm float64
	}{
		{"min bound", 0, 0},
		{"max bound", max, 1},
		{"midpoint", max / 2, 0.5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			score := ComputeMulti(
				map[string][]MetricSample{"x": {{Value: tc.value, Valid: true, Timestamp: now}}},
				now,
				MultiConfig{
					Weights:    map[string]float64{"x": 1},
					Ranges:     map[string]MetricRange{"x": {Min: 0, Max: max}},
					MinSamples: 1,
				},
			)
			assertFiniteAndJSON(t, score)
			if len(score.Invalid) != 0 {
				t.Fatalf("Invalid = %v, want none", score.Invalid)
			}
			c := componentByMetric(t, score, "x")
			if !c.Valid {
				t.Fatalf("extreme finite value must stay valid: %+v", c)
			}
			if c.Raw != tc.value {
				t.Fatalf("Raw = %v, want %v", c.Raw, tc.value)
			}
			if c.Normalized != tc.wantNorm {
				t.Fatalf("Normalized = %v, want %v", c.Normalized, tc.wantNorm)
			}
			if score.Value != tc.wantNorm {
				t.Fatalf("Value = %v, want %v", score.Value, tc.wantNorm)
			}
		})
	}
}

func TestComputeMultiExtremeFiniteBoundsStillValid(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	max := math.MaxFloat64
	score := ComputeMulti(
		map[string][]MetricSample{
			"high": {{Value: max, Valid: true, Timestamp: now}},
			"low":  {{Value: 0, Valid: true, Timestamp: now}},
		},
		now,
		MultiConfig{
			Weights: map[string]float64{"high": max, "low": max},
			Ranges: map[string]MetricRange{
				"high": {Min: 0, Max: max},
				"low":  {Min: 0, Max: max},
			},
			HigherIsBetter: map[string]bool{"high": true, "low": false},
			MinSamples:     1,
		},
	)
	assertFiniteAndJSON(t, score)
	if len(score.Invalid) != 0 {
		t.Fatalf("Invalid = %v, want none", score.Invalid)
	}
	// high: (max-0)/max = 1; low: 1-(0/max) = 1; equal extreme weights -> 1.
	if score.Value != 1 {
		t.Fatalf("Value = %v, want 1", score.Value)
	}
}

func TestComputeMultiZeroAndNegativeWeightsDisabled(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	score := ComputeMulti(
		map[string][]MetricSample{
			"zero": {{Value: 100, Valid: true, Timestamp: now}},
			"neg":  {{Value: 100, Valid: true, Timestamp: now}},
			"good": {{Value: 50, Valid: true, Timestamp: now}},
		},
		now,
		MultiConfig{
			Weights: map[string]float64{"zero": 0, "neg": -2, "good": 1},
			Ranges: map[string]MetricRange{
				"zero": {Min: 0, Max: 100},
				"neg":  {Min: 0, Max: 100},
				"good": {Min: 0, Max: 100},
			},
			MinSamples: 1,
		},
	)
	assertFiniteAndJSON(t, score)
	if score.Value != 0.5 {
		t.Fatalf("Value = %v, want 0.5 from the only enabled metric", score.Value)
	}
	if len(score.Invalid) != 0 || len(score.Missing) != 0 {
		t.Fatalf("disabled weights must not be listed: invalid=%v missing=%v", score.Invalid, score.Missing)
	}
	if len(score.Components) != 1 || score.Components[0].Metric != "good" {
		t.Fatalf("Components = %+v, want only good", score.Components)
	}
}

func TestComputeMultiPreservesOrderingAndFreshnessSemantics(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	aged := now.Add(-500 * time.Millisecond)
	cfg := MultiConfig{
		Weights: map[string]float64{"z-rtt": 0.7, "a-speed": 0.3},
		Ranges: map[string]MetricRange{
			"z-rtt":   {Min: 0, Max: 100},
			"a-speed": {Min: 0, Max: 100},
		},
		HigherIsBetter: map[string]bool{"z-rtt": false, "a-speed": true},
		Freshness:      time.Second,
		MinSamples:     1,
	}
	samples := map[string][]MetricSample{
		"z-rtt": {
			{Value: 20, Valid: true, Timestamp: now},
			{Value: 40, Valid: true, Timestamp: aged},
		},
		"a-speed": {{Value: 80, Valid: true, Timestamp: now}},
	}
	score := ComputeMulti(samples, now, cfg)
	assertFiniteAndJSON(t, score)
	if len(score.Components) != 2 || score.Components[0].Metric != "a-speed" || score.Components[1].Metric != "z-rtt" {
		t.Fatalf("Components must be sorted by metric: %+v", score.Components)
	}
	f := math.Exp(-float64(500*time.Millisecond) / float64(time.Second))
	rawRTT := (20*1 + 40*f) / (1 + f)
	normRTT := 1 - rawRTT/100
	normSpeed := 80.0 / 100.0
	wRTT := 0.7 * ((1 + f) / 2)
	wSpeed := 0.3
	want := (normSpeed*wSpeed + normRTT*wRTT) / (wSpeed + wRTT)
	if math.Abs(score.Value-want) > 1e-12 {
		t.Fatalf("Value = %.17g, want %.17g", score.Value, want)
	}
	if score.SampleCount != 3 {
		t.Fatalf("SampleCount = %d, want 3", score.SampleCount)
	}
}

func TestComputeMultiMissingAndInvalidSortedOrder(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	score := ComputeMulti(
		map[string][]MetricSample{
			"a-invalid": {{Value: 10, Valid: false, Timestamp: now}},
			"c-ok":      {{Value: 50, Valid: true, Timestamp: now}},
		},
		now,
		MultiConfig{
			Weights: map[string]float64{"c-ok": 1, "a-invalid": 1, "b-missing": 1},
			Ranges: map[string]MetricRange{
				"a-invalid": {Min: 0, Max: 100},
				"b-missing": {Min: 0, Max: 100},
				"c-ok":      {Min: 0, Max: 100},
			},
			MinSamples: 1,
		},
	)
	assertFiniteAndJSON(t, score)
	if !equalStrings(score.Invalid, []string{"a-invalid"}) {
		t.Fatalf("Invalid = %v, want [a-invalid]", score.Invalid)
	}
	if !equalStrings(score.Missing, []string{"b-missing"}) {
		t.Fatalf("Missing = %v, want [b-missing]", score.Missing)
	}
	if len(score.Components) != 3 ||
		score.Components[0].Metric != "a-invalid" ||
		score.Components[1].Metric != "b-missing" ||
		score.Components[2].Metric != "c-ok" {
		t.Fatalf("Components must be sorted by metric: %+v", score.Components)
	}
	if score.Value != 0.5 {
		t.Fatalf("Value = %v, want 0.5", score.Value)
	}
}

func TestComputeMultiAllInvalidStaysFinite(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	cases := []struct {
		name    string
		samples map[string][]MetricSample
		cfg     MultiConfig
		wantInv []string
	}{
		{
			name: "all weights non-finite",
			samples: map[string][]MetricSample{
				"a": {{Value: 50, Valid: true, Timestamp: now}},
				"b": {{Value: 50, Valid: true, Timestamp: now}},
			},
			cfg: MultiConfig{
				Weights:    map[string]float64{"a": math.NaN(), "b": math.Inf(1)},
				Ranges:     map[string]MetricRange{"a": {Min: 0, Max: 100}, "b": {Min: 0, Max: 100}},
				MinSamples: 1,
			},
			wantInv: []string{"a", "b"},
		},
		{
			name: "all ranges invalid",
			samples: map[string][]MetricSample{
				"a": {{Value: 50, Valid: true, Timestamp: now}},
				"b": {{Value: 50, Valid: true, Timestamp: now}},
			},
			cfg: MultiConfig{
				Weights:    map[string]float64{"a": 1, "b": 1},
				Ranges:     map[string]MetricRange{"a": {Min: 100, Max: 0}, "b": {Min: math.NaN(), Max: 100}},
				MinSamples: 1,
			},
			wantInv: []string{"a", "b"},
		},
		{
			name: "all samples stale",
			samples: map[string][]MetricSample{
				"a": {{Value: 50, Valid: true, Timestamp: now.Add(-time.Hour)}},
				"b": {{Value: 50, Valid: true, Timestamp: now.Add(-time.Hour)}},
			},
			cfg: MultiConfig{
				Weights:    map[string]float64{"a": 1, "b": 1},
				Ranges:     map[string]MetricRange{"a": {Min: 0, Max: 100}, "b": {Min: 0, Max: 100}},
				Freshness:  time.Second,
				MinSamples: 1,
			},
			wantInv: []string{"a", "b"},
		},
		{
			name: "all samples invalid",
			samples: map[string][]MetricSample{
				"a": {{Value: 50, Valid: false, Timestamp: now}},
				"b": {{Value: math.NaN(), Valid: true, Timestamp: now}},
			},
			cfg: MultiConfig{
				Weights:    map[string]float64{"a": 1, "b": 1},
				Ranges:     map[string]MetricRange{"a": {Min: 0, Max: 100}, "b": {Min: 0, Max: 100}},
				MinSamples: 1,
			},
			wantInv: []string{"a", "b"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			score := ComputeMulti(tc.samples, now, tc.cfg)
			assertFiniteAndJSON(t, score)
			if !equalStrings(score.Invalid, tc.wantInv) {
				t.Fatalf("Invalid = %v, want %v", score.Invalid, tc.wantInv)
			}
			if score.Value != 0 {
				t.Fatalf("Value = %v, want 0", score.Value)
			}
			for _, c := range score.Components {
				if c.Valid {
					t.Fatalf("component must not be valid in all-invalid case: %+v", c)
				}
			}
		})
	}
}

func assertFiniteAndJSON(t *testing.T, score MultiScore) {
	t.Helper()
	requireFinite(t, "Value", score.Value)
	for i, c := range score.Components {
		requireFinite(t, fmt.Sprintf("Components[%d].Raw", i), c.Raw)
		requireFinite(t, fmt.Sprintf("Components[%d].Normalized", i), c.Normalized)
		requireFinite(t, fmt.Sprintf("Components[%d].Weight", i), c.Weight)
	}
	if _, err := json.Marshal(score); err != nil {
		t.Fatalf("MultiScore must be JSON-serializable, got %v (score %+v)", err, score)
	}
}

func requireFinite(t *testing.T, name string, v float64) {
	t.Helper()
	if math.IsNaN(v) || math.IsInf(v, 0) {
		t.Fatalf("%s = %v, want finite", name, v)
	}
}

func componentByMetric(t *testing.T, score MultiScore, metric string) Component {
	t.Helper()
	for _, c := range score.Components {
		if c.Metric == metric {
			return c
		}
	}
	t.Fatalf("component for metric %q not found in %+v", metric, score.Components)
	return Component{}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
