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

// overrideMacro publishes one legal and one illegal per-key confidence so the
// legal matrix is unaffected by the illegal one.
type overrideMacro struct{ calls atomic.Int32 }

func (m *overrideMacro) ID() string { return "confidence_override" }
func (m *overrideMacro) Execute(context.Context, measurement.MacroInput) (measurement.MacroOutput, error) {
	m.calls.Add(1)
	return measurement.MacroOutput{
		Values: map[string]any{"m.good": 1.0, "m.bad": 2.0},
		Confidence: map[string]float64{
			"m.good": 0.5,
			"m.bad":  math.NaN(),
		},
	}, nil
}

// TestExecutorIllegalMacroConfidenceIsIsolatedAndZero guards the producer-side
// half of the same contract: a macro that reports an illegal per-key confidence
// must not have that value forwarded downstream, and must not be rewritten to
// the default 1 either. The result carries the minimum confidence 0 plus a
// reason, and the macro's other keys keep their own confidence.
func TestExecutorIllegalMacroConfidenceIsIsolatedAndZero(t *testing.T) {
	r := measurement.NewRegistry()
	macro := &overrideMacro{}
	if err := r.RegisterMacro(macro); err != nil {
		t.Fatal(err)
	}
	for id, key := range map[string]string{"M_GOOD": "m.good", "M_BAD": "m.bad"} {
		if err := r.RegisterMatrix(measurement.Matrix{
			ID: id, Version: "1", Kind: measurement.ValueKindFloat,
			MacroID: macro.ID(), OutputKey: key,
		}); err != nil {
			t.Fatal(err)
		}
	}
	out, err := measurement.NewExecutor(r).Run(context.Background(), measurement.Request{
		NodeID: "n1", Matrices: []string{"M_GOOD", "M_BAD"},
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
	if good.State != domain.MetricMeasured || good.Confidence != 0.5 {
		t.Fatalf("legal key = %+v, want measured with confidence 0.5", good)
	}
	bad := byMatrix["M_BAD"]
	if bad.State != domain.MetricMeasured || bad.Value != 2.0 {
		t.Fatalf("illegal-confidence key lost its value: %+v", bad)
	}
	if bad.Confidence != 0 {
		t.Fatalf("illegal macro confidence must fail closed to 0, got %v", bad.Confidence)
	}
	if !strings.Contains(strings.Join(bad.Reasons, "|"), "confidence") {
		t.Fatalf("reasons = %v, want one naming the illegal confidence", bad.Reasons)
	}
}
