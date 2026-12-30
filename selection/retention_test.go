package selection

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

// These tests pin the "no eligible candidate" branch of decideWithPareto. Every
// case here is a red test written against the buggy retention that returned the
// stored current path purely by ID match, even when that path was excluded (or
// absent) in the very same round — producing a Selected that also appears in
// Excluded, which adapters/generic/session.go applies to the host.
//
// Roles: all of these are fix tests. Reverting the fix (returning the retained
// current by ID with no Provisional/metrics and no pending reset) must turn each
// of them red on an assertion, not on a compile error.
//
// The failure families covered (bound to the failure-mode list):
//   F1 current excluded (invalid / expired / stale generation / hard-constraint
//      violation / failure-degraded) -> Selected must be nil, current cleared
//   F2 current absent from this round  -> current cleared, no fabrication
//   F3 current still in exploration      -> retained but Provisional, with the
//      path's real metrics and actual confidence (not a zeroed stub)
//   F4 pending switch must not accumulate across an eligible-less gap
//   F5 repeated cold start must stay Provisional
//   F6 abandoned current + other low-confidence paths -> provisional re-pick,
//      Previous kept, Switched honest
//   F7 no candidates -> never fabricate a switch

func approxEq(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// excludedReasons joins the reasons recorded for a single excluded path, and
// reports whether that path was excluded at all.
func excludedReasons(rec Recommendation, id domain.PathID) (string, bool) {
	for _, ex := range rec.Excluded {
		if ex.PathID == id {
			return strings.Join(ex.Reasons, "; "), true
		}
	}
	return "", false
}

func selectedInExcluded(rec Recommendation) bool {
	if rec.Selected == nil {
		return false
	}
	_, ok := excludedReasons(rec, rec.Selected.Path.ID)
	return ok
}

// addConfMetric appends one fresh finite observation with an explicit sample
// confidence, so a caller can push a candidate below the confidence gate while
// still satisfying "present" hard constraints.
func addConfMetric(c *PathCandidate, metric string, value, conf float64, at time.Time) {
	prov := domain.Provenance{
		PathID: c.Path.ID, Source: domain.SourceActiveProbe, Observer: "local", Scope: domain.ScopePathEndToEnd,
	}
	o := domain.NewMeasuredObservation(metric, value, "unit", at, prov)
	o.Confidence = conf
	c.AddObservation(o)
}

// lowConfGeneralCandidate passes the general-vpn hard constraint (rtt.p50 present)
// but carries a sub-gate confidence, so it lands in exploration, never eligible.
func lowConfGeneralCandidate(t *testing.T, host, entry string, at time.Time) PathCandidate {
	t.Helper()
	c := NewPathCandidate(testPath(t, host, entry))
	addConfMetric(&c, MetricRTTp50, 40, 0.1, at)
	addMetric(&c, MetricLossRate, 0.002, at)
	addMetric(&c, MetricJitter, 3, at)
	return c
}

// F1: an already-selected current path that becomes invalid, expired, stale-
// generation, or hard-constraint-violating must never be returned as Selected.
func TestNoEligible_ExcludedCurrentIsNeverSelected(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		workload   domain.Workload
		mutate     func(p *domain.PathInstance)
		extraRound func(c *PathCandidate, at time.Time)
		wantSub    string
	}{
		{
			name:     "invalid",
			workload: domain.WorkloadGeneralVPN,
			mutate: func(p *domain.PathInstance) {
				p.Validation = domain.ValidationInvalid
				p.InvalidationReason = domain.InvalidationProbeFailed
			},
			wantSub: "path validation invalid",
		},
		{
			name:     "expired",
			workload: domain.WorkloadGeneralVPN,
			mutate:   func(p *domain.PathInstance) { p.Validation = domain.ValidationExpired },
			wantSub:  "path validation expired",
		},
		{
			// online-game caps loss at 0.02; a healthy round-1 path that spikes
			// above it in round 2 is excluded on the hard constraint, not eligible.
			name:     "constraint_violation",
			workload: domain.WorkloadOnlineGame,
			extraRound: func(c *PathCandidate, at time.Time) {
				fullMetrics(c, at, 20, 25, 0.5, 4, 5_000_000, 30)
			},
			wantSub: "above maximum",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng := engineWithNow(base, nil)

			// Round 1: a healthy, eligible path becomes the current.
			first := NewPathCandidate(testPath(t, "keep.example", ""))
			fullMetrics(&first, base, 20, 25, 0.001, 4, 5_000_000, 30)
			rec, err := eng.Decide("t", tc.workload, 1, []PathCandidate{first})
			if err != nil {
				t.Fatalf("round1: %v", err)
			}
			if rec.Selected == nil || rec.Selected.Path.ID != first.Path.ID {
				t.Fatalf("round1 setup must select the healthy path: %+v", rec)
			}
			currentID := eng.Current("t")
			if currentID != first.Path.ID {
				t.Fatalf("round1 current = %q, want %q", currentID, first.Path.ID)
			}

			// Round 2: the same-ID path is now excluded in this very round.
			bad := NewPathCandidate(testPath(t, "keep.example", ""))
			if tc.mutate != nil {
				tc.mutate(&bad.Path)
			}
			if tc.extraRound != nil {
				tc.extraRound(&bad, base)
			} else {
				fullMetrics(&bad, base, 20, 25, 0.001, 4, 5_000_000, 30)
			}
			rec, err = eng.Decide("t", tc.workload, 1, []PathCandidate{bad})
			if err != nil {
				t.Fatalf("round2: %v", err)
			}

			// The excluded path must appear in Excluded with the expected reason.
			joined, ok := excludedReasons(rec, first.Path.ID)
			if !ok {
				t.Fatalf("path must be excluded this round: excluded=%+v", rec.Excluded)
			}
			if !strings.Contains(joined, tc.wantSub) {
				t.Fatalf("exclusion reason = %q, want substring %q", joined, tc.wantSub)
			}
			// Core invariant: Selected must never be a path excluded this round,
			// and with no other candidate there is nothing eligible to select.
			if selectedInExcluded(rec) {
				t.Fatalf("Selected must not be an excluded path: selected=%+v excluded=%+v",
					rec.Selected.Path.ID, rec.Excluded)
			}
			if rec.Selected != nil {
				t.Fatalf("no eligible candidate -> Selected must be nil, got %+v", rec.Selected)
			}
			// A proven-bad current path must be dropped, not kept as a phantom.
			if eng.Current("t") != "" {
				t.Fatalf("excluded current must clear the engine current, got %q", eng.Current("t"))
			}
			// And the recommendation still remembers what it abandoned.
			if rec.Previous != first.Path.ID {
				t.Fatalf("Previous = %q, want %q", rec.Previous, first.Path.ID)
			}
		})
	}
}

// F1b: the "failure-degraded" flavour of an excluded current — a path that was
// healthy, then crosses the failure threshold and is excluded as degraded.
func TestNoEligible_DegradedCurrentIsNeverSelected(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	now := base
	eng := engineWithNow(base, func(c *DecisionConfig) {
		c.FailureThreshold = 1
		c.MinDwell = 0
		c.Cooldown = 0
	})
	eng.cfg.Now = func() time.Time { return now }

	a := NewPathCandidate(testPath(t, "keep.example", ""))
	fullMetrics(&a, now, 30, 40, 0.001, 3, 3_000_000, 30)
	if rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{a}); err != nil ||
		rec.Selected == nil || rec.Selected.Path.ID != a.Path.ID {
		t.Fatalf("setup must select a healthy A: %+v err=%v", rec, err)
	}

	// A now reports total loss (loss.rate >= 1 => failed outcome) on a later
	// sample, crossing the failure threshold to degraded, so it is excluded.
	now = base.Add(time.Second)
	aFail := NewPathCandidate(testPath(t, "keep.example", ""))
	fullMetrics(&aFail, now, 30, 40, 1.0, 3, 3_000_000, 30)
	rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{aFail})
	if err != nil {
		t.Fatalf("degraded round: %v", err)
	}
	joined, ok := excludedReasons(rec, a.Path.ID)
	if !ok || !strings.Contains(joined, "degraded") {
		t.Fatalf("A must be excluded as degraded: excluded=%+v", rec.Excluded)
	}
	if rec.Selected != nil {
		t.Fatalf("degraded current must not be selected: %+v", rec.Selected)
	}
	if selectedInExcluded(rec) {
		t.Fatalf("Selected must not be an excluded path: %+v", rec.Selected)
	}
	if eng.Current("t") != "" {
		t.Fatalf("degraded current must clear the engine current, got %q", eng.Current("t"))
	}
}

// F2: the current path is simply absent from this round's candidates. It must be
// dropped (not kept as a phantom), and with nothing eligible there is no switch.
func TestNoEligible_AbsentCurrentIsCleared(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := engineWithNow(base, nil)

	a := NewPathCandidate(testPath(t, "keep.example", ""))
	fullMetrics(&a, base, 30, 40, 0.001, 3, 3_000_000, 30)
	if rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{a}); err != nil ||
		rec.Selected == nil || rec.Selected.Path.ID != a.Path.ID {
		t.Fatalf("setup: %+v err=%v", rec, err)
	}

	// B is present but excluded (invalid path) and A is gone entirely.
	b := NewPathCandidate(testPath(t, "gone.example", "eth1"))
	b.Path.Validation = domain.ValidationInvalid
	b.Path.InvalidationReason = domain.InvalidationPathRemoved
	fullMetrics(&b, base, 10, 12, 0.001, 1, 8_000_000, 15)
	rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{b})
	if err != nil {
		t.Fatalf("round2: %v", err)
	}
	if rec.Selected != nil {
		t.Fatalf("absent current + no eligible -> Selected must be nil, got %+v", rec.Selected)
	}
	if eng.Current("t") != "" {
		t.Fatalf("absent current must clear the engine current, got %q", eng.Current("t"))
	}
	if rec.Switched {
		t.Fatalf("nothing was ever applied in round2, Switched must be false: %+v", rec)
	}
}

// F3 + F5: a current path that still passes the hard constraints but only lands
// in exploration (sub-gate confidence) is retained, but always as Provisional,
// carrying its real metrics and actual confidence. Repeating it stays Provisional.
func TestNoEligible_CurrentInExploration_RetainedProvisionally(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := engineWithNow(base, nil)

	// Round 1: healthy A is eligible and becomes current.
	a := NewPathCandidate(testPath(t, "keep.example", ""))
	fullMetrics(&a, base, 30, 40, 0.001, 3, 3_000_000, 30)
	if rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{a}); err != nil ||
		rec.Selected == nil || rec.Selected.Path.ID != a.Path.ID {
		t.Fatalf("setup: %+v err=%v", rec, err)
	}

	// Round 2 & 3: A survives the hard constraint but its confidence drops below
	// the gate -> exploration, so no candidate is eligible. A must be retained as
	// a provisional pick with real metrics, on both rounds.
	for round := 2; round <= 3; round++ {
		low := lowConfGeneralCandidate(t, "keep.example", "", base)
		if low.Path.ID != a.Path.ID {
			t.Fatalf("round%d: same host must reuse the same path id", round)
		}
		rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{low})
		if err != nil {
			t.Fatalf("round%d: %v", round, err)
		}
		if rec.Selected == nil {
			t.Fatalf("round%d: current in exploration must be retained, got nil (ranked=%v exploration=%v)", round, rec.Ranked, rec.Exploration)
		}
		if rec.Selected.Path.ID != a.Path.ID {
			t.Fatalf("round%d: retained path = %q, want %q", round, rec.Selected.Path.ID, a.Path.ID)
		}
		if !rec.Provisional {
			t.Fatalf("round%d: retained no-eligible selection must be Provisional: %+v", round, rec)
		}
		if selectedInExcluded(rec) {
			t.Fatalf("round%d: retained path must not be in Excluded: excluded=%+v", round, rec.Excluded)
		}
		// Real metrics, not a zeroed stub.
		if len(rec.Selected.RankKey) == 0 {
			t.Fatalf("round%d: retained Selected must carry rank keys: %+v", round, rec.Selected)
		}
		if len(rec.Selected.Metrics) == 0 {
			t.Fatalf("round%d: retained Selected must carry metrics: %+v", round, rec.Selected)
		}
		// Actual confidence (below the 0.3 gate), never a hardcoded zero.
		if rec.Confidence <= 0 {
			t.Fatalf("round%d: retained confidence must be the real value, got %v", round, rec.Confidence)
		}
		if rec.Selected.Confidence > 0 && !approxEq(rec.Confidence, rec.Selected.Confidence) {
			t.Fatalf("round%d: rec confidence %v must match selected confidence %v",
				round, rec.Confidence, rec.Selected.Confidence)
		}
		if rec.Switched {
			t.Fatalf("round%d: retention is not a switch: %+v", round, rec)
		}
		if eng.Current("t") != a.Path.ID {
			t.Fatalf("round%d: retained current must stay %q, got %q", round, a.Path.ID, eng.Current("t"))
		}
	}
}

// F4: a pending switch must not silently keep accumulating across a round where
// nothing is eligible. After an eligible-less gap, confirmations restart.
func TestNoEligible_PendingResetsAcrossGap(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := engineWithNow(base, func(c *DecisionConfig) {
		c.MinDwell = 0
		c.Cooldown = 0
		c.SwitchMargin = 0.1
		c.Confirmations = 2 // default, stated for clarity
	})

	// Round 1: A healthy -> current.
	a := NewPathCandidate(testPath(t, "cur.example", ""))
	fullMetrics(&a, base, 30, 40, 0.01, 3, 3_000_000, 30)
	if rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{a}); err != nil ||
		rec.Selected == nil || rec.Selected.Path.ID != a.Path.ID {
		t.Fatalf("setup A: %+v err=%v", rec, err)
	}

	// Round 2: B is a much better eligible challenger -> first confirmation,
	// current A kept, pending=B (1/2).
	b := NewPathCandidate(testPath(t, "chal.example", "eth1"))
	a2 := NewPathCandidate(testPath(t, "cur.example", ""))
	fullMetrics(&a2, base, 30, 40, 0.01, 3, 3_000_000, 30)
	fullMetrics(&b, base, 30, 40, 0.001, 3, 3_000_000, 30)
	rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{a2, b})
	if err != nil {
		t.Fatalf("round2: %v", err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != a.Path.ID || rec.Switched {
		t.Fatalf("round2: first confirmation must keep A and not switch: %+v", rec)
	}
	if !strings.Contains(rec.Reason, "confirmation pending") {
		t.Fatalf("round2 reason = %q", rec.Reason)
	}

	// Round 3: nothing is eligible (both paths drop to exploration). The retained
	// current is A, but the pending B-challenger must be reset, not carried.
	aLow := lowConfGeneralCandidate(t, "cur.example", "", base)
	bLow := lowConfGeneralCandidate(t, "chal.example", "eth1", base)
	if aLow.Path.ID != a.Path.ID {
		t.Fatalf("round3: A id must be stable")
	}
	if rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{aLow, bLow}); err != nil {
		t.Fatalf("round3: %v", err)
	} else if rec.Selected == nil || rec.Selected.Path.ID != a.Path.ID {
		t.Fatalf("round3: A still in exploration must be retained: %+v", rec)
	}

	// Round 4: B is eligible and better again. Because pending was reset in the
	// eligible-less gap, this is a FRESH first confirmation (1/2), not a second,
	// so no switch yet.
	a4 := NewPathCandidate(testPath(t, "cur.example", ""))
	fullMetrics(&a4, base, 30, 40, 0.01, 3, 3_000_000, 30)
	b4 := NewPathCandidate(testPath(t, "chal.example", "eth1"))
	fullMetrics(&b4, base, 30, 40, 0.001, 3, 3_000_000, 30)
	rec, err = eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{a4, b4})
	if err != nil {
		t.Fatalf("round4: %v", err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != a.Path.ID {
		t.Fatalf("round4: pending was reset, so A must still be selected (not switched): %+v", rec.Selected)
	}
	if rec.Switched {
		t.Fatalf("round4: a switch across the eligible-less gap means pending never reset: %+v", rec)
	}
	if !strings.Contains(rec.Reason, "confirmation pending") {
		t.Fatalf("round4 reason = %q, want a fresh pending confirmation", rec.Reason)
	}
}

// F6: current is excluded and gone, but another low-confidence path exists. The
// engine abandons the bad current and produces a fresh provisional pick, keeping
// Previous and reporting the applied-path change via Switched.
func TestNoEligible_AbandonCurrent_PicksProvisionalFromExploration(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := engineWithNow(base, nil)

	a := NewPathCandidate(testPath(t, "keep.example", ""))
	fullMetrics(&a, base, 30, 40, 0.001, 3, 3_000_000, 30)
	if rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{a}); err != nil ||
		rec.Selected == nil || rec.Selected.Path.ID != a.Path.ID {
		t.Fatalf("setup: %+v err=%v", rec, err)
	}

	// Round 2: A is now invalid (excluded). C survives constraints but is low
	// confidence (exploration). No eligible candidate remains.
	aBad := NewPathCandidate(testPath(t, "keep.example", ""))
	aBad.Path.Validation = domain.ValidationInvalid
	aBad.Path.InvalidationReason = domain.InvalidationProbeFailed
	fullMetrics(&aBad, base, 30, 40, 0.001, 3, 3_000_000, 30)
	cLow := lowConfGeneralCandidate(t, "alt.example", "eth1", base)

	rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{aBad, cLow})
	if err != nil {
		t.Fatalf("round2: %v", err)
	}
	if rec.Selected == nil {
		t.Fatalf("round2: an exploration path must yield a provisional pick: %+v", rec)
	}
	if rec.Selected.Path.ID == a.Path.ID {
		t.Fatalf("round2: must not return the excluded current A: %+v", rec.Selected)
	}
	if selectedInExcluded(rec) {
		t.Fatalf("round2: Selected must not be excluded: excluded=%+v", rec.Excluded)
	}
	if rec.Selected.Path.ID != cLow.Path.ID {
		t.Fatalf("round2: provisional pick = %q, want C %q", rec.Selected.Path.ID, cLow.Path.ID)
	}
	if !rec.Provisional {
		t.Fatalf("round2: provisional re-pick must be flagged: %+v", rec)
	}
	if rec.Previous != a.Path.ID {
		t.Fatalf("round2: Previous = %q, want abandoned A %q", rec.Previous, a.Path.ID)
	}
	if !rec.Switched {
		t.Fatalf("round2: applied path changed from A to C, Switched must be true: %+v", rec)
	}
	if eng.Current("t") != cLow.Path.ID {
		t.Fatalf("round2: current = %q, want provisional C %q", eng.Current("t"), cLow.Path.ID)
	}
}

// F7: with no candidates at all, the engine must not fabricate anything.
func TestNoEligible_NoCandidates_NoFabrication(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := engineWithNow(base, nil)

	// Cold, no candidates.
	rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, nil)
	if err != nil {
		t.Fatalf("empty decide must not error: %v", err)
	}
	if rec.Selected != nil || rec.Switched || rec.Provisional {
		t.Fatalf("no candidates -> nothing selected/fabricated: %+v", rec)
	}
	if eng.Current("t") != "" {
		t.Fatalf("no candidates -> current stays empty, got %q", eng.Current("t"))
	}

	// Establish a current, then send an empty round: it must be cleared, and no
	// switch fabricated.
	a := NewPathCandidate(testPath(t, "keep.example", ""))
	fullMetrics(&a, base, 30, 40, 0.001, 3, 3_000_000, 30)
	if rec, err := eng.Decide("t", domain.WorkloadGeneralVPN, 1, []PathCandidate{a}); err != nil ||
		rec.Selected == nil || rec.Selected.Path.ID != a.Path.ID {
		t.Fatalf("setup: %+v err=%v", rec, err)
	}
	rec, err = eng.Decide("t", domain.WorkloadGeneralVPN, 1, nil)
	if err != nil {
		t.Fatalf("empty round must not error: %v", err)
	}
	if rec.Selected != nil || rec.Switched {
		t.Fatalf("empty round after a current -> no fabrication: %+v", rec)
	}
	if eng.Current("t") != "" {
		t.Fatalf("absent (empty) round must clear current, got %q", eng.Current("t"))
	}
	if rec.Previous != a.Path.ID {
		t.Fatalf("Previous must remember the dropped path: %q", rec.Previous)
	}
}
