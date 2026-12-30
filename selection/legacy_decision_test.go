package selection

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
	"github.com/takomitkm/PhlogoGnosis/engine"
	"github.com/takomitkm/PhlogoGnosis/scoring"
)

// Legacy Selector decision regression tests (fix/pg1230-legacy).
//
// Failure-mode ledger (each case observed red before the fix, green after):
//  1. Non-finite candidate scores (NaN, +Inf) slip past the MinScore floor
//     because `score < MinScore` is false for them; they must be rejected with
//     isFiniteMetric before the floor and the sort, while finite absolute-score
//     semantics stay intact.
//     -> TestLegacySelectorRejectsNonFiniteCandidateScores
//  2. KeepCurrentIfHealthy with Confirmations == 1 still parks the first win in
//     "pending" instead of switching; the confirmation check must run after the
//     first win is recorded too.
//     -> TestLegacySelectorConfirmationsOneSwitchesOnFirstWin
//  3. With no eligible candidate the selector used to hand back the stale
//     current path as a decision (which passes Validate/Apply); it must clear
//     state and return the existing no-eligible error so the next eligible
//     candidate is an initial selection. The first call must be an initial
//     selection (not a retained path) and the Apply guard is verified by the
//     Validate-only check on a forged stale decision.
//     -> TestLegacySelectorNoEligibleClearsStateAndReturnsError
//  4. AllowedProtocols was stored by reference; a caller mutating the slice
//     after construction silently changed the selector's filter.
//     -> TestNewSelectorClonesAllowedProtocols

// legacyNow is the fixed decision clock shared by these tests.
var legacyNow = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

func legacyProtoNode(t *testing.T, name string, protocol domain.Protocol) domain.Node {
	t.Helper()
	n, err := domain.NewNode(domain.NodeDescriptor{
		ExternalRef: name, IdentityKey: name, Protocol: protocol,
		Endpoint: domain.Endpoint{Host: name + ".example", Port: 443},
	}, 1, legacyNow)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

type legacyRecordingSink struct {
	applied []engine.SelectionDecision
}

func (s *legacyRecordingSink) Current(context.Context, string) (domain.NodeID, error) {
	return "", nil
}

func (s *legacyRecordingSink) Apply(_ context.Context, d engine.SelectionDecision) error {
	s.applied = append(s.applied, d)
	return nil
}

func TestLegacySelectorRejectsNonFiniteCandidateScores(t *testing.T) {
	a, b, c := mkNode(t, "a"), mkNode(t, "b"), mkNode(t, "c")

	// Only non-finite scores: none may pass the eligibility floor even though
	// `NaN < MinScore` and `+Inf < MinScore` are both false. -Inf is included
	// as a guard; it was already dropped by the floor comparison.
	for _, tc := range []struct {
		name  string
		score float64
	}{
		{"NaN", math.NaN()},
		{"+Inf", math.Inf(1)},
		{"-Inf", math.Inf(-1)},
	} {
		sel := NewSelector(Policy{MinSamples: 1, MinScore: 0, Confirmations: 1})
		decision, err := sel.Decide("t", []Candidate{
			{Node: a, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: tc.score}},
		}, 1, legacyNow)
		if err == nil {
			t.Fatalf("%s score: Decide returned %+v, want no eligible candidate error", tc.name, decision)
		}
		if err.Error() != "selection: no eligible candidate" {
			t.Fatalf("%s score: error = %q, want existing no-eligible error", tc.name, err)
		}
	}

	// A non-finite score must not outrank a finite candidate: the finite
	// absolute score wins.
	sel := NewSelector(Policy{MinSamples: 1, MinScore: 0, Confirmations: 1})
	decision, err := sel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: math.NaN()}},
		{Node: b, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: math.Inf(1)}},
		{Node: c, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.5}},
	}, 1, legacyNow)
	if err != nil || decision.NodeID != c.ID || decision.Score != 0.5 || !decision.Confirmed {
		t.Fatalf("finite candidate must win over NaN/+Inf: decision=%+v err=%v", decision, err)
	}

	// Finite absolute-score semantics are unchanged: the floor is inclusive and
	// applies to finite values in either direction (no clamping to [0,1]).
	sel = NewSelector(Policy{MinSamples: 1, MinScore: 0.6, Confirmations: 1})
	decision, err = sel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.59}},
	}, 1, legacyNow)
	if err == nil {
		t.Fatalf("0.59 below MinScore 0.6 must be rejected, got %+v", decision)
	}
	decision, err = sel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.6}},
	}, 1, legacyNow)
	if err != nil || decision.NodeID != a.ID {
		t.Fatalf("0.6 == MinScore must be eligible: decision=%+v err=%v", decision, err)
	}

	sel = NewSelector(Policy{MinSamples: 1, MinScore: -0.5, Confirmations: 1})
	decision, err = sel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: -0.75}},
	}, 1, legacyNow)
	if err == nil {
		t.Fatalf("-0.75 below MinScore -0.5 must be rejected, got %+v", decision)
	}
	decision, err = sel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: -0.25}},
	}, 1, legacyNow)
	if err != nil || decision.NodeID != a.ID {
		t.Fatalf("-0.25 above MinScore -0.5 must be eligible: decision=%+v err=%v", decision, err)
	}
}

func TestLegacySelectorConfirmationsOneSwitchesOnFirstWin(t *testing.T) {
	a, b := mkNode(t, "a"), mkNode(t, "b")
	sel := NewSelector(Policy{
		MinSamples:           1,
		SwitchMargin:         0.1,
		Confirmations:        1,
		Cooldown:             time.Minute,
		KeepCurrentIfHealthy: true,
	})
	first, err := sel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.9}},
		{Node: b, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.5}},
	}, 1, legacyNow)
	if err != nil || first.NodeID != a.ID || !first.Confirmed {
		t.Fatalf("initial selection = %+v err=%v", first, err)
	}

	// One win is enough when Confirmations == 1: b clears the margin and must
	// switch on this very call instead of parking in "pending".
	switched, err := sel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.5}},
		{Node: b, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.9}},
	}, 1, legacyNow.Add(2*time.Minute))
	if err != nil || switched.NodeID != b.ID || switched.Previous != a.ID || !switched.Confirmed {
		t.Fatalf("Confirmations=1 first win must switch immediately: decision=%+v err=%v", switched, err)
	}
	if switched.Reason != "selected best eligible candidate" {
		t.Fatalf("reason = %q, want selected best eligible candidate", switched.Reason)
	}
}

func TestLegacySelectorNoEligibleClearsStateAndReturnsError(t *testing.T) {
	a, b := mkNode(t, "a"), mkNode(t, "b")
	sel := NewSelector(Policy{
		MinSamples:           2,
		MinScore:             0.5,
		SwitchMargin:         0.1,
		Confirmations:        2,
		Cooldown:             time.Minute,
		KeepCurrentIfHealthy: true,
	})

	first, err := sel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 2, Score: scoring.MultiScore{Value: 0.9}},
		{Node: b, Healthy: true, SampleCount: 2, Score: scoring.MultiScore{Value: 0.6}},
	}, 1, legacyNow)
	// Before the fix, the first call with no eligible candidate returned a
	// "no eligible candidate; current path retained" decision for a (Score 0)
	// rather than a real initial selection; the old test suite had no such
	// first-call coverage because a healthy candidate was always supplied.
	if err != nil || first.NodeID != a.ID || !first.Confirmed || first.Reason != "initial selection" {
		t.Fatalf("initial selection = %+v err=%v", first, err)
	}

	// Start a pending confirmation so the no-eligible call has both a current
	// path and pending state to clear.
	pending, err := sel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 2, Score: scoring.MultiScore{Value: 0.6}},
		{Node: b, Healthy: true, SampleCount: 2, Score: scoring.MultiScore{Value: 0.9}},
	}, 1, legacyNow.Add(2*time.Minute))
	if err != nil || pending.NodeID != a.ID || pending.Reason != "candidate confirmation pending" {
		t.Fatalf("pending = %+v err=%v", pending, err)
	}

	// No candidate is eligible: a is unhealthy, b is below MinScore. The stale
	// current path must not be handed back as a decision: that decision would
	// carry the current generation and pass Validate/Apply even though the node
	// is no longer eligible. Demonstrate the stale decision's validity with an
	// explicit Validate call (Validate is the gate Apply uses).
	sink := &legacyRecordingSink{}
	snapshot, err := domain.NewCatalogSnapshot("fake", "r", 1, legacyNow, time.Hour, []domain.Node{a, b})
	if err != nil {
		t.Fatal(err)
	}
	target := domain.OptimizationTarget{ID: "t", Candidates: []domain.NodeID{a.ID, b.ID}, Generation: 1}
	stale := first
	stale.Confirmed = false
	stale.Reason = "no eligible candidate; current path retained"
	if err := sel.Validate(stale, target, snapshot); err != nil {
		t.Fatalf("control: the old retained-current decision must pass the Validate gate: %v", err)
	}
	decision, err := sel.Decide("t", []Candidate{
		{Node: a, Healthy: false, SampleCount: 2, Score: scoring.MultiScore{Value: 0.9}},
		{Node: b, Healthy: true, SampleCount: 2, Score: scoring.MultiScore{Value: 0.4}},
	}, 1, legacyNow.Add(3*time.Minute))
	if err == nil {
		if applyErr := sel.Apply(context.Background(), sink, decision, target, snapshot); applyErr == nil {
			t.Fatalf("stale no-eligible decision for ineligible current %q passed Validate/Apply: %+v", decision.NodeID, decision)
		}
		t.Fatalf("no eligible candidate: Decide returned a decision %+v, want error", decision)
	}
	if err.Error() != "selection: no eligible candidate" {
		t.Fatalf("error = %q, want existing no-eligible error", err)
	}
	if len(sink.applied) != 0 {
		t.Fatalf("no-eligible path applied %d decisions", len(sink.applied))
	}

	st := sel.states["t"]
	if st == nil {
		t.Fatal("state entry missing")
	}
	if st.current != "" || st.pendingID != "" || st.pendingWins != 0 || !st.lastSwitch.IsZero() {
		t.Fatalf("no-eligible must clear current and pending state, got %+v", *st)
	}

	// The next eligible call starts from scratch as an initial selection rather
	// than resurrecting the cleared current path.
	recovered, err := sel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 2, Score: scoring.MultiScore{Value: 0.9}},
		{Node: b, Healthy: true, SampleCount: 2, Score: scoring.MultiScore{Value: 0.8}},
	}, 1, legacyNow.Add(4*time.Minute))
	if err != nil || recovered.NodeID != a.ID || recovered.Previous != "" ||
		recovered.Reason != "initial selection" || !recovered.Confirmed {
		t.Fatalf("post-no-eligible selection = %+v err=%v", recovered, err)
	}
}

func TestNewSelectorClonesAllowedProtocols(t *testing.T) {
	trojan := legacyProtoNode(t, "trojan", domain.ProtocolTrojan)
	vless := legacyProtoNode(t, "vless", domain.ProtocolVLESS)

	// Mutating the caller's slice after construction must not widen the policy.
	allowed := []domain.Protocol{domain.ProtocolTrojan}
	sel := NewSelector(Policy{MinSamples: 1, AllowedProtocols: allowed})
	allowed[0] = domain.ProtocolVLESS
	decision, err := sel.Decide("t", []Candidate{
		{Node: trojan, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.9}},
	}, 1, legacyNow)
	if err != nil || decision.NodeID != trojan.ID || !decision.Confirmed {
		t.Fatalf("cloned AllowedProtocols must keep trojan eligible after caller mutation: decision=%+v err=%v", decision, err)
	}

	// Mutating the caller's slice must not narrow the policy either.
	allowed = []domain.Protocol{domain.ProtocolVLESS}
	checked, err := NewSelectorChecked(Policy{MinSamples: 1, AllowedProtocols: allowed})
	if err != nil {
		t.Fatal(err)
	}
	allowed[0] = domain.ProtocolTrojan
	decision, err = checked.Decide("t", []Candidate{
		{Node: trojan, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.9}},
	}, 1, legacyNow)
	if err == nil {
		t.Fatalf("cloned AllowedProtocols must keep trojan ineligible after caller mutation: %+v", decision)
	}
	if err.Error() != "selection: no eligible candidate" {
		t.Fatalf("error = %q, want existing no-eligible error", err)
	}

	// Guard: a protocol allowed at construction is still accepted.
	sel = NewSelector(Policy{MinSamples: 1, AllowedProtocols: []domain.Protocol{domain.ProtocolVLESS}})
	decision, err = sel.Decide("t", []Candidate{
		{Node: vless, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.9}},
	}, 1, legacyNow)
	if err != nil || decision.NodeID != vless.ID || !decision.Confirmed {
		t.Fatalf("vless must remain eligible under allowed=[vless]: decision=%+v err=%v", decision, err)
	}
}
