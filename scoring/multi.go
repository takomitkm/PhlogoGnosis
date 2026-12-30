package scoring

import (
	"math"
	"sort"
	"time"
)

// MetricSample is one raw measurement observation.
type MetricSample struct {
	Value     float64
	Valid     bool
	Timestamp time.Time
}

// MetricRange maps a raw metric value to [0,1].
type MetricRange struct {
	Min float64
	Max float64
}

// MultiConfig configures multi-metric scoring.
type MultiConfig struct {
	Weights        map[string]float64
	Ranges         map[string]MetricRange
	HigherIsBetter map[string]bool
	Freshness      time.Duration
	MinSamples     int
}

// Component explains one metric contribution.
type Component struct {
	Metric     string
	Raw        float64
	Normalized float64
	Weight     float64
	Valid      bool
	Reason     string
}

// MultiScore is an explainable multi-metric score.
type MultiScore struct {
	Value       float64
	Components  []Component
	Missing     []string
	Invalid     []string
	SampleCount int
}

// contribution is one metric's share of the weighted average.
type contribution struct {
	normalized      float64
	effectiveWeight float64
}

// ComputeMulti computes a weighted score. Missing metrics are excluded from both
// numerator and denominator; invalid samples are not treated as zero.
//
// Non-finite weights, invalid ranges and unrepresentable aggregates are rejected
// into Invalid with a reason on their Component instead of producing NaN/±Inf.
// A validated (raw, Min, Max) triple takes its range position from the public
// Normalize — the single range→[0,1] implementation in this package; this
// function keeps no copy of its own. A lower-is-better metric uses 1 minus that
// position, and clamp01 keeps the emitted value in [0,1] (a NaN position
// becomes 0, fail-closed). If the sum of finite effective weights overflows
// while it is being accumulated, every weight is divided by the largest one and
// the ratio is recomputed; that rescaling keeps relative proportions as far as
// float64 rounding allows but never invents a value outside [0,1]. Valid finite
// inputs keep their existing semantics and ordering.
func ComputeMulti(samples map[string][]MetricSample, now time.Time, cfg MultiConfig) MultiScore {
	result := MultiScore{}
	metrics := make([]string, 0, len(cfg.Weights))
	for metric := range cfg.Weights {
		metrics = append(metrics, metric)
	}
	sort.Strings(metrics)
	contributions := make([]contribution, 0, len(metrics))
	for _, metric := range metrics {
		weight := cfg.Weights[metric]
		if math.IsNaN(weight) || math.IsInf(weight, 0) {
			result.Invalid = append(result.Invalid, metric)
			result.Components = append(result.Components, Component{Metric: metric, Weight: 0, Reason: "non-finite weight"})
			continue
		}
		if weight <= 0 {
			continue
		}
		rawSamples, present := samples[metric]
		if !present || len(rawSamples) == 0 {
			result.Missing = append(result.Missing, metric)
			result.Components = append(result.Components, Component{Metric: metric, Weight: weight, Reason: "missing"})
			continue
		}
		var valueSum, freshnessSum float64
		validCount := 0
		overflowed := false
		for _, sample := range rawSamples {
			if !sample.Valid || math.IsNaN(sample.Value) || math.IsInf(sample.Value, 0) {
				continue
			}
			freshness := 1.0
			if cfg.Freshness > 0 && !sample.Timestamp.IsZero() {
				age := now.Sub(sample.Timestamp)
				if age > 0 {
					freshness = math.Exp(-float64(age) / float64(cfg.Freshness))
				}
			}
			if freshness == 0 {
				// Underflowed freshness carries no weight; a zero/0 mean must not
				// be mistaken for a valid raw value.
				continue
			}
			weighted := sample.Value * freshness
			if !isFiniteFloat(weighted) || !isFiniteFloat(valueSum+weighted) || !isFiniteFloat(freshnessSum+freshness) {
				// Finite inputs can still overflow during accumulation.
				overflowed = true
				break
			}
			valueSum += weighted
			freshnessSum += freshness
			validCount++
		}
		if overflowed || validCount < cfg.MinSamples || validCount == 0 {
			reason := "insufficient valid samples"
			if overflowed {
				reason = "aggregate overflow"
			}
			result.Invalid = append(result.Invalid, metric)
			result.Components = append(result.Components, Component{Metric: metric, Weight: 0, Reason: reason})
			continue
		}
		result.SampleCount += validCount
		raw := valueSum / freshnessSum
		if !isFiniteFloat(raw) {
			result.Invalid = append(result.Invalid, metric)
			result.Components = append(result.Components, Component{Metric: metric, Weight: 0, Reason: "invalid raw aggregate"})
			continue
		}
		rng, ok := cfg.Ranges[metric]
		if !ok || !isFiniteFloat(rng.Min) || !isFiniteFloat(rng.Max) || rng.Max <= rng.Min {
			result.Invalid = append(result.Invalid, metric)
			result.Components = append(result.Components, Component{Metric: metric, Raw: raw, Weight: 0, Reason: "missing range"})
			continue
		}
		normalized := Normalize(raw, rng.Min, rng.Max)
		if higher, ok := cfg.HigherIsBetter[metric]; ok && !higher {
			normalized = 1 - normalized
		}
		normalized = clamp01(normalized)
		effectiveWeight := weight * (freshnessSum / float64(validCount))
		if !isFiniteFloat(effectiveWeight) || effectiveWeight == 0 {
			result.Invalid = append(result.Invalid, metric)
			result.Components = append(result.Components, Component{Metric: metric, Raw: raw, Normalized: normalized, Weight: 0, Reason: "invalid effective weight"})
			continue
		}
		contributions = append(contributions, contribution{normalized: normalized, effectiveWeight: effectiveWeight})
		result.Components = append(result.Components, Component{Metric: metric, Raw: raw, Normalized: normalized, Weight: effectiveWeight, Valid: true})
	}
	if len(contributions) > 0 {
		result.Value = weightedRatio(contributions)
	}
	return result
}

// weightedRatio returns sum(normalized*weight)/sum(weight) for a non-empty list
// of contributions. Huge finite weights can overflow the running sums, so the
// accumulation is watched: on overflow every weight is divided by the largest
// one and the ratio is recomputed. Rescaling keeps the weights ordered but not
// necessarily proportional — an extreme ratio between two weights can round the
// smaller one away — and if even the recomputed sums are unusable the score
// stays 0 rather than emitting a non-finite value.
func weightedRatio(contributions []contribution) float64 {
	if value, ok := accumulateWeighted(contributions, 1); ok {
		return value
	}
	scale := 0.0
	for _, c := range contributions {
		if c.effectiveWeight > scale {
			scale = c.effectiveWeight
		}
	}
	if value, ok := accumulateWeighted(contributions, scale); ok {
		return value
	}
	return 0
}

// accumulateWeighted sums normalized*weight and weight, each weight divided by
// scale, and reports whether both sums stayed finite and usable.
func accumulateWeighted(contributions []contribution, scale float64) (float64, bool) {
	var weightedSum, weightSum float64
	for _, c := range contributions {
		ew := c.effectiveWeight / scale
		numer := c.normalized * ew
		if !isFiniteFloat(numer) || !isFiniteFloat(weightedSum+numer) || !isFiniteFloat(weightSum+ew) {
			return 0, false
		}
		weightedSum += numer
		weightSum += ew
	}
	if weightSum <= 0 || !isFiniteFloat(weightedSum) {
		return 0, false
	}
	return weightedSum / weightSum, true
}

func isFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) {
		return 0
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
