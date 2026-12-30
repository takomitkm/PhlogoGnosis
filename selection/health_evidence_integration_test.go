package selection

import (
	"math"
	"testing"
	"time"
)

// Integration regressions for the overlap between health-window ordering
// (0a717ce) and illegal-confidence evidence rejection (f6b7851):
//   - within one primary metric at the same timestamp, a failure (numeric
//     failure or MetricFailed) wins over a success in either series order;
//   - across primary metrics at the same timestamp, reachability still wins;
//   - a newer numeric sample with illegal confidence never overrides an older
//     valid health sample, for primary metrics and fallback metrics alike.

func TestOutcomeSamePrimaryMetricSameTimestampNumericFailureWins(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		add  func(*PathCandidate)
	}{
		{
			name: "reachability success then numeric failure",
			add: func(c *PathCandidate) {
				addMetric(c, MetricReachability, 1, base)
				addMetric(c, MetricReachability, 0, base)
			},
		},
		{
			name: "reachability numeric failure then success",
			add: func(c *PathCandidate) {
				addMetric(c, MetricReachability, 0, base)
				addMetric(c, MetricReachability, 1, base)
			},
		},
		{
			name: "loss success then numeric failure",
			add: func(c *PathCandidate) {
				addMetric(c, MetricLossRate, 0.1, base)
				addMetric(c, MetricLossRate, 1, base)
			},
		},
		{
			name: "loss numeric failure then success",
			add: func(c *PathCandidate) {
				addMetric(c, MetricLossRate, 1, base)
				addMetric(c, MetricLossRate, 0.1, base)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := NewPathCandidate(testPath(t, "same-primary.example", ""))
			tc.add(&c)
			failed, known, at := outcome(c, base, time.Minute)
			if !known || !failed || !at.Equal(base) {
				t.Fatalf("outcome = (%v,%v,%v), want (true,true,%v)", failed, known, at, base)
			}
		})
	}
}

func TestOutcomeIllegalConfidenceNewerDoesNotOverrideOlderValid(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	older := base.Add(-time.Second)
	cases := []struct {
		name       string
		add        func(*PathCandidate)
		wantFailed bool
		wantAt     time.Time
	}{
		{
			name: "newer illegal-confidence reachability failure cannot override older valid success",
			add: func(c *PathCandidate) {
				addMetricConf(c, MetricReachability, 1, 1.0, older)
				addMetricConf(c, MetricReachability, 0, math.NaN(), base)
			},
			wantFailed: false,
			wantAt:     older,
		},
		{
			name: "newer illegal-confidence reachability success cannot override older valid failure",
			add: func(c *PathCandidate) {
				addMetricConf(c, MetricReachability, 0, 1.0, older)
				addMetricConf(c, MetricReachability, 1, 1.5, base)
			},
			wantFailed: true,
			wantAt:     older,
		},
		{
			name: "newer illegal-confidence loss failure cannot override older valid success",
			add: func(c *PathCandidate) {
				addMetricConf(c, MetricLossRate, 0.1, 0.8, older)
				addMetricConf(c, MetricLossRate, 1, math.Inf(1), base)
			},
			wantFailed: false,
			wantAt:     older,
		},
		{
			name: "newer illegal-confidence loss cannot override older valid reachability",
			add: func(c *PathCandidate) {
				addMetricConf(c, MetricReachability, 1, 1.0, older)
				addMetricConf(c, MetricLossRate, 1, -0.5, base)
			},
			wantFailed: false,
			wantAt:     older,
		},
		{
			name: "newer illegal-confidence fallback value cannot override older valid MetricFailed",
			add: func(c *PathCandidate) {
				addFailedObservation(c, MetricRTTp50, older)
				addMetricConf(c, MetricRTTp95, 10, math.NaN(), base)
			},
			wantFailed: true,
			wantAt:     older,
		},
		{
			name: "newer illegal-confidence fallback value cannot override older valid success",
			add: func(c *PathCandidate) {
				addMetricConf(c, MetricRTTp50, 10, 1.0, older)
				addMetricConf(c, MetricRTTp95, 20, 1.5, base)
			},
			wantFailed: false,
			wantAt:     older,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := NewPathCandidate(testPath(t, "illegal-conf-newer.example", ""))
			tc.add(&c)
			failed, known, at := outcome(c, base, time.Minute)
			if !known || failed != tc.wantFailed || !at.Equal(tc.wantAt) {
				t.Fatalf("outcome = (%v,%v,%v), want (%v,true,%v)", failed, known, at, tc.wantFailed, tc.wantAt)
			}
		})
	}
}

// TestOutcomeSamePrimaryMetricSameTimestampMetricFailedAndNumericEitherOrder
// pins that an explicit MetricFailed tied with a numeric success inside one
// primary metric wins over the success in both insertion orders.
func TestOutcomeSamePrimaryMetricSameTimestampMetricFailedAndNumericEitherOrder(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	for _, failureFirst := range []bool{false, true} {
		c := NewPathCandidate(testPath(t, "metricfailed-order.example", ""))
		if failureFirst {
			addFailedObservation(&c, MetricReachability, base)
			addMetric(&c, MetricReachability, 1, base)
		} else {
			addMetric(&c, MetricReachability, 1, base)
			addFailedObservation(&c, MetricReachability, base)
		}
		failed, known, at := outcome(c, base, time.Minute)
		if !known || !failed || !at.Equal(base) {
			t.Fatalf("failureFirst=%v: outcome = (%v,%v,%v), want (true,true,%v)", failureFirst, failed, known, at, base)
		}
	}
}
