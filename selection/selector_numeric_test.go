package selection

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/scoring"
)

// Selector numeric-threshold tests (round 7): the legacy node-era Selector
// policy gate. mkNode lives in selection_test.go.

func TestSelectorPolicyValidate(t *testing.T) {
	// Finite policies validate, including the legacy absolute-margin semantics:
	// negative and >1 finite margins are legal (score-difference units, not a
	// [0,1] relative gain) and must keep passing.
	valid := []Policy{
		{},
		{MinSamples: 1, SwitchMargin: 0, Confirmations: 2, KeepCurrentIfHealthy: true},
		{MinSamples: 1, SwitchMargin: 0.1, MinScore: 0, Confirmations: 2},
		{MinSamples: 1, SwitchMargin: 1, MinScore: 1, Confirmations: 2},
		{SwitchMargin: -0.5, MinScore: -1},
		{SwitchMargin: 2.5, MinScore: 0.5},
	}
	for i, p := range valid {
		if err := p.Validate(); err != nil {
			t.Fatalf("valid[%d] rejected: %v", i, err)
		}
	}
	invalid := []Policy{
		{SwitchMargin: math.NaN()},
		{SwitchMargin: math.Inf(1)},
		{SwitchMargin: math.Inf(-1)},
		{MinScore: math.NaN()},
		{MinScore: math.Inf(1)},
		{MinScore: math.Inf(-1)},
	}
	for i, p := range invalid {
		if err := p.Validate(); err == nil {
			t.Fatalf("invalid[%d] accepted: %+v", i, p)
		}
	}
}

func TestNewSelectorCheckedRejectsNonFinitePolicy(t *testing.T) {
	mutators := []func(*Policy){
		func(p *Policy) { p.SwitchMargin = math.NaN() },
		func(p *Policy) { p.SwitchMargin = math.Inf(1) },
		func(p *Policy) { p.SwitchMargin = math.Inf(-1) },
		func(p *Policy) { p.MinScore = math.NaN() },
		func(p *Policy) { p.MinScore = math.Inf(1) },
		func(p *Policy) { p.MinScore = math.Inf(-1) },
	}
	for i, mutate := range mutators {
		p := Policy{MinSamples: 1, SwitchMargin: 0.1, Confirmations: 2, KeepCurrentIfHealthy: true}
		mutate(&p)
		sel, err := NewSelectorChecked(p)
		if err == nil || sel != nil {
			t.Fatalf("case %d: checked must return (nil, error), got (%v, %v)", i, sel, err)
		}
		if !strings.Contains(err.Error(), "invalid selector policy") {
			t.Fatalf("case %d: error = %v", i, err)
		}
	}
}

func TestNewSelectorLegacyInitErrNoStateMutation(t *testing.T) {
	a, b := mkNode(t, "a"), mkNode(t, "b")
	now := time.Now().UTC()
	p := Policy{MinSamples: 1, SwitchMargin: math.NaN(), Confirmations: 2, KeepCurrentIfHealthy: true}
	// Legacy constructor keeps its single-return signature.
	var sel *Selector = NewSelector(p)
	if sel == nil {
		t.Fatal("legacy constructor must still return a *Selector")
	}
	_, err := sel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.9}},
		{Node: b, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.5}},
	}, 1, now)
	if err == nil {
		t.Fatal("legacy selector with NaN switch margin must report initialization error in Decide")
	}
	// No per-target state may be created before the error is returned.
	if len(sel.states) != 0 {
		t.Fatalf("Decide mutated selector state despite initErr: %d states", len(sel.states))
	}
}

// TestNaNSelectorMarginCannotBypassGate proves the gate is closed at the
// constructor boundary rather than silently letting a NaN margin defeat
// `best < current + NaN` (always false) and switch on any candidate.
func TestNaNSelectorMarginCannotBypassGate(t *testing.T) {
	a, b := mkNode(t, "a"), mkNode(t, "b")
	now := time.Now().UTC()
	// Finite contrast: default margin keeps a healthy-but-worse current until
	// confirmation is satisfied, so the engine functions normally.
	finite := NewSelector(Policy{MinSamples: 1, SwitchMargin: 0.1, Confirmations: 2, KeepCurrentIfHealthy: true})
	if _, err := finite.Decide("t", []Candidate{{Node: a, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.9}}}, 1, now); err != nil {
		t.Fatal(err)
	}
	// NaN margin: both constructors refuse to decide.
	nanPolicy := Policy{MinSamples: 1, SwitchMargin: math.NaN(), Confirmations: 2, KeepCurrentIfHealthy: true}
	if _, err := NewSelectorChecked(nanPolicy); err == nil {
		t.Fatal("NaN switch margin accepted by checked constructor")
	}
	nanSel := NewSelector(nanPolicy)
	_, err := nanSel.Decide("t", []Candidate{
		{Node: a, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.4}},
		{Node: b, Healthy: true, SampleCount: 1, Score: scoring.MultiScore{Value: 0.5}},
	}, 1, now.Add(time.Second))
	if err == nil {
		t.Fatal("NaN switch margin must not be usable to decide")
	}
}
