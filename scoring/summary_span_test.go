package scoring

import (
	"encoding/json"
	"math"
	"testing"
)

// Normalize unrepresentable-span fix tests (fix/pg1231-normalize).
//
// Scope, as stated in the Normalize doc comment: a *finite* range whose span
// overflows is legitimate (min=-MaxFloat64, max=+MaxFloat64 satisfies
// max > min) yet produced wrong results, because the +Inf span collapsed every
// interior position to 0 and turned the upper bound into NaN (Inf/Inf).
//
// Only that case is fixed here. Nothing else about the public contract moves:
// Clamp01 keeps NaN as NaN (scoring/result.go, "NaN remains NaN"), non-finite
// bounds keep their baseline results, and a non-finite v over a spanning range
// keeps its baseline result — those are pinned in summary_contract_test.go.
//
// Failure families pinned here (fix tests: red on baseline 0042830):
//   N1 finite interior positions over a symmetric spanning range must keep their
//      true ratio (0.25/0.5/0.75) instead of collapsing to 0;
//   N2 the spanning endpoints themselves must be exactly 0 and 1, not NaN;
//   N3 asymmetric spanning ranges (one bound at ±MaxFloat64) must keep the true
//      ratio rather than a symmetric-range guess;
//   N4 a finite v outside the bounds must still saturate to the near end;
//   N5 for every finite (v, min, max) triple the result must be finite,
//      JSON-representable, within [0,1], exactly 0/1 at the bounds and
//      non-decreasing in v (property sweep over the extreme grid).

func TestNormalizeSpanningRangeKeepsPosition(t *testing.T) {
	max := math.MaxFloat64
	cases := []struct {
		name      string
		v, lo, hi float64
		want      float64
	}{
		{"lower bound", -max, -max, max, 0},
		{"below midpoint", -max / 2, -max, max, 0.25},
		{"quarter below midpoint", -max / 4, -max, max, 0.375},
		{"midpoint", 0, -max, max, 0.5},
		{"quarter above midpoint", max / 4, -max, max, 0.625},
		{"above midpoint", max / 2, -max, max, 0.75},
		{"upper bound", max, -max, max, 1},
		// Tiny offsets around the midpoint: the rescale must not push a
		// legitimate near-center value back to 0.
		{"just below midpoint", -math.SmallestNonzeroFloat64, -max, max, 0.5},
		{"just above midpoint", math.SmallestNonzeroFloat64, -max, max, 0.5},
		// Asymmetric bounds whose span also overflows.
		{"asymmetric below midpoint", -max / 2, -max, max / 2, 1.0 / 3.0},
		{"asymmetric midpoint", 0, -max, max / 2, 2.0 / 3.0},
		{"asymmetric upper bound", max / 2, -max, max / 2, 1},
		{"asymmetric other side midpoint", 0, -max / 2, max, 1.0 / 3.0},
		{"asymmetric other side above midpoint", max / 2, -max / 2, max, 2.0 / 3.0},
		// N4: a finite raw value outside the bounds saturates to the near end.
		{"finite above upper saturates", max, -max, max / 2, 1},
		{"finite below lower saturates", -max, -max / 2, max, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Normalize(tc.v, tc.lo, tc.hi)
			if math.IsNaN(got) || math.IsInf(got, 0) {
				t.Fatalf("Normalize(%.17g, %.17g, %.17g) = %v, want finite in [0,1]", tc.v, tc.lo, tc.hi, got)
			}
			if got < 0 || got > 1 {
				t.Fatalf("Normalize(%.17g, %.17g, %.17g) = %.17g, want within [0,1]", tc.v, tc.lo, tc.hi, got)
			}
			if (tc.want == 0 || tc.want == 1) && got != tc.want {
				t.Fatalf("Normalize(%.17g, %.17g, %.17g) = %.17g, want exact endpoint %v", tc.v, tc.lo, tc.hi, got, tc.want)
			}
			if math.Abs(got-tc.want) > 1e-12 {
				t.Fatalf("Normalize(%.17g, %.17g, %.17g) = %.17g, want %.17g", tc.v, tc.lo, tc.hi, got, tc.want)
			}
		})
	}
}

func TestNormalizeFiniteExtremesAreJSONSafe(t *testing.T) {
	// N5 property sweep. Both bounds and every probe are finite: for the
	// baseline, spanning ranges give 0 in the interior and NaN at the bounds,
	// so this fails before the fix and passes after it.
	max := math.MaxFloat64
	magnitudes := []float64{
		math.SmallestNonzeroFloat64,
		1e-300, 1e-100, 1, 1e100, 1e300,
		max / 4, max / 2, max,
	}
	points := make([]float64, 0, 2*len(magnitudes))
	for _, m := range magnitudes {
		points = append(points, m, -m)
	}
	probes := []float64{
		-max, -1e300, -1, -math.SmallestNonzeroFloat64,
		0,
		math.SmallestNonzeroFloat64, 1, 1e300, max,
	}
	blob := map[string]float64{"result": 0}
	ranges := 0
	for _, lo := range points {
		for _, hi := range points {
			if hi <= lo {
				continue
			}
			ranges++
			if got := Normalize(lo, lo, hi); got != 0 {
				t.Fatalf("Normalize(lo, lo, hi) = %v, want exact 0 (lo=%.17g hi=%.17g)", got, lo, hi)
			}
			if got := Normalize(hi, lo, hi); got != 1 {
				t.Fatalf("Normalize(hi, lo, hi) = %v, want exact 1 (lo=%.17g hi=%.17g)", got, lo, hi)
			}
			prev := math.Inf(-1)
			for _, v := range probes {
				got := Normalize(v, lo, hi)
				if math.IsNaN(got) || math.IsInf(got, 0) || got < 0 || got > 1 {
					t.Fatalf("Normalize(%.17g, %.17g, %.17g) = %.17g, want finite in [0,1]", v, lo, hi, got)
				}
				blob["result"] = got
				if _, err := json.Marshal(blob); err != nil {
					t.Fatalf("result %.17g is not JSON-representable: %v", got, err)
				}
				if v <= lo && got != 0 {
					t.Fatalf("Normalize(%.17g, %.17g, %.17g) = %v, want 0 at/below lower bound", v, lo, hi, got)
				}
				if v >= hi && got != 1 {
					t.Fatalf("Normalize(%.17g, %.17g, %.17g) = %v, want 1 at/above upper bound", v, lo, hi, got)
				}
				if got < prev {
					t.Fatalf("Normalize not monotone: v=%.17g in [%.17g, %.17g] gave %.17g after %.17g", v, lo, hi, got, prev)
				}
				prev = got
			}
		}
	}
	if ranges == 0 {
		t.Fatal("no ranges exercised")
	}
	t.Logf("exercised %d finite bound pairs", ranges)
}
