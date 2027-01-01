package scoring

import (
	"math"
	"testing"
)

// Public-contract guard tests (fix/pg1231-normalize).
//
// Role of every test in this file: guard, not fix. They pin the public
// semantics that the baseline already documented and produced, so a future
// change to Normalize/Clamp01 cannot silently widen the non-finite contract.
// The baseline contract being defended is verbatim in scoring/result.go:
//
//	// Clamp01 clamps finite values to [0,1]. NaN remains NaN.
//
// and in scoring/summary.go before this change:
//
//	// Normalize maps v into [0,1] using min..max. An empty range returns 0 ...
//	func Normalize(v, min, max float64) float64 {
//	    if max <= min {
//	        return 0
//	    }
//	    return Clamp01((v - min) / (max - min))
//	}
//
// Consequences of that shape, asserted here:
//   - Clamp01(NaN) is NaN; Clamp01(-Inf) is 0; Clamp01(+Inf) is 1;
//   - Normalize with a NaN or infinite bound is NaN for every finite or NaN v
//     (NaN bound -> NaN arithmetic; ±Inf bound -> (v-min) = ∓Inf over a +Inf
//     span; an empty or non-finite-ordered range returns 0);
//   - Normalize with a non-finite v over a representable span saturates through
//     Clamp01 (+Inf -> 1, -Inf -> 0) or stays NaN (v NaN, or ±Inf - ±Inf);
//   - every finite (v, min, max) whose span is representable returns bit-for-bit
//     what the baseline expression returns.
//
// The only behavior the fix changes is a finite (v, min, max) triple whose
// finite bounds overflow the span, covered in summary_span_test.go.

// baselineNormalize is a verbatim transcription of Normalize at 0042830, and
// baselineClamp01 of Clamp01 at 0042830. They exist only as an oracle so the
// differential below compares the shipped function against the published
// contract rather than against hand-written expectations.
func baselineClamp01(v float64) float64 {
	if math.IsNaN(v) {
		return v
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func baselineNormalize(v, min, max float64) float64 {
	if max <= min {
		return 0
	}
	return baselineClamp01((v - min) / (max - min))
}

func sameFloat(a, b float64) bool {
	if math.IsNaN(a) || math.IsNaN(b) {
		return math.IsNaN(a) && math.IsNaN(b)
	}
	return a == b
}

func TestClamp01PublicContractUnchanged(t *testing.T) {
	cases := []struct {
		name string
		in   float64
		want float64
	}{
		{"nan stays nan", math.NaN(), math.NaN()},
		{"zero", 0, 0},
		{"one", 1, 1},
		{"inside", 0.5, 0.5},
		{"negative", -0.5, 0},
		{"above one", 1.5, 1},
		{"-MaxFloat64", -math.MaxFloat64, 0},
		{"+MaxFloat64", math.MaxFloat64, 1},
		{"-Inf saturates low", math.Inf(-1), 0},
		{"+Inf saturates high", math.Inf(1), 1},
		{"smallest positive subnormal", math.SmallestNonzeroFloat64, math.SmallestNonzeroFloat64},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Clamp01(tc.in)
			if !sameFloat(got, tc.want) {
				t.Fatalf("Clamp01(%v) = %v, want %v", tc.in, got, tc.want)
			}
			if !sameFloat(got, baselineClamp01(tc.in)) {
				t.Fatalf("Clamp01(%v) = %v, want the documented baseline result %v", tc.in, got, baselineClamp01(tc.in))
			}
		})
	}
}

func TestNormalizeNonFiniteSemanticsUnchanged(t *testing.T) {
	// Cross product of extreme/non-finite v and bounds against the baseline
	// oracle. The triple is only compared where at least one input is non-finite
	// (the public non-finite contract) or where the span is representable; a
	// fully finite triple whose span overflows is the fix territory covered by
	// summary_span_test.go and is skipped here on purpose. Any generalization of
	// the fix to non-finite inputs — mapping NaN to 0, rejecting non-finite
	// bounds to 0, or rescaling ±Inf v — turns this red.
	inf := math.Inf(1)
	nan := math.NaN()
	values := []float64{nan, -inf, -math.MaxFloat64, -1, 0, 1, math.MaxFloat64, inf}
	bounds := []float64{nan, -inf, -math.MaxFloat64, -1, 0, 1, math.MaxFloat64, inf}
	count, skipped := 0, 0
	for _, lo := range bounds {
		for _, hi := range bounds {
			if math.IsNaN(lo) || math.IsNaN(hi) {
				// max <= min is false for NaN, so the baseline falls through to
				// the ratio; both orders must be exercised.
				for _, pair := range [][2]float64{{lo, hi}, {hi, lo}} {
					for _, v := range values {
						count++
						if got, want := Normalize(v, pair[0], pair[1]), baselineNormalize(v, pair[0], pair[1]); !sameFloat(got, want) {
							t.Fatalf("Normalize(%v, %v, %v) = %v, want baseline %v", v, pair[0], pair[1], got, want)
						}
					}
				}
				continue
			}
			if !(lo < hi) {
				if got := Normalize(0, lo, hi); got != 0 {
					t.Fatalf("Normalize(0, %v, %v) = %v, want 0 for an empty or reversed range", lo, hi, got)
				}
			}
			for _, v := range values {
				if isFiniteFloat(v) && isFiniteFloat(lo) && isFiniteFloat(hi) && !isFiniteFloat(hi-lo) {
					skipped++ // finite triple, overflowing span: fixed by design
					continue
				}
				count++
				if got, want := Normalize(v, lo, hi), baselineNormalize(v, lo, hi); !sameFloat(got, want) {
					t.Fatalf("Normalize(%v, %v, %v) = %v, want baseline %v", v, lo, hi, got, want)
				}
			}
		}
	}
	if skipped == 0 {
		t.Fatal("fix-territory triples never appeared, the skip is untested")
	}
	t.Logf("compared %d combinations against the baseline oracle, skipped %d finite overflowing-span triples (fix territory)", count, skipped)
}

func TestNormalizeRepresentableSpanMatchesBaselineExpression(t *testing.T) {
	// For finite bounds whose span is finite, the shipped function must agree
	// bit-for-bit with the baseline expression for finite v as well as ±Inf v.
	max := math.MaxFloat64
	lows := []float64{-1e300, -max, -100, -1, 0}
	highs := []float64{1e-320, 0, 1, 100, 1e300, max}
	values := []float64{-max, -1e300, -1, -math.SmallestNonzeroFloat64, 0, math.SmallestNonzeroFloat64, 1, 1e300, max, math.Inf(-1), math.Inf(1)}
	count := 0
	for _, lo := range lows {
		for _, hi := range highs {
			if hi <= lo || !isFiniteFloat(hi-lo) {
				continue
			}
			for _, v := range values {
				count++
				if got, want := Normalize(v, lo, hi), baselineNormalize(v, lo, hi); !sameFloat(got, want) {
					t.Fatalf("Normalize(%v, %v, %v) = %v, want baseline %v (representable span must keep the old arithmetic)", v, lo, hi, got, want)
				}
			}
		}
	}
	if count == 0 {
		t.Fatal("no representable-span combinations exercised")
	}
	t.Logf("compared %d representable-span combinations against the baseline expression", count)
}

func TestNormalizeDocumentedExamples(t *testing.T) {
	// Guard of the two documented sentences: linear map onto [0,1], and 0 for an
	// empty range.
	if got := Normalize(50, 0, 100); got != 0.5 {
		t.Fatalf("Normalize(50, 0, 100) = %v, want 0.5", got)
	}
	if got := Normalize(200, 0, 100); got != 1 {
		t.Fatalf("Normalize(200, 0, 100) = %v, want 1", got)
	}
	if got := Normalize(-5, 0, 100); got != 0 {
		t.Fatalf("Normalize(-5, 0, 100) = %v, want 0", got)
	}
	if got := Normalize(1, 5, 5); got != 0 {
		t.Fatalf("Normalize(1, 5, 5) = %v, want 0 for an empty range", got)
	}
	// The 0 for an empty range must come from the range guard itself, not from
	// Clamp01 absorbing the ratio: for v < min the ratio is -Inf and clamps to
	// 0 even once the guard is weakened to max < min, so also pin v == min
	// (0/0 is NaN, which Clamp01 keeps) and v > min (+Inf, which Clamp01
	// clamps to 1).
	if got := Normalize(5, 5, 5); got != 0 {
		t.Fatalf("Normalize(5, 5, 5) = %v, want 0 for an empty range", got)
	}
	if got := Normalize(6, 5, 5); got != 0 {
		t.Fatalf("Normalize(6, 5, 5) = %v, want 0 for an empty range", got)
	}
	if got := Normalize(1, 100, 0); got != 0 {
		t.Fatalf("Normalize(1, 100, 0) = %v, want 0 for a reversed range", got)
	}
}
