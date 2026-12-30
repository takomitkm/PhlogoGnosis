package generic

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/takomitkm/PhlogoGnosis/domain"
	"github.com/takomitkm/PhlogoGnosis/measurement"
	"github.com/takomitkm/PhlogoGnosis/selection"
)

// derivedFixture builds one path and provenance shared by the derived-state
// tests. ValidUntil and Confidence are deliberately non-default so every
// assertion proves they are copied onto derived observations, not regenerated.
type derivedFixture struct {
	path       domain.PathInstance
	prov       domain.Provenance
	timestamp  time.Time
	validUntil time.Time
	confidence float64
}

func newDerivedFixture(t *testing.T, matrixID string) derivedFixture {
	t.Helper()
	path := makeGenericPath(t, "a", "target.example", 1, domain.EntryInterface{Kind: domain.EntryKindDirect})
	ts := time.Date(2026, 12, 30, 10, 0, 0, 123456789, time.UTC)
	return derivedFixture{
		path: path,
		prov: domain.Provenance{
			PathID: path.ID, PathRevision: "rev-derived", MeasurementType: matrixID,
			Source: domain.SourceActiveProbe, Observer: "derived-test",
			Scope: domain.ScopePathEndToEnd,
		},
		timestamp:  ts,
		validUntil: ts.Add(5 * time.Minute),
		confidence: 0.75,
	}
}

func (f derivedFixture) result(matrixID, unit string, state domain.MetricState, value any) measurement.MatrixResult {
	return measurement.MatrixResult{
		MatrixID: matrixID, PathID: string(f.path.ID), Value: value, State: state,
		Unit: unit, Timestamp: f.timestamp.UnixNano(), Confidence: f.confidence,
		ValidUntil: f.validUntil, Provenance: f.prov,
	}
}

func (f derivedFixture) observe(t *testing.T, res measurement.MatrixResult) map[string][]domain.Observation {
	t.Helper()
	session, _ := newExtensionSession(t, []domain.PathInstance{f.path})
	session.Observe(measurement.RunResult{PathID: string(f.path.ID), Results: []measurement.MatrixResult{res}})
	return session.Series(f.path.ID)
}

func floatPtr(v float64) *float64 { return &v }

func describeFloatPtr(v *float64) string {
	if v == nil {
		return "nil"
	}
	return strconv.FormatFloat(*v, 'g', -1, 64)
}

func requireObservation(t *testing.T, label string, observations []domain.Observation, wantState domain.MetricState, wantValue *float64) domain.Observation {
	t.Helper()
	if len(observations) != 1 {
		t.Fatalf("%s: observations = %d, want 1: %+v", label, len(observations), observations)
	}
	o := observations[0]
	if o.State != wantState {
		t.Fatalf("%s: state = %q, want %q (value=%v)", label, o.State, wantState, describeFloatPtr(o.Value))
	}
	switch {
	case wantValue == nil && o.Value != nil:
		t.Fatalf("%s: value = %v, want nil", label, *o.Value)
	case wantValue != nil && o.Value == nil:
		t.Fatalf("%s: value = nil, want %v", label, *wantValue)
	case wantValue != nil && *o.Value != *wantValue:
		t.Fatalf("%s: value = %v, want %v", label, *o.Value, *wantValue)
	}
	if err := o.Validate(); err != nil {
		t.Fatalf("%s: observation is invalid: %v (%+v)", label, err, o)
	}
	return o
}

func requireMetadata(t *testing.T, label string, got domain.Observation, f derivedFixture) {
	t.Helper()
	if got.Provenance != f.prov {
		t.Fatalf("%s: provenance = %+v, want %+v", label, got.Provenance, f.prov)
	}
	if !got.Timestamp.Equal(f.timestamp) {
		t.Fatalf("%s: timestamp = %v, want %v", label, got.Timestamp, f.timestamp)
	}
	if got.Confidence != f.confidence {
		t.Fatalf("%s: confidence = %v, want %v", label, got.Confidence, f.confidence)
	}
	if !got.ValidUntil.Equal(f.validUntil) {
		t.Fatalf("%s: validUntil = %v, want %v", label, got.ValidUntil, f.validUntil)
	}
}

func requireReason(t *testing.T, label string, reasons []string, substr string) {
	t.Helper()
	for _, reason := range reasons {
		if strings.Contains(reason, substr) {
			return
		}
	}
	t.Fatalf("%s: reasons = %v, want one containing %q", label, reasons, substr)
}

type derivedLossCase struct {
	matrixID      string
	rawMetric     string
	derivedMetric string
	otherDerived  string
}

var derivedLossCases = []derivedLossCase{
	{
		matrixID:      "TEST_PING_LOSS",
		rawMetric:     selection.MetricLossRate,
		derivedMetric: selection.MetricReachability,
		otherDerived:  selection.MetricUDPReachable,
	},
	{
		matrixID:      "UDP_LOSS_RATE",
		rawMetric:     selection.MetricUDPLossRate,
		derivedMetric: selection.MetricUDPReachable,
		otherDerived:  selection.MetricReachability,
	},
}

func TestLossDerivedReachability(t *testing.T) {
	for _, tc := range derivedLossCases {
		t.Run(tc.matrixID, func(t *testing.T) {
			t.Run("partial loss is reachable measured", func(t *testing.T) {
				f := newDerivedFixture(t, tc.matrixID)
				series := f.observe(t, f.result(tc.matrixID, "ratio", domain.MetricMeasured, 0.25))
				raw := requireObservation(t, "raw loss", series[tc.rawMetric], domain.MetricMeasured, floatPtr(0.25))
				derived := requireObservation(t, "derived reachability", series[tc.derivedMetric], domain.MetricMeasured, floatPtr(1))
				requireMetadata(t, "raw loss", raw, f)
				requireMetadata(t, "derived reachability", derived, f)
				if raw.Unit != "ratio" {
					t.Fatalf("raw loss unit = %q, want %q", raw.Unit, "ratio")
				}
				if len(series[tc.otherDerived]) != 0 {
					t.Fatalf("unexpected observations on %s: %+v", tc.otherDerived, series[tc.otherDerived])
				}
			})

			t.Run("zero loss stays reachable measured", func(t *testing.T) {
				f := newDerivedFixture(t, tc.matrixID)
				series := f.observe(t, f.result(tc.matrixID, "ratio", domain.MetricZero, 0.0))
				raw := requireObservation(t, "raw loss", series[tc.rawMetric], domain.MetricZero, floatPtr(0))
				derived := requireObservation(t, "derived reachability", series[tc.derivedMetric], domain.MetricMeasured, floatPtr(1))
				requireMetadata(t, "raw loss", raw, f)
				requireMetadata(t, "derived reachability", derived, f)
			})

			t.Run("total loss derives zero reachability", func(t *testing.T) {
				f := newDerivedFixture(t, tc.matrixID)
				series := f.observe(t, f.result(tc.matrixID, "ratio", domain.MetricMeasured, 1.0))
				raw := requireObservation(t, "raw loss", series[tc.rawMetric], domain.MetricMeasured, floatPtr(1))
				derived := requireObservation(t, "derived reachability", series[tc.derivedMetric], domain.MetricZero, floatPtr(0))
				requireMetadata(t, "raw loss", raw, f)
				requireMetadata(t, "derived reachability", derived, f)
			})

			invalidValues := []struct {
				name  string
				value any
			}{
				{"NaN", math.NaN()},
				{"positive infinity", math.Inf(1)},
				{"negative infinity", math.Inf(-1)},
				{"negative loss", -0.25},
				{"loss above one", 1.25},
				{"non-numeric", "not-a-number"},
			}
			for _, iv := range invalidValues {
				t.Run("invalid "+iv.name+" is unknown", func(t *testing.T) {
					f := newDerivedFixture(t, tc.matrixID)
					series := f.observe(t, f.result(tc.matrixID, "ratio", domain.MetricMeasured, iv.value))
					raw := requireObservation(t, "raw loss", series[tc.rawMetric], domain.MetricUnknown, nil)
					derived := requireObservation(t, "derived reachability", series[tc.derivedMetric], domain.MetricUnknown, nil)
					requireMetadata(t, "raw loss", raw, f)
					requireMetadata(t, "derived reachability", derived, f)
					requireReason(t, "raw loss", raw.Reasons, "invalid loss ratio")
					requireReason(t, "derived reachability", derived.Reasons, "invalid loss ratio")
					if raw.Unit != "ratio" {
						t.Fatalf("raw loss unit = %q, want %q", raw.Unit, "ratio")
					}
					if len(series[tc.otherDerived]) != 0 {
						t.Fatalf("unexpected observations on %s: %+v", tc.otherDerived, series[tc.otherDerived])
					}
				})
			}

			stateCases := []struct {
				name      string
				state     domain.MetricState
				errText   string
				reasons   []string
				wantMatch []string
			}{
				{
					name: "failed", state: domain.MetricFailed,
					errText: "probe timeout", reasons: []string{"probe timeout", "upstream reset"},
					wantMatch: []string{"probe timeout", "upstream reset"},
				},
				{
					name: "unknown", state: domain.MetricUnknown,
					reasons: []string{"metric not produced by macro"}, wantMatch: []string{"metric not produced by macro"},
				},
				{
					name: "unsupported", state: domain.MetricUnsupported,
					reasons: []string{"required capability missing: packet"}, wantMatch: []string{"required capability missing: packet"},
				},
			}
			for _, sc := range stateCases {
				t.Run("genuine "+sc.name+" state is preserved", func(t *testing.T) {
					f := newDerivedFixture(t, tc.matrixID)
					res := f.result(tc.matrixID, "ratio", sc.state, nil)
					res.Err = sc.errText
					res.Reasons = sc.reasons
					series := f.observe(t, res)
					raw := requireObservation(t, "raw loss", series[tc.rawMetric], sc.state, nil)
					derived := requireObservation(t, "derived reachability", series[tc.derivedMetric], sc.state, nil)
					requireMetadata(t, "raw loss", raw, f)
					requireMetadata(t, "derived reachability", derived, f)
					for _, want := range sc.wantMatch {
						requireReason(t, "raw loss", raw.Reasons, want)
						requireReason(t, "derived reachability", derived.Reasons, want)
					}
					if len(series[tc.otherDerived]) != 0 {
						t.Fatalf("unexpected observations on %s: %+v", tc.otherDerived, series[tc.otherDerived])
					}
				})
			}
		})
	}
}

type derivedBurstCase struct {
	matrixID    string
	countMetric string
	maxMetric   string
	meanMetric  string
}

var derivedBurstCases = []derivedBurstCase{
	{
		matrixID:    "TEST_PING_LOSS_SEQUENCE",
		countMetric: selection.MetricLossBurstCount,
		maxMetric:   selection.MetricLossBurstMax,
		meanMetric:  selection.MetricLossBurstMean,
	},
	{
		matrixID:    "UDP_LOSS_SEQUENCE",
		countMetric: selection.MetricUDPBurstCount,
		maxMetric:   selection.MetricUDPBurstMax,
		meanMetric:  selection.MetricUDPBurstMean,
	},
}

func TestBurstLossDerivedStates(t *testing.T) {
	for _, tc := range derivedBurstCases {
		t.Run(tc.matrixID, func(t *testing.T) {
			t.Run("losses produce measured bursts", func(t *testing.T) {
				f := newDerivedFixture(t, tc.matrixID)
				// Bursts are [2,1,3]: count 3, max 3, mean 2.
				seq := []bool{true, true, false, true, false, true, true, true}
				series := f.observe(t, f.result(tc.matrixID, "packets", domain.MetricMeasured, seq))
				count := requireObservation(t, "burst count", series[tc.countMetric], domain.MetricMeasured, floatPtr(3))
				max := requireObservation(t, "burst max", series[tc.maxMetric], domain.MetricMeasured, floatPtr(3))
				mean := requireObservation(t, "burst mean", series[tc.meanMetric], domain.MetricMeasured, floatPtr(2))
				for _, o := range []domain.Observation{count, max, mean} {
					requireMetadata(t, "burst", o, f)
					if o.Unit != "packets" {
						t.Fatalf("burst unit = %q, want %q", o.Unit, "packets")
					}
				}
			})

			t.Run("no loss derives zero states", func(t *testing.T) {
				f := newDerivedFixture(t, tc.matrixID)
				series := f.observe(t, f.result(tc.matrixID, "packets", domain.MetricMeasured, []bool{false, false, false, false}))
				count := requireObservation(t, "burst count", series[tc.countMetric], domain.MetricZero, floatPtr(0))
				max := requireObservation(t, "burst max", series[tc.maxMetric], domain.MetricZero, floatPtr(0))
				mean := requireObservation(t, "burst mean", series[tc.meanMetric], domain.MetricZero, floatPtr(0))
				for _, o := range []domain.Observation{count, max, mean} {
					requireMetadata(t, "burst", o, f)
					if o.Unit != "packets" {
						t.Fatalf("burst unit = %q, want %q", o.Unit, "packets")
					}
				}
			})

			invalidInputs := []struct {
				name  string
				state domain.MetricState
				value any
			}{
				{"failed state", domain.MetricFailed, nil},
				{"unknown state", domain.MetricUnknown, nil},
				{"unsupported state", domain.MetricUnsupported, nil},
				{"non-sequence value", domain.MetricMeasured, "not-a-sequence"},
				{"mixed element types", domain.MetricMeasured, []any{true, "not-a-bool"}},
				{"empty sequence", domain.MetricMeasured, []bool{}},
			}
			for _, ii := range invalidInputs {
				t.Run("invalid "+ii.name+" produces no synthetic zeros", func(t *testing.T) {
					f := newDerivedFixture(t, tc.matrixID)
					series := f.observe(t, f.result(tc.matrixID, "packets", ii.state, ii.value))
					for _, metric := range []string{tc.countMetric, tc.maxMetric, tc.meanMetric} {
						if len(series[metric]) != 0 {
							t.Fatalf("%s: observations = %d, want 0: %+v", metric, len(series[metric]), series[metric])
						}
					}
				})
			}
		})
	}
}
