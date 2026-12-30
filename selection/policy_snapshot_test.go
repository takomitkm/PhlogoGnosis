package selection

import (
	"math"
	"sync"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
)

// snapshotWorkload is a private test workload so the snapshot-safety policies
// below never collide with the built-in registry or numericWorkload.
const snapshotWorkload = domain.Workload("snapshot_safety")

// These tests pin the deep-copy contract of PolicyRegistry.Register / Get /
// ByID. Register and the two public getters must hand back snapshots whose
// Constraints (including each Constraint.Values) and RankKeys do not alias any
// other party's backing arrays. Before the fix all three were shallow struct
// copies, so a caller — or one getter handle — could mutate the shared backing
// arrays: setting Constraints[i].Value to NaN smuggled an unvalidated threshold
// past Validate and into Decide, where rv.Value > NaN is always false and the
// hard constraint silently stops excluding anything.
//
// Each test here must fail as an ASSERTION on the un-fixed tree (they call only
// the public API, never the private peek/snapshot helpers), so reverting the fix
// turns them red rather than producing a build error.

// newSnapshotPolicy is the custom policy shared by the mutation tests. It
// carries a transport constraint (to exercise Constraint.Values), a finite max
// threshold (the NaN-bypass target) and one rank key.
func newSnapshotPolicy(id string, w domain.Workload) WorkloadPolicy {
	return WorkloadPolicy{
		ID: id, Workload: w, TopN: 3,
		MaxAge: 2 * time.Minute, MinConfidence: 0.3, DecisionTTL: 30 * time.Second,
		Constraints: []Constraint{
			{Kind: ConstraintTransport, Metric: "", Values: []string{"tcp", "udp"}},
			{Kind: ConstraintMax, Metric: MetricRTTp50, Value: 100},
		},
		RankKeys: []RankKey{{Metric: MetricRTTp50, Direction: LowerIsBetter, Aggregation: AggP50}},
	}
}

// assertPristine checks that a stored/returned policy still holds the original,
// validated values, i.e. it was not reached through an aliased backing array.
func assertPristine(t *testing.T, where string, p WorkloadPolicy) {
	t.Helper()
	if len(p.Constraints) != 2 {
		t.Fatalf("%s: Constraints length = %d, want 2", where, len(p.Constraints))
	}
	if p.Constraints[0].Kind != ConstraintTransport || len(p.Constraints[0].Values) != 2 {
		t.Fatalf("%s: transport constraint shape changed: %+v", where, p.Constraints[0])
	}
	if p.Constraints[0].Values[0] != "tcp" || p.Constraints[0].Values[1] != "udp" {
		t.Errorf("%s: Constraint.Values leaked through aliasing: %v", where, p.Constraints[0].Values)
	}
	if math.IsNaN(p.Constraints[1].Value) {
		t.Errorf("%s: Constraint.Value leaked NaN through aliasing", where)
	}
	if p.Constraints[1].Value != 100 {
		t.Errorf("%s: Constraint.Value = %v, want 100 (stored max threshold was poisoned)", where, p.Constraints[1].Value)
	}
	if len(p.RankKeys) != 1 || p.RankKeys[0].Metric != MetricRTTp50 {
		t.Errorf("%s: RankKey leaked through aliasing: %+v", where, p.RankKeys)
	}
}

// FM-1: Register must store its own snapshot; mutating the caller's policy
// (Value -> NaN, a Values element, a RankKey metric) after Register cannot
// reach the stored policy visible through Get or ByID.
func TestRegisterSnapshotsCallerSlices(t *testing.T) {
	reg := NewPolicyRegistry()
	p := newSnapshotPolicy("snap-register", snapshotWorkload)
	if err := reg.Register(p); err != nil {
		t.Fatal(err)
	}
	// Poison the caller's copy through every shared array.
	p.Constraints[0].Values[0] = "poisoned"
	p.Constraints[1].Value = math.NaN()
	p.RankKeys[0].Metric = "poisoned.metric"

	if got, ok := reg.Get(snapshotWorkload); !ok {
		t.Fatal("policy missing after Register")
	} else {
		assertPristine(t, "Get-after-caller-mutate", got)
	}
	if got, ok := reg.ByID("snap-register"); !ok {
		t.Fatal("policy missing by ID after Register")
	} else {
		assertPristine(t, "ByID-after-caller-mutate", got)
	}
}

// FM-2: A handle returned by Get must be independent of the stored policy —
// poisoning it must not change what a later Get/ByID or the engine sees.
func TestGetReturnsIndependentSnapshot(t *testing.T) {
	reg := NewPolicyRegistry()
	if err := reg.Register(newSnapshotPolicy("snap-get", snapshotWorkload)); err != nil {
		t.Fatal(err)
	}
	handle, ok := reg.Get(snapshotWorkload)
	if !ok {
		t.Fatal("Get returned not-ok")
	}
	handle.Constraints[0].Values[1] = "poisoned"
	handle.Constraints[1].Value = math.NaN()
	handle.RankKeys[0].Aggregation = AggP99

	assertPristine(t, "Get-handle-poison vs Get", fresh(t, reg, snapshotWorkload))
	assertPristine(t, "Get-handle-poison vs ByID", byIDFresh(t, reg, "snap-get"))
}

// FM-3: The same guarantee for ByID — a poisoned ByID handle must not reach the
// store or a concurrent Get handle.
func TestByIDReturnsIndependentSnapshot(t *testing.T) {
	reg := NewPolicyRegistry()
	if err := reg.Register(newSnapshotPolicy("snap-byid", snapshotWorkload)); err != nil {
		t.Fatal(err)
	}
	handle, ok := reg.ByID("snap-byid")
	if !ok {
		t.Fatal("ByID returned not-ok")
	}
	handle.Constraints[0].Values[0] = "poisoned"
	handle.Constraints[1].Value = math.NaN()
	handle.RankKeys[0].Metric = "poisoned.metric"

	assertPristine(t, "ByID-handle-poison vs ByID", byIDFresh(t, reg, "snap-byid"))
	assertPristine(t, "ByID-handle-poison vs Get", fresh(t, reg, snapshotWorkload))
}

// FM-4: Two getter handles (Get and ByID, and two Gets) must not alias each
// other's backing arrays — poisoning one never shows in the other.
func TestGetterHandlesAreMutuallyIndependent(t *testing.T) {
	reg := NewPolicyRegistry()
	if err := reg.Register(newSnapshotPolicy("snap-mutual", snapshotWorkload)); err != nil {
		t.Fatal(err)
	}
	a, _ := reg.Get(snapshotWorkload)
	b, _ := reg.ByID("snap-mutual")
	c, _ := reg.Get(snapshotWorkload)
	a.Constraints[1].Value = math.NaN()
	a.RankKeys[0].Aggregation = AggP99
	a.Constraints[0].Values[1] = "poisoned"

	if math.IsNaN(b.Constraints[1].Value) || math.IsNaN(c.Constraints[1].Value) {
		t.Error("getter handles shared the Constraints backing array")
	}
	if b.RankKeys[0].Aggregation == AggP99 || c.RankKeys[0].Aggregation == AggP99 {
		t.Error("getter handles shared the RankKeys backing array")
	}
	if b.Constraints[0].Values[1] == "poisoned" || c.Constraints[0].Values[1] == "poisoned" {
		t.Error("getter handles shared a Constraint.Values backing array")
	}
}

// FM-5 (guard / positive control): the decision harness is genuinely capable of
// selecting the candidate when it satisfies the max constraint, so FM-6's
// "not selected" is a real exclusion signal rather than a cold-start artifact.
func TestDecideSelectsWhenWithinConstraint(t *testing.T) {
	now := time.Now().UTC()
	reg := NewPolicyRegistry()
	if err := reg.Register(newSnapshotPolicy("snap-decide", snapshotWorkload)); err != nil {
		t.Fatal(err)
	}
	eng, err := NewDecisionEngineChecked(reg, decideConfigNow(now))
	if err != nil {
		t.Fatal(err)
	}
	cand := NewPathCandidate(testPath(t, "target.example", ""))
	// p50 = 50 is below the max=100 constraint, so this path must be selectable.
	fullMetrics(&cand, now, 50, 60, 0.001, 1, 1_000_000, 10)
	rec, err := eng.Decide("t", snapshotWorkload, 1, []PathCandidate{cand})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != cand.Path.ID {
		t.Fatalf("positive control: expected selection within constraint, got %+v", rec)
	}
}

// FM-6 (the exploit): poisoning a getter handle's max threshold to NaN must not
// change what Decide enforces. Decide must still exclude the 500ms candidate
// against the pristine stored max=100, because the registry never handed the
// caller a view of its own backing array.
func TestPoisonedGetterHandleCannotBypassConstraintInDecide(t *testing.T) {
	now := time.Now().UTC()
	reg := NewPolicyRegistry()
	if err := reg.Register(newSnapshotPolicy("snap-bypass", snapshotWorkload)); err != nil {
		t.Fatal(err)
	}
	// Poison through BOTH public getters, so either aliasing direction fails.
	if h, ok := reg.Get(snapshotWorkload); ok {
		h.Constraints[1].Value = math.NaN()
	}
	if h, ok := reg.ByID("snap-bypass"); ok {
		h.Constraints[1].Value = math.NaN()
	}
	eng, err := NewDecisionEngineChecked(reg, decideConfigNow(now))
	if err != nil {
		t.Fatal(err)
	}
	cand := NewPathCandidate(testPath(t, "target.example", ""))
	// p50 = 500 is above the pristine max=100, so the path must be excluded.
	fullMetrics(&cand, now, 500, 600, 0.001, 1, 1_000_000, 10)
	rec, err := eng.Decide("t", snapshotWorkload, 1, []PathCandidate{cand})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected != nil {
		t.Errorf("poisoned getter handle bypassed the max=100 constraint: selected %s at p50=500ms", rec.Selected.Path.ID)
	}
	excluded := false
	for _, ex := range rec.Excluded {
		if ex.PathID == cand.Path.ID {
			excluded = true
			break
		}
	}
	if !excluded {
		t.Errorf("violating candidate was not excluded after poisoning a getter handle: %+v", rec)
	}
}

// FM-7: Concurrent getters each poisoning their own handle must never corrupt
// the shared store or one another. Runs under -race to prove peek/snapshot do
// not introduce a data race on the registry's immutable stored arrays.
func TestConcurrentGetterSnapshotsAreIsolated(t *testing.T) {
	reg := NewPolicyRegistry()
	if err := reg.Register(newSnapshotPolicy("snap-conc", snapshotWorkload)); err != nil {
		t.Fatal(err)
	}
	const goroutines = 8
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h, ok := reg.Get(snapshotWorkload)
			if !ok {
				t.Errorf("goroutine %d: Get returned not-ok", i)
				return
			}
			h.Constraints[1].Value = math.NaN()
			h.Constraints[0].Values[0] = "poisoned"
			h.RankKeys[0].Aggregation = AggP99
			// A fresh read in the same goroutine must still be pristine.
			if chk, ok := reg.ByID("snap-conc"); ok {
				if math.IsNaN(chk.Constraints[1].Value) {
					t.Errorf("goroutine %d: stored Constraint.Value poisoned by a getter handle", i)
				}
				if chk.Constraints[0].Values[0] == "poisoned" {
					t.Errorf("goroutine %d: stored Constraint.Values poisoned by a getter handle", i)
				}
			}
		}(i)
	}
	wg.Wait()
	assertPristine(t, "after-concurrent-poison", fresh(t, reg, snapshotWorkload))
}

func fresh(t *testing.T, reg *PolicyRegistry, w domain.Workload) WorkloadPolicy {
	t.Helper()
	p, ok := reg.Get(w)
	if !ok {
		t.Fatalf("Get(%q) returned not-ok", w)
	}
	return p
}

func byIDFresh(t *testing.T, reg *PolicyRegistry, id string) WorkloadPolicy {
	t.Helper()
	p, ok := reg.ByID(id)
	if !ok {
		t.Fatalf("ByID(%q) returned not-ok", id)
	}
	return p
}

func decideConfigNow(now time.Time) DecisionConfig {
	cfg := DefaultDecisionConfig()
	cfg.Now = func() time.Time { return now }
	return cfg
}
