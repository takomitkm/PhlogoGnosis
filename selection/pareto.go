package selection

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

// ParetoMetric is one dimension of the optional Pareto pre-filter.
type ParetoMetric struct {
	Metric    string
	Direction Direction
}

// ParetoConfig controls the optional Pareto layer. It is disabled unless a
// caller explicitly enables it; disabled behavior is byte-for-byte the existing
// lexicographic pipeline.
type ParetoConfig struct {
	Enabled bool
	Metrics []ParetoMetric
}

// clone returns an independent snapshot so later caller mutations cannot change
// an already-constructed DecisionEngine's configuration or race with Decide.
func (c ParetoConfig) clone() *ParetoConfig {
	if c.Metrics == nil {
		return &ParetoConfig{Enabled: c.Enabled}
	}
	metrics := make([]ParetoMetric, len(c.Metrics))
	copy(metrics, c.Metrics)
	return &ParetoConfig{Enabled: c.Enabled, Metrics: metrics}
}

// Validate checks the Pareto configuration.
func (c ParetoConfig) Validate() error {
	if !c.Enabled {
		return nil
	}
	if len(c.Metrics) == 0 {
		return errors.New("selection: pareto requires at least one metric")
	}
	seen := make(map[string]bool, len(c.Metrics))
	for _, metric := range c.Metrics {
		name := strings.TrimSpace(metric.Metric)
		if name == "" {
			return errors.New("selection: pareto metric name is required")
		}
		if name != metric.Metric {
			return fmt.Errorf("selection: pareto metric name %q has surrounding whitespace", metric.Metric)
		}
		if !metric.Direction.Valid() {
			return fmt.Errorf("selection: invalid pareto direction %q", metric.Direction)
		}
		if seen[name] {
			return fmt.Errorf("selection: duplicate pareto metric %q", name)
		}
		seen[name] = true
	}
	return nil
}

type paretoSpec struct {
	metrics []ParetoMetric
	sign    []float64 // +1 for LowerIsBetter, -1 for HigherIsBetter
}

// prepare validates an enabled Pareto configuration once and precomputes
// comparison directions. Callers must reject the error rather than silently
// disabling the layer.
func preparePareto(cfg *ParetoConfig) (paretoSpec, error) {
	if cfg == nil || !cfg.Enabled {
		return paretoSpec{}, nil
	}
	if err := cfg.Validate(); err != nil {
		return paretoSpec{}, err
	}
	spec := paretoSpec{
		metrics: make([]ParetoMetric, len(cfg.Metrics)),
		sign:    make([]float64, len(cfg.Metrics)),
	}
	copy(spec.metrics, cfg.Metrics)
	for i, m := range spec.metrics {
		if m.Direction == HigherIsBetter {
			spec.sign[i] = -1
		} else {
			spec.sign[i] = 1
		}
	}
	return spec, nil
}

// paretoFilter returns the non-dominated candidates and explicit exclusion
// records for dominated ones. A candidate is dominated only when another
// candidate is no worse on every configured metric and strictly better on at
// least one.
//
// Candidates with a missing or non-finite (NaN, +Inf, -Inf) configured metric
// do not participate in dominance in either direction and are always retained.
// This conservative contract extends the missing-metric rule to invalid numeric
// values without letting one invalid candidate degrade the rest of the set.
//
// It uses incremental skyline on a compact normalized metric matrix: map lookups
// happen once per (candidate, metric) instead of once per candidate pair, and
// only a single dominator witness is retained for each excluded candidate.
//
// Worst-case time is O(n^2*m). The actual comparison cost is
// O(m * sum_i |F_i|), where F_i is the current skyline examined while
// processing candidate i; the final front size does not bound intermediate
// skyline growth. Space is O(n*m).
func paretoFilter(items []evaluated, spec paretoSpec) ([]evaluated, []ExcludedPath) {
	metrics := spec.metrics
	if len(items) < 2 || len(metrics) == 0 {
		return items, nil
	}
	m := len(metrics)

	orig := make([]int, 0, len(items))
	vals := make([]float64, 0, len(items)*m)
	participates := make([]bool, len(items))
	for i := range items {
		ok := true
		for _, pm := range metrics {
			rv, exists := items[i].metrics[pm.Metric]
			if !exists || !rv.Present || !isFiniteMetric(rv.Value) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		participates[i] = true
		orig = append(orig, i)
		for j, pm := range metrics {
			v := items[i].metrics[pm.Metric].Value
			if spec.sign[j] < 0 {
				v = -v // IEEE-754 negation is exact for finite values.
			}
			vals = append(vals, v)
		}
	}

	survivor := make([]bool, len(items))
	witness := make([]int, len(items))
	for i := range witness {
		witness[i] = -1
	}
	// Every candidate excluded from the compact matrix (missing or non-finite
	// metric) is preserved verbatim and never establishes dominance.
	for i := range items {
		if !participates[i] {
			survivor[i] = true
		}
	}
	skyline := make([]int, 0, len(orig))
	for p := 0; p < len(orig); p++ {
		base := p * m
		vp := vals[base : base+m]
		dominating := -1
		for _, s := range skyline {
			if dominatesVector(vals[s*m:s*m+m], vp) {
				dominating = orig[s]
				break
			}
		}
		if dominating >= 0 {
			witness[orig[p]] = dominating
			continue
		}
		// The newcomer is not dominated: keep it and evict every skyline
		// member that it strictly dominates.
		out := skyline[:0]
		for _, s := range skyline {
			if dominatesVector(vp, vals[s*m:s*m+m]) {
				witness[orig[s]] = orig[p]
				continue
			}
			out = append(out, s)
		}
		skyline = append(out, p)
	}
	for _, s := range skyline {
		survivor[orig[s]] = true
	}
	return assemblePareto(items, survivor, witness)
}

func assemblePareto(items []evaluated, survivor []bool, witness []int) ([]evaluated, []ExcludedPath) {
	kept := make([]evaluated, 0, len(items))
	var excluded []ExcludedPath
	for i := range items {
		if survivor[i] || witness[i] < 0 {
			kept = append(kept, items[i])
			continue
		}
		excluded = append(excluded, ExcludedPath{
			PathID:      items[i].cand.Path.ID,
			DisplayName: items[i].cand.Path.DisplayName,
			Reasons:     []string{dominatorReason(items[witness[i]].cand.Path.ID)},
		})
	}
	if len(kept) == 0 {
		return items, nil
	}
	return kept, excluded
}

func dominatorReason(id domain.PathID) string {
	return "dominated by path " + string(id) + " on the configured Pareto metrics"
}

// dominatesVector compares two normalized (lower-is-better) finite vectors.
func dominatesVector(a, b []float64) bool {
	strict := false
	for i := range a {
		if a[i] > b[i] {
			return false
		}
		if a[i] < b[i] {
			strict = true
		}
	}
	return strict
}

// isFiniteMetric reports whether v is neither NaN nor ±Inf. A single exponent
// bit test keeps the hot ranking comparator cheap and inlines cleanly.
func isFiniteMetric(v float64) bool {
	return math.Float64bits(v)&0x7ff0000000000000 != 0x7ff0000000000000
}

// dominates reports whether a strictly dominates b on the configured metrics.
// Missing or non-finite values never establish dominance.
func dominates(a, b evaluated, metrics []ParetoMetric) bool {
	strict := false
	for _, metric := range metrics {
		av, aok := a.metrics[metric.Metric]
		bv, bok := b.metrics[metric.Metric]
		if !aok || !bok || !av.Present || !bv.Present || !isFiniteMetric(av.Value) || !isFiniteMetric(bv.Value) {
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
