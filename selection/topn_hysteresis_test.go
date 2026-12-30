package selection

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

// Regression tests for the Top-N truncation bypass in the eligible branch of
// decideWithPareto (issue pg-1230, top-N hysteresis).
//
// Failure mode under test, one shape per case:
//
//	T0  Ranked is truncated to TopN before the current path is looked up, so an
//	    eligible current that merely dropped below the window reads as
//	    "disappeared" and is routed through the failover branch — switching with
//	    no margin, no dwell and no confirmations.
//	T1  confidence reported is the top-ranked candidate's even when hysteresis
//	    retained a different (lower-confidence) path.
//
// Bound failure modes (T0 split by which guard was being bypassed):
// FM1 margin, FM2 dwell, FM3 confirmations (then a real switch on the second
// quorum), FM4 the genuine elimination case that must still fail over
// (guard test), FM5 reported confidence follows Selected, FM6 an off-window
// current keeps its full rank vector and carries Weight = 0 while the Ranked
// window stays exactly TopN long, FM7 the in-window current keeps its weighted
// window object, FM8 the no-comparable-keys branch reached from off-window.

const topNHystWorkload domain.Workload = "topn_hysteresis_workload"

func topNHystPolicy(topN int) WorkloadPolicy {
	return WorkloadPolicy{
		ID: "topn-hyst-v1", Workload: topNHystWorkload, TopN: topN,
		MaxAge: time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		RankKeys: []RankKey{
			{Metric: MetricLossRate, Direction: LowerIsBetter, Aggregation: AggMean},
			{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50},
		},
		WeightMetric: MetricThroughputDown, WeightDirection: HigherIsBetter,
	}
}

// topNHystEngine builds an engine on a fixed clock with a single-slot Ranked
// window and the hysteresis knobs named by each case.
func topNHystEngine(t *testing.T, now time.Time, topN int, mutate func(*DecisionConfig)) *DecisionEngine {
	t.Helper()
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	cfg.TopN = topN
	if mutate != nil {
		mutate(&cfg)
	}
	eng, err := NewDecisionEngineChecked(numericRegistry(t, topNHystPolicy(topN)), cfg)
	if err != nil {
		t.Fatal(err)
	}
	return eng
}

// topNHystCand is a candidate whose every sample carries the same confidence,
// so the candidate confidence is exactly that value (min over its metrics).
func topNHystCand(t *testing.T, host, entry string, loss, p50, throughput, confidence float64, at time.Time) PathCandidate {
	t.Helper()
	c := NewPathCandidate(testPath(t, host, entry))
	addMetricConf(&c, MetricLossRate, loss, confidence, at)
	addMetricConf(&c, MetricRTTp50, p50, confidence, at)
	addMetricConf(&c, MetricThroughputDown, throughput, confidence, at)
	return c
}

func rankedIDs(paths []RankedPath) []domain.PathID {
	out := make([]domain.PathID, 0, len(paths))
	for _, p := range paths {
		out = append(out, p.Path.ID)
	}
	return out
}

func containsID(ids []domain.PathID, id domain.PathID) bool {
	for _, got := range ids {
		if got == id {
			return true
		}
	}
	return false
}

// FM1: TopN=1, current slides to second place on a small gain. The margin check
// must still run against the current path instead of failing over to the window
// head. The gain percentage in the reason is the fidelity assertion: it can only
// appear if the off-window current was rebuilt with its real rank values.
func TestTopNOffWindowCurrentStillCheckedAgainstSwitchMargin(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	now := base
	eng := topNHystEngine(t, now, 1, func(c *DecisionConfig) {
		c.SwitchMargin = 0.8 // 50% gain must not clear it
		c.MinDwell = 0
		c.Cooldown = 0
		c.Confirmations = 1
	})

	cur := topNHystCand(t, "cur.example", "", 0.010, 100, 1_000_000, 1, base)
	if rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur}); err != nil || rec.Selected == nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("setup: rec=%+v err=%v", rec, err)
	}

	// Challenger wins the first rank key by 50% (0.010 -> 0.005) and is the only
	// candidate inside the single-slot window.
	challenger := topNHystCand(t, "chall.example", "", 0.005, 200, 1_000_000, 1, base)
	rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur, challenger})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil {
		t.Fatalf("no selection: %+v", rec)
	}
	if rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("sub-window current must not bypass the margin: selected=%s ranked=%v reason=%q",
			rec.Selected.Path.ID, rankedIDs(rec.Ranked), rec.Reason)
	}
	if rec.Switched {
		t.Fatalf("margin-blocked decision reported Switched=true: %+v", rec)
	}
	if !strings.Contains(rec.Reason, "switch margin not met") || !strings.Contains(rec.Reason, "50.0%") {
		t.Fatalf("reason must carry the measured gain: %q", rec.Reason)
	}
	if st := eng.targets["t"]; st.pending != "" || st.pendingWins != 0 {
		t.Fatalf("blocked switch must reset pending: pending=%q wins=%d", st.pending, st.pendingWins)
	}
}

// FM2: same shape, but the gain clears the margin and minimum dwell has not
// elapsed. Dwell must hold the current path.
func TestTopNOffWindowCurrentRespectsMinimumDwell(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	now := base
	eng := topNHystEngine(t, now, 1, func(c *DecisionConfig) {
		c.SwitchMargin = 0.1
		c.MinDwell = 10 * time.Second
		c.Cooldown = 0
		c.Confirmations = 1
	})

	cur := topNHystCand(t, "cur.example", "", 0.010, 100, 1_000_000, 1, base)
	if rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur}); err != nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("setup: rec=%+v err=%v", rec, err)
	}

	now = base.Add(5 * time.Second)
	curFresh := topNHystCand(t, "cur.example", "", 0.010, 100, 1_000_000, 1, now)
	challenger := topNHystCand(t, "chall.example", "", 0.005, 200, 1_000_000, 1, now)
	rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{curFresh, challenger})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != curFresh.Path.ID {
		t.Fatalf("dwell must retain the sub-window current: selected=%+v ranked=%v reason=%q",
			rec.Selected, rankedIDs(rec.Ranked), rec.Reason)
	}
	if rec.Switched || !strings.Contains(rec.Reason, "dwell") {
		t.Fatalf("dwell bypassed: switched=%v reason=%q", rec.Switched, rec.Reason)
	}
	if !contains(rec.ReevaluateWhen, "dwell time elapses") {
		t.Fatalf("ReevaluateWhen must advertise the dwell deadline: %v", rec.ReevaluateWhen)
	}
}

// FM3: dwell and cooldown are clear and the gain is big enough, so the switch
// still needs the full confirmation quorum. The first round holds, the second
// switches.
func TestTopNOffWindowCurrentRequiresConfirmations(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	now := base
	eng := topNHystEngine(t, now, 1, func(c *DecisionConfig) {
		c.SwitchMargin = 0.1
		c.MinDwell = 0
		c.Cooldown = 0
		c.Confirmations = 2
	})

	cur := topNHystCand(t, "cur.example", "", 0.010, 100, 1_000_000, 1, base)
	if rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur}); err != nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("setup: rec=%+v err=%v", rec, err)
	}

	// Round 1 of the quorum: still inside the window-less state, must hold.
	now = base.Add(1 * time.Second)
	curFresh := topNHystCand(t, "cur.example", "", 0.010, 100, 1_000_000, 1, now)
	challenger := topNHystCand(t, "chall.example", "", 0.005, 200, 1_000_000, 1, now)
	rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{curFresh, challenger})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != curFresh.Path.ID || rec.Switched {
		t.Fatalf("first confirmation must not switch: selected=%+v switched=%v", rec.Selected, rec.Switched)
	}
	if !strings.Contains(rec.Reason, "confirmation pending (1/2)") {
		t.Fatalf("reason = %q", rec.Reason)
	}

	// Round 2: quorum reached, the switch goes to the window head.
	now = base.Add(2 * time.Second)
	curFresh2 := topNHystCand(t, "cur.example", "", 0.010, 100, 1_000_000, 1, now)
	challenger2 := topNHystCand(t, "chall.example", "", 0.005, 200, 1_000_000, 1, now)
	rec, err = eng.Decide("t", topNHystWorkload, 1, []PathCandidate{curFresh2, challenger2})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != challenger2.Path.ID || !rec.Switched {
		t.Fatalf("quorum must switch: selected=%+v switched=%v reason=%q", rec.Selected, rec.Switched, rec.Reason)
	}
	if rec.Previous != curFresh2.Path.ID {
		t.Fatalf("Previous = %q, want %q", rec.Previous, curFresh2.Path.ID)
	}
	if st := eng.targets["t"]; st.current != challenger2.Path.ID || st.pending != "" || st.pendingWins != 0 {
		t.Fatalf("runtime state after switch: current=%q pending=%q wins=%d", st.current, st.pending, st.pendingWins)
	}
}

// FM4 (guard test, not a fix test): a current path that really left the
// eligible set must still fail over immediately, with the failover reason.
// Role marker per writing-tests: this passes on the unfixed code too; it goes
// red if the fix is made by "always keep the current path regardless", which is
// why the failover path must stay pinned.
func TestTopNGenuineEliminationStillFailsover(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := topNHystEngine(t, base, 1, func(c *DecisionConfig) {
		c.SwitchMargin = 0.1
		c.MinDwell = time.Hour // must be irrelevant for a real elimination
		c.Cooldown = time.Hour
		c.Confirmations = 5
	})

	cur := topNHystCand(t, "cur.example", "", 0.010, 100, 1_000_000, 1, base)
	if rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur}); err != nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("setup: rec=%+v err=%v", rec, err)
	}

	// Same path, now excluded by validation: it is still offered as a candidate,
	// so only the eligible set can retire it.
	eliminated := topNHystCand(t, "cur.example", "", 0.010, 100, 1_000_000, 1, base)
	eliminated.Path.Validation = domain.ValidationInvalid
	eliminated.Path.InvalidationReason = domain.InvalidationProbeFailed
	challenger := topNHystCand(t, "chall.example", "", 0.005, 200, 1_000_000, 1, base)
	rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{eliminated, challenger})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != challenger.Path.ID || !rec.Switched {
		t.Fatalf("eliminated current must fail over: selected=%+v switched=%v reason=%q",
			rec.Selected, rec.Switched, rec.Reason)
	}
	if !strings.Contains(rec.Reason, "failover") {
		t.Fatalf("reason = %q", rec.Reason)
	}
	if !containsID(rankedIDs(rec.Ranked), challenger.Path.ID) {
		t.Fatalf("failover target must be inside the window: ranked=%v", rankedIDs(rec.Ranked))
	}
	if rec.Previous != eliminated.Path.ID {
		t.Fatalf("Previous = %q, want %q", rec.Previous, eliminated.Path.ID)
	}
	found := false
	for _, ex := range rec.Excluded {
		if ex.PathID == eliminated.Path.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("eliminated path must be reported as excluded: %+v", rec.Excluded)
	}
}

// FM5: the recommendation reports the confidence of the path it actually
// selected, not of the best candidate in the window.
func TestTopNConfidenceFollowsSelectedPath(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := topNHystEngine(t, base, 1, func(c *DecisionConfig) {
		c.SwitchMargin = 0.8 // hold the current path
		c.MinDwell = 0
		c.Cooldown = 0
		c.Confirmations = 1
	})

	// The current path is eligible but only half trustworthy.
	cur := topNHystCand(t, "cur.example", "", 0.010, 100, 1_000_000, 0.6, base)
	if rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur}); err != nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("setup: rec=%+v err=%v", rec, err)
	}

	challenger := topNHystCand(t, "chall.example", "", 0.005, 200, 1_000_000, 1.0, base)
	rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur, challenger})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("setup for confidence check failed: selected=%+v reason=%q", rec.Selected, rec.Reason)
	}
	if rec.Selected.Confidence >= 0.9 {
		t.Fatalf("fixture wrong: retained current should be the low-confidence path, got %.3f", rec.Selected.Confidence)
	}
	if math.Abs(rec.Confidence-rec.Selected.Confidence) > 1e-9 {
		t.Fatalf("rec.Confidence = %.3f, want Selected.Confidence = %.3f", rec.Confidence, rec.Selected.Confidence)
	}
	if rec.Confidence >= 0.9 {
		t.Fatalf("rec.Confidence still reports the best candidate: %.3f", rec.Confidence)
	}
	// The window head keeps its own confidence: the fix is about the aggregate
	// field, not about downgrading Ranked.
	if rec.Ranked[0].Confidence <= 0.9 {
		t.Fatalf("Ranked head confidence must stay its own: %.3f", rec.Ranked[0].Confidence)
	}
}

// FM6: the Ranked window is not widened to smuggle the current path back in,
// and the off-window current is a full RankedPath whose Weight is zero because
// it is outside the weighted set.
func TestTopNWindowStaysTruncatedAndOffWindowCurrentIsComplete(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := topNHystEngine(t, base, 1, func(c *DecisionConfig) {
		c.SwitchMargin = 0.8
		c.MinDwell = 0
		c.Cooldown = 0
		c.Confirmations = 1
	})

	cur := topNHystCand(t, "cur.example", "", 0.010, 100, 1_000_000, 1, base)
	if rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur}); err != nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("setup: rec=%+v err=%v", rec, err)
	}
	challenger := topNHystCand(t, "chall.example", "", 0.005, 200, 1_000_000, 1, base)
	rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur, challenger})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Ranked) != 1 || rec.Ranked[0].Path.ID != challenger.Path.ID {
		t.Fatalf("Ranked must stay the TopN=1 window: %v", rankedIDs(rec.Ranked))
	}
	if containsID(rankedIDs(rec.Ranked), cur.Path.ID) {
		t.Fatalf("current must not be reinserted into Ranked: %v", rankedIDs(rec.Ranked))
	}
	if math.Abs(rec.Ranked[0].Weight-1) > 1e-9 {
		t.Fatalf("single-slot window must normalize to weight 1, got %v", rec.Ranked[0].Weight)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("expected retained current: %+v", rec.Selected)
	}
	// Off-window current: no share of the dispersion weights.
	if rec.Selected.Weight != 0 {
		t.Fatalf("off-window current weight = %v, want 0", rec.Selected.Weight)
	}
	// But its rank view is complete: both configured keys present with values.
	if len(rec.Selected.RankKey) != 2 {
		t.Fatalf("off-window current rank keys = %+v, want 2 entries", rec.Selected.RankKey)
	}
	for _, want := range []struct {
		metric string
		value  float64
	}{{MetricLossRate, 0.010}, {MetricRTTp50, 100}} {
		got := rec.Selected.Metrics[want.metric]
		if !got.Present || math.Abs(got.Value-want.value) > 1e-9 {
			t.Fatalf("off-window current metric %s = %+v, want present value %v", want.metric, got, want.value)
		}
	}
	// Both configured rank keys are carried in order and usable.
	for i, key := range topNHystPolicy(1).RankKeys {
		if rec.Selected.RankKey[i].Metric != key.Metric || !rec.Selected.RankKey[i].Present {
			t.Fatalf("rank key %d = %+v, want %s present", i, rec.Selected.RankKey[i], key.Metric)
		}
	}
}

// FM7 (guard test): when the current path is inside the window it must still be
// selected from the weighted Ranked slice, not rebuilt off-window. Passes on the
// unfixed code; red if the lookup preferred the eligible set over Ranked.
func TestTopNInWindowCurrentKeepsWeightedWindowObject(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := topNHystEngine(t, base, 3, func(c *DecisionConfig) {
		c.SwitchMargin = 0.8
		c.MinDwell = 0
		c.Cooldown = 0
		c.Confirmations = 1
	})

	cur := topNHystCand(t, "cur.example", "", 0.010, 100, 1_000_000, 1, base)
	if rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur}); err != nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("setup: rec=%+v err=%v", rec, err)
	}
	challenger := topNHystCand(t, "chall.example", "", 0.005, 200, 1_000_000, 1, base)
	rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur, challenger})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Ranked) != 2 {
		t.Fatalf("TopN=3 with two candidates must expose both: %v", rankedIDs(rec.Ranked))
	}
	if rec.Selected == nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("expected retained current: %+v", rec.Selected)
	}
	var inWindow *RankedPath
	for i := range rec.Ranked {
		if rec.Ranked[i].Path.ID == cur.Path.ID {
			inWindow = &rec.Ranked[i]
		}
	}
	if inWindow == nil {
		t.Fatal("current missing from window")
	}
	if rec.Selected.Weight != inWindow.Weight || rec.Selected.Weight <= 0 {
		t.Fatalf("in-window current must keep its weight: selected=%v window=%v", rec.Selected.Weight, inWindow.Weight)
	}
	if !containsID(rankedIDs(rec.Ranked), cur.Path.ID) {
		t.Fatal("in-window current must remain in Ranked")
	}
}

// FM8: an off-window current that ties every rank key must be retained through
// the "no comparable rank keys" branch, not failed over.
func TestTopNOffWindowCurrentWithTiedKeysIsRetained(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := topNHystEngine(t, base, 1, func(c *DecisionConfig) {
		c.SwitchMargin = 0
		c.MinDwell = 0
		c.Cooldown = 0
		c.Confirmations = 1
	})

	a := topNHystCand(t, "a.example", "", 0.010, 100, 1_000_000, 1, base)
	b := topNHystCand(t, "b.example", "", 0.010, 100, 1_000_000, 1, base)
	// Rank vectors tie, so PathID breaks the order: current must be the one that
	// sorts second, which puts it outside the TopN=1 window.
	first, second := a, b
	if first.Path.ID > second.Path.ID {
		first, second = b, a
	}
	if rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{second}); err != nil || rec.Selected.Path.ID != second.Path.ID {
		t.Fatalf("setup: rec=%+v err=%v", rec, err)
	}
	rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{second, first})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != second.Path.ID {
		t.Fatalf("tied sub-window current must be retained: selected=%+v ranked=%v reason=%q",
			rec.Selected, rankedIDs(rec.Ranked), rec.Reason)
	}
	if rec.Switched || !strings.Contains(rec.Reason, "no comparable") {
		t.Fatalf("tied keys must not switch: switched=%v reason=%q", rec.Switched, rec.Reason)
	}
	if st := eng.targets["t"]; st.pending != "" || st.pendingWins != 0 {
		t.Fatalf("pending must not accumulate when keys tie: pending=%q wins=%d", st.pending, st.pendingWins)
	}
}

func contains(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}
