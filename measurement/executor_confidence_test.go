package measurement_test

import (
	"context"
	"math"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/takomitkm/PhlogoGnosis/domain"
	"github.com/takomitkm/PhlogoGnosis/measurement"
)

// confidenceProbeMacro records invocations and returns a value with no per-key
// confidence override, so the request-level confidence decides the result.
type confidenceProbeMacro struct{ calls atomic.Int32 }

func (m *confidenceProbeMacro) ID() string { return "confidence_probe" }
func (m *confidenceProbeMacro) Execute(context.Context, measurement.MacroInput) (measurement.MacroOutput, error) {
	m.calls.Add(1)
	return measurement.MacroOutput{Values: map[string]any{"m.conf": 7.0}}, nil
}

func newConfidenceExecutor(t *testing.T, macro *confidenceProbeMacro) *measurement.Executor {
	t.Helper()
	r := measurement.NewRegistry()
	if err := r.RegisterMacro(macro); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterMatrix(measurement.Matrix{
		ID: "M_CONF", Version: "1", Kind: measurement.ValueKindFloat,
		MacroID: macro.ID(), OutputKey: "m.conf",
	}); err != nil {
		t.Fatal(err)
	}
	return measurement.NewExecutor(r)
}

// TestExecutorRejectsInvalidRequestConfidence guards the fail-closed contract:
// a request-level confidence that is non-finite or outside [0,1] is rejected
// before any macro runs instead of silently falling back to the default 1
// (the old `req.Confidence > 0` test was false for NaN and negatives).
func TestExecutorRejectsInvalidRequestConfidence(t *testing.T) {
	tests := []struct {
		name string
		conf float64
	}{
		{name: "NaN", conf: math.NaN()},
		{name: "+Inf", conf: math.Inf(1)},
		{name: "-Inf", conf: math.Inf(-1)},
		{name: "negative", conf: -0.2},
		{name: "negative smallest", conf: -math.SmallestNonzeroFloat64},
		{name: "above one", conf: 1.0001},
		{name: "MaxFloat64", conf: math.MaxFloat64},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			macro := &confidenceProbeMacro{}
			exec := newConfidenceExecutor(t, macro)
			out, err := exec.Run(context.Background(), measurement.Request{
				NodeID: "n1", Matrices: []string{"M_CONF"}, Confidence: tc.conf,
			})
			if err == nil {
				t.Fatal("Run must reject invalid request confidence")
			}
			if !strings.Contains(err.Error(), "confidence") {
				t.Fatalf("error %q must name confidence", err)
			}
			if len(out.Results) != 0 {
				t.Fatalf("results = %+v, want none", out.Results)
			}
			if got := macro.calls.Load(); got != 0 {
				t.Fatalf("invalid confidence executed %d macro(s), want 0", got)
			}
		})
	}
}

// TestExecutorAcceptsValidRequestConfidence verifies the legal range stays
// unchanged: zero means the default 1, and any finite value in (0,1] is
// propagated to the result.
func TestExecutorAcceptsValidRequestConfidence(t *testing.T) {
	tests := []struct {
		name string
		conf float64
		want float64
	}{
		{name: "zero means default", conf: 0, want: 1},
		{name: "smallest positive", conf: math.SmallestNonzeroFloat64, want: math.SmallestNonzeroFloat64},
		{name: "fraction", conf: 0.6, want: 0.6},
		{name: "one", conf: 1, want: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			macro := &confidenceProbeMacro{}
			exec := newConfidenceExecutor(t, macro)
			out, err := exec.Run(context.Background(), measurement.Request{
				NodeID: "n1", Matrices: []string{"M_CONF"}, Confidence: tc.conf,
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got := macro.calls.Load(); got != 1 {
				t.Fatalf("macro calls = %d, want 1", got)
			}
			if len(out.Results) != 1 || out.Results[0].Confidence != tc.want {
				t.Fatalf("results = %+v, want confidence %v", out.Results, tc.want)
			}
		})
	}
}

// overrideMacro publishes legal fractional, legal explicit-zero and illegal
// per-key confidences so the legal keys stay unaffected by the illegal ones.
type overrideMacro struct{ calls atomic.Int32 }

func (m *overrideMacro) ID() string { return "confidence_override" }
func (m *overrideMacro) Execute(context.Context, measurement.MacroInput) (measurement.MacroOutput, error) {
	m.calls.Add(1)
	return measurement.MacroOutput{
		Values: map[string]any{
			"m.good": 1.0, "m.zero": 3.0, "m.bad": 2.0, "m.series": []bool{true, false},
		},
		Confidence: map[string]float64{
			"m.good":   0.5,
			"m.zero":   0,
			"m.bad":    math.NaN(),
			"m.series": math.Inf(1),
		},
	}, nil
}

// TestExecutorIllegalMacroConfidenceDiscardsValue guards the producer-side
// contract: a legal per-key confidence is taken literally (including an
// explicit zero, which stays 0 rather than becoming the request default 1),
// while a matrix whose per-key confidence is illegal must not keep its value
// under a legalized confidence 0. Selection treats that 0 as legal evidence, so
// the malformed matrix is discarded to Unknown with no value and a reason; it
// is not Failed either, so it cannot fabricate runtime-health failure evidence.
// The macro's other keys keep their values and confidence.
func TestExecutorIllegalMacroConfidenceDiscardsValue(t *testing.T) {
	r := measurement.NewRegistry()
	macro := &overrideMacro{}
	if err := r.RegisterMacro(macro); err != nil {
		t.Fatal(err)
	}
	for _, matrix := range []measurement.Matrix{
		{ID: "M_GOOD", Version: "1", Kind: measurement.ValueKindFloat, MacroID: macro.ID(), OutputKey: "m.good"},
		{ID: "M_ZERO", Version: "1", Kind: measurement.ValueKindFloat, MacroID: macro.ID(), OutputKey: "m.zero"},
		{ID: "M_BAD", Version: "1", Kind: measurement.ValueKindFloat, MacroID: macro.ID(), OutputKey: "m.bad"},
		{ID: "M_SERIES", Version: "1", Kind: measurement.ValueKindSeries, MacroID: macro.ID(), OutputKey: "m.series"},
	} {
		if err := r.RegisterMatrix(matrix); err != nil {
			t.Fatal(err)
		}
	}
	out, err := measurement.NewExecutor(r).Run(context.Background(), measurement.Request{
		NodeID: "n1", Matrices: []string{"M_GOOD", "M_ZERO", "M_BAD", "M_SERIES"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	byMatrix := map[string]measurement.MatrixResult{}
	for _, res := range out.Results {
		byMatrix[res.MatrixID] = res
	}
	if got := macro.calls.Load(); got != 1 {
		t.Fatalf("macro calls = %d, want 1 shared execution", got)
	}
	good := byMatrix["M_GOOD"]
	if good.State != domain.MetricMeasured || good.Value != 1.0 || good.Confidence != 0.5 {
		t.Fatalf("legal key = %+v, want measured 1.0 with confidence 0.5", good)
	}
	zero := byMatrix["M_ZERO"]
	if zero.State != domain.MetricMeasured || zero.Value != 3.0 || zero.Confidence != 0 {
		t.Fatalf("explicit zero confidence = %+v, want measured 3.0 with confidence 0 (not the request default 1)", zero)
	}
	for _, id := range []string{"M_BAD", "M_SERIES"} {
		bad := byMatrix[id]
		if bad.State == domain.MetricFailed {
			t.Fatalf("%s must not be MetricFailed: malformed confidence must not fabricate runtime-health failure evidence", id)
		}
		if bad.State != domain.MetricUnknown || bad.State.HasValue() {
			t.Fatalf("%s state = %q, want Unknown without a value: illegal macro confidence must not become decision evidence", id, bad.State)
		}
		if bad.Value != nil {
			t.Fatalf("%s value = %#v, want nil (malformed confidence must discard the value)", id, bad.Value)
		}
		if bad.Confidence != 0 {
			t.Fatalf("%s confidence = %v, want 0", id, bad.Confidence)
		}
		reasons := strings.Join(bad.Reasons, "|")
		if !strings.Contains(reasons, "confidence") || !strings.Contains(reasons, "discarded") {
			t.Fatalf("%s reasons = %v, want the illegal confidence and the value discard named", id, bad.Reasons)
		}
	}
}

// failingConfidenceMacro reports a real per-key failure together with an
// illegal confidence for the same key, plus a healthy sibling key.
type failingConfidenceMacro struct{ calls atomic.Int32 }

func (m *failingConfidenceMacro) ID() string { return "confidence_failure" }
func (m *failingConfidenceMacro) Execute(context.Context, measurement.MacroInput) (measurement.MacroOutput, error) {
	m.calls.Add(1)
	return measurement.MacroOutput{
		Values:     map[string]any{"m.fail": 1.0, "m.ok": 5.0},
		Errors:     map[string]string{"m.fail": "upstream timeout"},
		Confidence: map[string]float64{"m.fail": math.NaN(), "m.ok": 0.75},
	}, nil
}

// TestExecutorIllegalMacroConfidenceDoesNotMaskRealFailure pins that discarding
// a malformed value never rewrites genuine failures: an error-keyed failure
// stays Failed with its error text, and the same macro's healthy key keeps its
// value and confidence.
func TestExecutorIllegalMacroConfidenceDoesNotMaskRealFailure(t *testing.T) {
	r := measurement.NewRegistry()
	macro := &failingConfidenceMacro{}
	if err := r.RegisterMacro(macro); err != nil {
		t.Fatal(err)
	}
	for id, key := range map[string]string{"M_FAIL": "m.fail", "M_OK": "m.ok"} {
		if err := r.RegisterMatrix(measurement.Matrix{
			ID: id, Version: "1", Kind: measurement.ValueKindFloat,
			MacroID: macro.ID(), OutputKey: key,
		}); err != nil {
			t.Fatal(err)
		}
	}
	out, err := measurement.NewExecutor(r).Run(context.Background(), measurement.Request{
		NodeID: "n1", Matrices: []string{"M_FAIL", "M_OK"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	byMatrix := map[string]measurement.MatrixResult{}
	for _, res := range out.Results {
		byMatrix[res.MatrixID] = res
	}
	failed := byMatrix["M_FAIL"]
	if failed.State != domain.MetricFailed || failed.Value != nil {
		t.Fatalf("real failure = %+v, want Failed without a value", failed)
	}
	if failed.Err != "upstream timeout" {
		t.Fatalf("real failure err = %q, want upstream timeout", failed.Err)
	}
	if failed.Confidence != 0 {
		t.Fatalf("real failure confidence = %v, want 0", failed.Confidence)
	}
	reasons := strings.Join(failed.Reasons, "|")
	if !strings.Contains(reasons, "confidence") || !strings.Contains(reasons, "upstream timeout") {
		t.Fatalf("real failure reasons = %v, want both the confidence defect and the failure text", failed.Reasons)
	}
	ok := byMatrix["M_OK"]
	if ok.State != domain.MetricMeasured || ok.Value != 5.0 || ok.Confidence != 0.75 {
		t.Fatalf("healthy sibling = %+v, want measured 5.0 with confidence 0.75", ok)
	}
}
