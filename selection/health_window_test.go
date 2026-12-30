package selection

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

// Deterministic red-green regressions for runtime health evidence:
//   - stale generation / invalid path validation must not feed the runtime health state
//   - outcome must prefer the newest valid reachability/loss evidence (including
//     MetricFailed), break same-timestamp ties toward reachability and toward
//     failure on fallback metrics, ignore non-finite values, and count each
//     timestamp at most once.

func healthWindowPolicy() WorkloadPolicy {
	return WorkloadPolicy{
		ID: "health-window", Workload: numericWorkload, TopN: 3,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		Constraints: []Constraint{{Kind: ConstraintPresent, Metric: MetricRTTp50}},
		RankKeys:    []RankKey{{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50}},
	}
}

func healthWindowEngine(t *testing.T, now time.Time, failThreshold int) *DecisionEngine {
	t.Helper()
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.FailureThreshold = failThreshold
	cfg.RecoveryThreshold = 2
	cfg.MinDwell = 0
	cfg.Cooldown = 0
	cfg.SwitchMargin = 0.1
	cfg.Confirmations = 1
	eng, err := NewDecisionEngineChecked(numericRegistry(t, healthWindowPolicy()), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return eng
}

func addFailedObservation(c *PathCandidate, metric string, at time.Time) {
	prov := domain.Provenance{
		PathID: c.Path.ID, Source: domain.SourceActiveProbe, Observer: "local", Scope: domain.ScopePathEndToEnd,
	}
	c.AddObservation(domain.NewFailedObservation(metric, at, prov, "probe failed"))
}

func addNonFiniteMetric(c *PathCandidate, metric string, value float64, at time.Time) {
	prov := domain.Provenance{
		PathID: c.Path.ID, Source: domain.SourceActiveProbe, Observer: "local", Scope: domain.ScopePathEndToEnd,
	}
	c.AddObservation(domain.NewMeasuredObservation(metric, value, "unit", at, prov))
}

func setPathGeneration(c *PathCandidate, generation uint64) {
	p := c.Path
	p.Generation = generation
	c.Path = p
}

func setPathValidation(c *PathCandidate, state domain.ValidationState, reason domain.InvalidationReason) {
	p := c.Path
	p.Validation = state
	p.InvalidationReason = reason
	c.Path = p
}

func healthWindowExcludedReasons(rec Recommendation, id domain.PathID) string {
	for _, ex := range rec.Excluded {
		if ex.PathID == id {
			return strings.Join(ex.Reasons, "; ")
		}
	}
	return ""
}

func TestOutcomeHealthWindow(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		add        func(*PathCandidate)
		at         time.Time
		wantFailed bool
		wantKnown  bool
	}{
		{
			name: "old reachability success does not mask newer reachability failure",
			add: func(c *PathCandidate) {
				addMetric(c, MetricReachability, 1, base.Add(-2*time.Second))
				addMetric(c, MetricReachability, 0, base.Add(-time.Second))
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "old loss success does not mask newer loss failure",
			add: func(c *PathCandidate) {
				addMetric(c, MetricLossRate, 0.1, base.Add(-2*time.Second))
				addMetric(c, MetricLossRate, 1, base.Add(-time.Second))
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "newer MetricFailed reachability wins over older reachability success",
			add: func(c *PathCandidate) {
				addMetric(c, MetricReachability, 1, base.Add(-2*time.Second))
				addFailedObservation(c, MetricReachability, base.Add(-time.Second))
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "newer MetricFailed loss wins over older loss success",
			add: func(c *PathCandidate) {
				addMetric(c, MetricLossRate, 0.1, base.Add(-2*time.Second))
				addFailedObservation(c, MetricLossRate, base.Add(-time.Second))
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "newer finite reachability success overrides older reachability failure",
			add: func(c *PathCandidate) {
				addMetric(c, MetricReachability, 0, base.Add(-2*time.Second))
				addMetric(c, MetricReachability, 1, base.Add(-time.Second))
			},
			at: base, wantFailed: false, wantKnown: true,
		},
		{
			name: "newer loss failure overrides older reachability success",
			add: func(c *PathCandidate) {
				addMetric(c, MetricReachability, 1, base.Add(-2*time.Second))
				addMetric(c, MetricLossRate, 1, base.Add(-time.Second))
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "older loss failure does not override newer reachability success",
			add: func(c *PathCandidate) {
				addMetric(c, MetricLossRate, 1, base.Add(-2*time.Second))
				addMetric(c, MetricReachability, 1, base.Add(-time.Second))
			},
			at: base, wantFailed: false, wantKnown: true,
		},
		{
			name: "latest non-finite reachability falls back to previous valid reachability",
			add: func(c *PathCandidate) {
				addMetric(c, MetricReachability, 0, base.Add(-2*time.Second))
				addNonFiniteMetric(c, MetricReachability, math.NaN(), base.Add(-time.Second))
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "latest non-finite loss falls back to previous valid loss",
			add: func(c *PathCandidate) {
				addMetric(c, MetricLossRate, 1, base.Add(-2*time.Second))
				addNonFiniteMetric(c, MetricLossRate, math.Inf(1), base.Add(-time.Second))
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "same timestamp reachability failure wins over loss success",
			add: func(c *PathCandidate) {
				addMetric(c, MetricReachability, 0, base)
				addMetric(c, MetricLossRate, 0, base)
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "same timestamp reachability success wins over loss failure",
			add: func(c *PathCandidate) {
				addMetric(c, MetricReachability, 1, base)
				addMetric(c, MetricLossRate, 1, base)
			},
			at: base, wantFailed: false, wantKnown: true,
		},
		{
			name: "same timestamp MetricFailed reachability wins over measured loss success",
			add: func(c *PathCandidate) {
				addFailedObservation(c, MetricReachability, base)
				addMetric(c, MetricLossRate, 0, base)
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "same timestamp loss MetricFailed wins over loss success",
			add: func(c *PathCandidate) {
				addMetric(c, MetricLossRate, 0, base)
				addFailedObservation(c, MetricLossRate, base)
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "same timestamp fallback MetricFailed wins over finite other metric",
			add: func(c *PathCandidate) {
				addMetric(c, MetricRTTp50, 10, base)
				addFailedObservation(c, MetricRTTp95, base)
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "fallback same timestamp prefers failure over success in any map order",
			add: func(c *PathCandidate) {
				addFailedObservation(c, MetricRTTp95, base)
				addMetric(c, MetricRTTp50, 10, base)
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "newer fallback MetricFailed overrides older fallback success",
			add: func(c *PathCandidate) {
				addMetric(c, MetricRTTp50, 10, base.Add(-time.Second))
				addFailedObservation(c, MetricRTTp95, base)
			},
			at: base, wantFailed: true, wantKnown: true,
		},
		{
			name: "newer fallback finite success overrides older fallback MetricFailed",
			add: func(c *PathCandidate) {
				addFailedObservation(c, MetricRTTp95, base.Add(-time.Second))
				addMetric(c, MetricRTTp50, 10, base)
			},
			at: base, wantFailed: false, wantKnown: true,
		},
		{
			name: "non-finite fallback values are ignored",
			add: func(c *PathCandidate) {
				addNonFiniteMetric(c, MetricRTTp50, math.NaN(), base)
				addNonFiniteMetric(c, MetricRTTp95, math.Inf(-1), base)
			},
			at: base, wantFailed: false, wantKnown: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := NewPathCandidate(testPath(t, "outcome.example", ""))
			tc.add(&c)
			failed, known, at := outcome(c, tc.at, time.Minute)
			if failed != tc.wantFailed || known != tc.wantKnown {
				t.Fatalf("outcome = (%v,%v,%v), want (%v,%v)", failed, known, at, tc.wantFailed, tc.wantKnown)
			}
			if known && !at.Equal(base) && !at.Equal(base.Add(-time.Second)) && !at.Equal(base.Add(-2*time.Second)) {
				t.Fatalf("outcome timestamp %v outside the expected health window", at)
			}
		})
	}
	// Same evidence set in opposite insertion order must give the same verdict.
	var orders []string
	for i := 0; i < 20; i++ {
		c := NewPathCandidate(testPath(t, "outcome.example", ""))
		if i%2 == 0 {
			addMetric(&c, MetricRTTp50, 10, base)
			addFailedObservation(&c, MetricRTTp95, base)
		} else {
			addFailedObservation(&c, MetricRTTp95, base)
			addMetric(&c, MetricRTTp50, 10, base)
		}
		failed, known, at := outcome(c, base, time.Minute)
		if !failed || !known || !at.Equal(base) {
			t.Fatalf("order %d: outcome = (%v,%v,%v), want (true,true,%v)", i, failed, known, at, base)
		}
		orders = append(orders, "checked")
	}
	if len(orders) != 20 {
		t.Fatalf("expected 20 order checks, got %d", len(orders))
	}
}

func TestOutcomeSameSequenceSameTimestampIsDeterministic(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	// Replaying a single health sequence with fresh candidates at each step must
	// produce the same outcome regardless of how many older samples are retained.
	sequence := []struct {
		metric string
		value  float64
		failed bool
	}{
		{MetricReachability, 1, false},
		{MetricLossRate, 0.9, false},
		{MetricLossRate, 1, false},
		{MetricReachability, 1, false},
		{MetricReachability, 0, false},
		{MetricReachability, 1, false},
		{MetricLossRate, 0.5, false},
		{MetricReachability, 0, true}, // MetricFailed at the same timestamp
		{MetricReachability, 0, false},
		{MetricReachability, 1, false},
	}
	for step, want := range []bool{false, false, true, false, true, false, false, true, true, false} {
		c := NewPathCandidate(testPath(t, "outcome.example", ""))
		for i := 0; i <= step; i++ {
			at := base.Add(time.Duration(i) * time.Second)
			s := sequence[i]
			if s.failed {
				addFailedObservation(&c, s.metric, at)
			} else {
				addMetric(&c, s.metric, s.value, at)
			}
		}
		failed, known, at := outcome(c, base.Add(time.Duration(step)*time.Second), time.Minute)
		if !known || failed != want {
			t.Fatalf("step %d: outcome = (%v,%v,%v), want failed=%v", step, failed, known, at, want)
		}
		if !at.Equal(base.Add(time.Duration(step) * time.Second)) {
			t.Fatalf("step %d: expected latest timestamp, got %v", step, at)
		}
	}
}

func TestRuntimeHealthIgnoresStaleGenerationAndInvalidPath(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	now := base
	eng := healthWindowEngine(t, base, 2)
	eng.cfg.Now = func() time.Time { return now }

	a := NewPathCandidate(testPath(t, "target.example", ""))
	b := NewPathCandidate(testPath(t, "target.example", "eth1"))
	addMetric(&a, MetricRTTp50, 100, base)
	addMetric(&b, MetricRTTp50, 150, base)
	if rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{a, b}); err != nil || rec.Selected.Path.ID != a.Path.ID {
		t.Fatalf("initial = %+v err=%v", rec, err)
	}
	rt := eng.pathRuntime(a.Path.ID)

	// Stale generation and invalid/expired validation carry fresh failures, but
	// they must not update the runtime health of the same path ID.
	for i, tc := range []struct {
		name       string
		generation uint64
		validation domain.ValidationState
		reason     domain.InvalidationReason
	}{
		{"stale generation", 2, domain.ValidationValid, domain.InvalidationNone},
		{"invalid path", 1, domain.ValidationInvalid, domain.InvalidationProbeFailed},
		{"expired path", 1, domain.ValidationExpired, domain.InvalidationMeasurementExpired},
	} {
		now = base.Add(time.Duration(i+1) * time.Second)
		bad := NewPathCandidate(a.Path)
		setPathGeneration(&bad, tc.generation)
		setPathValidation(&bad, tc.validation, tc.reason)
		if tc.validation == domain.ValidationValid {
			p := bad.Path
			p.LastValidatedAt = base
			bad.Path = p
		}
		addMetric(&bad, MetricRTTp50, 100, now)
		addMetric(&bad, MetricReachability, 0, now)
		addFailedObservation(&bad, MetricLossRate, now)
		bNow := NewPathCandidate(b.Path)
		addMetric(&bNow, MetricRTTp50, 150, now)
		rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{bad, bNow})
		if err != nil {
			t.Fatal(err)
		}
		if healthWindowExcludedReasons(rec, a.Path.ID) == "" {
			t.Fatalf("%s: stale candidate should be excluded", tc.name)
		}
		if rt.failures != 0 || rt.degraded || !rt.lastOutcomeAt.Equal(base) {
			t.Fatalf("%s: stale candidate polluted runtime health: %+v reasons=%+v", tc.name, *rt, rec.Excluded)
		}
	}

	// Newer valid failure evidence must be able to mark the same path degraded.
	for i := 4; i <= 5; i++ {
		now = base.Add(time.Duration(i) * time.Second)
		okPath := a.Path
		okPath.Validation = domain.ValidationValid
		okPath.LastValidatedAt = base
		okPath.InvalidationReason = domain.InvalidationNone
		aFail := NewPathCandidate(okPath)
		addMetric(&aFail, MetricRTTp50, 100, now)
		addMetric(&aFail, MetricReachability, 1, now.Add(-time.Second))
		addMetric(&aFail, MetricReachability, 0, now)
		bNow := NewPathCandidate(b.Path)
		addMetric(&bNow, MetricRTTp50, 150, now)
		rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{aFail, bNow})
		if err != nil {
			t.Fatal(err)
		}
		if i == 4 && rt.degraded {
			t.Fatalf("first failure must not degrade path: %+v", *rt)
		}
		if i == 5 && !rt.degraded {
			t.Fatalf("valid newest failures did not degrade path: %+v reasons=%+v", *rt, rec.Excluded)
		}
		if i == 5 && (rec.Selected == nil || rec.Selected.Path.ID != b.Path.ID ||
			!strings.Contains(healthWindowExcludedReasons(rec, a.Path.ID), "degraded")) {
			t.Fatalf("degraded path should be excluded: %+v", rec)
		}
	}
}

func TestRuntimeHealthHealthWindowWithOldSamples(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	now := base
	eng := healthWindowEngine(t, base, 2)
	eng.cfg.Now = func() time.Time { return now }

	a := NewPathCandidate(testPath(t, "target.example", ""))
	b := NewPathCandidate(testPath(t, "target.example", "eth1"))
	// Old success samples remain in the candidate window.
	addMetric(&a, MetricReachability, 1, base.Add(-10*time.Second))
	addMetric(&a, MetricLossRate, 0, base.Add(-10*time.Second))
	addMetric(&b, MetricRTTp50, 150, base)
	if _, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{a, b}); err != nil {
		t.Fatal(err)
	}
	rt := eng.pathRuntime(a.Path.ID)

	// Two consecutive steps with newest valid MetricFailed / reachability failure
	// must overcome the older success samples without depending on map order.
	for i := 1; i <= 3; i++ {
		now = base.Add(time.Duration(i) * time.Second)
		fail := NewPathCandidate(a.Path)
		addMetric(&fail, MetricReachability, 1, base.Add(-10*time.Second))
		addMetric(&fail, MetricLossRate, 0, base.Add(-10*time.Second))
		addMetric(&fail, MetricRTTp50, 100, now)
		if i == 1 {
			addFailedObservation(&fail, MetricLossRate, now)
			addMetric(&fail, MetricReachability, 1, now)
		} else {
			addMetric(&fail, MetricReachability, 1, now.Add(-time.Second))
			addMetric(&fail, MetricReachability, 0, now)
			addMetric(&fail, MetricLossRate, 0, now)
		}
		bNow := NewPathCandidate(b.Path)
		addMetric(&bNow, MetricRTTp50, 150, now)
		rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{fail, bNow})
		if err != nil {
			t.Fatal(err)
		}
		if i == 3 && (!rt.degraded || rec.Selected == nil || rec.Selected.Path.ID != b.Path.ID) {
			t.Fatalf("old success samples masked newest failures: rt=%+v reasons=%+v", *rt, rec.Excluded)
		}
	}

	// Recovery: newest valid reachability success at newer timestamps recovers in 2 steps.
	for i := 4; i <= 5; i++ {
		now = base.Add(time.Duration(i) * time.Second)
		recover := NewPathCandidate(a.Path)
		addMetric(&recover, MetricRTTp50, 100, now)
		addMetric(&recover, MetricLossRate, 1, now) // older-in-priority loss failure at same time
		addMetric(&recover, MetricReachability, 1, now)
		bNow := NewPathCandidate(b.Path)
		addMetric(&bNow, MetricRTTp50, 150, now)
		if _, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{recover, bNow}); err != nil {
			t.Fatal(err)
		}
	}
	if rt.degraded || rt.failures != 0 {
		t.Fatalf("same-timestamp reachability success should recover path: %+v", *rt)
	}
}

func TestRuntimeHealthSameTimestampDoesNotDoubleCount(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	now := base
	eng := healthWindowEngine(t, base, 1)
	eng.cfg.Now = func() time.Time { return now }
	a := NewPathCandidate(testPath(t, "target.example", ""))
	b := NewPathCandidate(testPath(t, "target.example", "eth1"))
	addMetric(&b, MetricRTTp50, 150, base)
	rt := eng.pathRuntime(a.Path.ID)

	// Multiple failure signals at the same timestamp must count once.
	c := NewPathCandidate(a.Path)
	addMetric(&c, MetricRTTp50, 100, base)
	addFailedObservation(&c, MetricReachability, base)
	addMetric(&c, MetricLossRate, 1, base)
	if rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{c, b}); err != nil {
		t.Fatal(err)
	} else if !rt.degraded || rt.failures != 1 || !rt.lastOutcomeAt.Equal(base) ||
		!strings.Contains(healthWindowExcludedReasons(rec, a.Path.ID), "degraded") {
		t.Fatalf("same-timestamp failures should count once: rt=%+v rec=%+v", *rt, rec)
	}

	// Re-presenting the same timestamp in a later Decide must not add another outcome.
	now = base.Add(time.Second)
	c2 := NewPathCandidate(a.Path)
	addMetric(&c2, MetricRTTp50, 100, base)
	addFailedObservation(&c2, MetricReachability, base)
	addMetric(&c2, MetricLossRate, 1, base)
	bNow := NewPathCandidate(b.Path)
	addMetric(&bNow, MetricRTTp50, 150, now)
	if _, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{c2, bNow}); err != nil {
		t.Fatal(err)
	}
	if rt.failures != 1 || !rt.lastOutcomeAt.Equal(base) {
		t.Fatalf("duplicate timestamp double counted: %+v", *rt)
	}

	// Same-timestamp successes at the same instant count once, while a
	// newer timestamp supplies the second recovery success.
	c3 := NewPathCandidate(a.Path)
	addMetric(&c3, MetricRTTp50, 100, now)
	addMetric(&c3, MetricReachability, 1, now)
	addMetric(&c3, MetricLossRate, 0, now)
	if _, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{c3, bNow}); err != nil {
		t.Fatal(err)
	}
	if rt.successes != 1 || !rt.lastOutcomeAt.Equal(now) {
		t.Fatalf("same-timestamp successes should count once: %+v", *rt)
	}
	now = base.Add(2 * time.Second)
	c4 := NewPathCandidate(a.Path)
	addMetric(&c4, MetricRTTp50, 100, now)
	addMetric(&c4, MetricReachability, 1, now)
	addMetric(&c4, MetricLossRate, 0, now)
	bNow2 := NewPathCandidate(b.Path)
	addMetric(&bNow2, MetricRTTp50, 150, now)
	rec, err := eng.Decide("t", numericWorkload, 1, []PathCandidate{c4, bNow2})
	if err != nil {
		t.Fatal(err)
	}
	if rt.failures != 0 || rt.degraded || !rt.lastOutcomeAt.Equal(now) {
		t.Fatalf("newer timestamp should complete recovery: %+v rec=%+v", *rt, rec)
	}
}
