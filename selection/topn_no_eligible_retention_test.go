package selection

import (
	"math"
	"testing"
	"time"
)

// Regression for the no-eligible exploration branch: when TopN truncates the
// exploration output window, an existing current path that passed hard
// constraints but sits below the confidence gate must still be provisionally
// retained with its actual confidence and Weight 0, without widening the window
// or switching to another exploration path.
func TestTopNNoEligibleOffWindowCurrentRetainedProvisionally(t *testing.T) {
	base := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	eng := topNHystEngine(t, base, 1, nil)
	policy := topNHystPolicy(1)

	// Current is a low-confidence exploration candidate (below MinConfidence 0.3).
	cur := topNHystCand(t, "cur.example", "", 0.020, 200, 1_000_000, 0.2, base)
	rec, err := eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Selected == nil || rec.Selected.Path.ID != cur.Path.ID || !rec.Provisional {
		t.Fatalf("cold-start setup failed: selected=%+v provisional=%v reason=%q", rec.Selected, rec.Provisional, rec.Reason)
	}
	if math.Abs(rec.Confidence-0.2) > 1e-9 {
		t.Fatalf("cold-start confidence = %v, want 0.2", rec.Confidence)
	}

	// A better-ranked and more trustworthy challenger enters exploration; it
	// takes the single-slot Exploration window, pushing current off-window.
	challenger := topNHystCand(t, "chall.example", "", 0.005, 100, 2_000_000, 0.25, base)
	rec, err = eng.Decide("t", topNHystWorkload, 1, []PathCandidate{cur, challenger})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Exploration) != 1 || rec.Exploration[0].Path.ID != challenger.Path.ID {
		t.Fatalf("Exploration window must stay TopN=1 with challenger only: %v", rankedIDs(rec.Exploration))
	}
	if !rec.Provisional {
		t.Fatal("retention must remain provisional")
	}
	if rec.Selected == nil || rec.Selected.Path.ID != cur.Path.ID {
		t.Fatalf("off-window current must be retained, got selected=%+v reason=%q", rec.Selected, rec.Reason)
	}
	if rec.Switched {
		t.Fatal("no switch should be reported while the current remains retained")
	}
	if math.Abs(rec.Confidence-0.2) > 1e-9 || math.Abs(rec.Selected.Confidence-0.2) > 1e-9 {
		t.Fatalf("actual confidence must follow retained current: rec=%v selected=%v", rec.Confidence, rec.Selected.Confidence)
	}
	if rec.Selected.Weight != 0 {
		t.Fatalf("off-window retained current weight = %v, want 0", rec.Selected.Weight)
	}
	if len(rec.Selected.RankKey) != len(policy.RankKeys) {
		t.Fatalf("retained current rank keys = %+v, want %d", rec.Selected.RankKey, len(policy.RankKeys))
	}
	if !containsID(rankedIDs(rec.Exploration), challenger.Path.ID) || containsID(rankedIDs(rec.Exploration), cur.Path.ID) {
		t.Fatalf("window must not be widened to include current: %v", rankedIDs(rec.Exploration))
	}
}
