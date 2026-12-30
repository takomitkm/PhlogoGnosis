package measurement_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/takomitkm/PhlogoGnosis/domain"
	"github.com/takomitkm/PhlogoGnosis/measurement"
)

// consistencyUnsupportedMacro reports ErrMetricUnsupported while still carrying
// a value, so the error must win over the cached output.
type consistencyUnsupportedMacro struct{ calls atomic.Int32 }

func (m *consistencyUnsupportedMacro) ID() string { return "consistency_unsupported" }
func (m *consistencyUnsupportedMacro) Execute(context.Context, measurement.MacroInput) (measurement.MacroOutput, error) {
	m.calls.Add(1)
	return measurement.MacroOutput{Values: map[string]any{"m.unsupported": 1.0}}, measurement.ErrMetricUnsupported
}

// TestExecutorSharedUnsupportedMacroClassifiesEveryMatrix guards the cache
// contract: a shared macro executes once, and every matrix referencing it sees
// the same Unsupported classification on both cache miss and cache hit. Storing
// only MacroOutput dropped the error identity and turned cache hits into Failed.
func TestExecutorSharedUnsupportedMacroClassifiesEveryMatrix(t *testing.T) {
	r := measurement.NewRegistry()
	macro := &consistencyUnsupportedMacro{}
	if err := r.RegisterMacro(macro); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"M_UNSUP_A", "M_UNSUP_B"} {
		if err := r.RegisterMatrix(measurement.Matrix{
			ID: id, Version: "1", Kind: measurement.ValueKindFloat,
			MacroID: "consistency_unsupported", OutputKey: "m.unsupported",
		}); err != nil {
			t.Fatal(err)
		}
	}
	out, err := measurement.NewExecutor(r).Run(context.Background(), measurement.Request{
		NodeID: "n1", Matrices: []string{"M_UNSUP_A", "M_UNSUP_B"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := macro.calls.Load(); got != 1 {
		t.Fatalf("macro calls = %d, want 1 shared execution", got)
	}
	if len(out.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(out.Results))
	}
	for _, res := range out.Results {
		if res.State != domain.MetricUnsupported {
			t.Fatalf("%s state = %q, want unsupported on shared macro error", res.MatrixID, res.State)
		}
		if res.Value != nil {
			t.Fatalf("%s value = %#v, want nil when unsupported", res.MatrixID, res.Value)
		}
	}
}

type consistencyConfidenceMacro struct{ calls atomic.Int32 }

func (m *consistencyConfidenceMacro) ID() string { return "consistency_confidence" }
func (m *consistencyConfidenceMacro) Execute(context.Context, measurement.MacroInput) (measurement.MacroOutput, error) {
	m.calls.Add(1)
	return measurement.MacroOutput{
		Values: map[string]any{
			"m.explicit_zero": 1.0,
			"m.macro_set":     2.0,
			"m.defaulted":     3.0,
		},
		Confidence: map[string]float64{
			"m.explicit_zero": 0,
			"m.macro_set":     0.25,
		},
	}, nil
}

// TestExecutorConfidencePreservesExplicitZero verifies that a macro's explicit
// zero confidence is not rewritten to 1, while omitted confidence still falls
// back through confidenceFor to the request confidence or the default 1.
func TestExecutorConfidencePreservesExplicitZero(t *testing.T) {
	r := measurement.NewRegistry()
	macro := &consistencyConfidenceMacro{}
	if err := r.RegisterMacro(macro); err != nil {
		t.Fatal(err)
	}
	for id, key := range map[string]string{
		"M_CONF_ZERO":    "m.explicit_zero",
		"M_CONF_SET":     "m.macro_set",
		"M_CONF_DEFAULT": "m.defaulted",
	} {
		if err := r.RegisterMatrix(measurement.Matrix{
			ID: id, Version: "1", Kind: measurement.ValueKindFloat,
			MacroID: "consistency_confidence", OutputKey: key,
		}); err != nil {
			t.Fatal(err)
		}
	}
	exec := measurement.NewExecutor(r)
	matrices := []string{"M_CONF_ZERO", "M_CONF_SET", "M_CONF_DEFAULT"}
	tests := []struct {
		name        string
		requestConf float64
		wantZero    float64
		wantSet     float64
		wantDefault float64
	}{
		{name: "default confidence", requestConf: 0, wantZero: 0, wantSet: 0.25, wantDefault: 1},
		{name: "request confidence", requestConf: 0.6, wantZero: 0, wantSet: 0.25, wantDefault: 0.6},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out, err := exec.Run(context.Background(), measurement.Request{
				NodeID: "n1", Matrices: matrices, Confidence: tc.requestConf,
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			byMatrix := map[string]measurement.MatrixResult{}
			for _, res := range out.Results {
				byMatrix[res.MatrixID] = res
			}
			if got := byMatrix["M_CONF_ZERO"].Confidence; got != tc.wantZero {
				t.Fatalf("explicit zero confidence = %v, want %v", got, tc.wantZero)
			}
			if got := byMatrix["M_CONF_SET"].Confidence; got != tc.wantSet {
				t.Fatalf("macro-set confidence = %v, want %v", got, tc.wantSet)
			}
			if got := byMatrix["M_CONF_DEFAULT"].Confidence; got != tc.wantDefault {
				t.Fatalf("defaulted confidence = %v, want %v", got, tc.wantDefault)
			}
		})
	}
}

// consistencyBlockingMacro records invocation and then waits for the request
// context to end, making request lifecycle the only way for a started macro to
// complete.
type consistencyBlockingMacro struct{ calls atomic.Int32 }

func (m *consistencyBlockingMacro) ID() string { return "consistency_blocking" }
func (m *consistencyBlockingMacro) Execute(ctx context.Context, _ measurement.MacroInput) (measurement.MacroOutput, error) {
	m.calls.Add(1)
	<-ctx.Done()
	return measurement.MacroOutput{}, ctx.Err()
}

// TestExecutorUnknownMatrixStartsNoMacro verifies that an invalid matrix list is
// rejected before any macro goroutine starts. A request containing a valid
// matrix followed by an unregistered one must not execute the valid matrix.
func TestExecutorUnknownMatrixStartsNoMacro(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := measurement.NewRegistry()
		macro := &consistencyBlockingMacro{}
		if err := r.RegisterMacro(macro); err != nil {
			t.Fatal(err)
		}
		if err := r.RegisterMatrix(measurement.Matrix{
			ID: "M_VALID", Version: "1", Kind: measurement.ValueKindFloat,
			MacroID: "consistency_blocking", OutputKey: "m.value",
		}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		_, err := measurement.NewExecutor(r).Run(ctx, measurement.Request{
			NodeID: "n1", Matrices: []string{"M_VALID", "M_MISSING"},
		})
		if err == nil {
			t.Fatal("Run must reject an unregistered matrix")
		}
		// End the request lifecycle and let any macro goroutine the executor
		// started run to completion before asserting that none was started.
		cancel()
		synctest.Wait()
		if got := macro.calls.Load(); got != 0 {
			t.Fatalf("failed request executed %d macro(s), want 0", got)
		}
	})
}

type consistencyErrorMacro struct{ calls atomic.Int32 }

func (m *consistencyErrorMacro) ID() string { return "consistency_error" }
func (m *consistencyErrorMacro) Execute(context.Context, measurement.MacroInput) (measurement.MacroOutput, error) {
	m.calls.Add(1)
	return measurement.MacroOutput{Values: map[string]any{"m.err": 9.0}}, errors.New("probe failed")
}

type consistencyOKMacro struct{ calls atomic.Int32 }

func (m *consistencyOKMacro) ID() string { return "consistency_ok" }
func (m *consistencyOKMacro) Execute(context.Context, measurement.MacroInput) (measurement.MacroOutput, error) {
	m.calls.Add(1)
	return measurement.MacroOutput{Values: map[string]any{"m.ok": 4.0}}, nil
}

// TestExecutorMacroErrorIsolation is a guard test: a generic macro error stays
// isolated to the matrices of that macro, and unrelated matrices still produce
// values.
func TestExecutorMacroErrorIsolation(t *testing.T) {
	r := measurement.NewRegistry()
	errMacro := &consistencyErrorMacro{}
	okMacro := &consistencyOKMacro{}
	if err := r.RegisterMacro(errMacro); err != nil {
		t.Fatal(err)
	}
	if err := r.RegisterMacro(okMacro); err != nil {
		t.Fatal(err)
	}
	for id, macroID := range map[string]string{
		"M_ERR_A": "consistency_error",
		"M_ERR_B": "consistency_error",
		"M_OK":    "consistency_ok",
	} {
		if err := r.RegisterMatrix(measurement.Matrix{
			ID: id, Version: "1", Kind: measurement.ValueKindFloat,
			MacroID: macroID, OutputKey: map[string]string{
				"M_ERR_A": "m.err", "M_ERR_B": "m.err", "M_OK": "m.ok",
			}[id],
		}); err != nil {
			t.Fatal(err)
		}
	}
	out, err := measurement.NewExecutor(r).Run(context.Background(), measurement.Request{
		NodeID: "n1", Matrices: []string{"M_ERR_A", "M_ERR_B", "M_OK"},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	byMatrix := map[string]measurement.MatrixResult{}
	for _, res := range out.Results {
		byMatrix[res.MatrixID] = res
	}
	for _, id := range []string{"M_ERR_A", "M_ERR_B"} {
		res := byMatrix[id]
		if res.State != domain.MetricFailed || res.Value != nil || !strings.Contains(res.Err, "probe failed") {
			t.Fatalf("%s = %+v, want failed with probe error and nil value", id, res)
		}
	}
	if res := byMatrix["M_OK"]; res.State != domain.MetricMeasured || res.Value != 4.0 {
		t.Fatalf("M_OK = %+v, want measured value 4", res)
	}
	if got := errMacro.calls.Load(); got != 1 {
		t.Fatalf("error macro calls = %d, want 1", got)
	}
	if got := okMacro.calls.Load(); got != 1 {
		t.Fatalf("ok macro calls = %d, want 1", got)
	}
}
