package domain

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Evidence-integrity regression tests for Task E (pg1230-evidence).
//
// Failure modes these bind to (阶段1 失效模式清单):
//   F1 Observation.Confidence = NaN slips past the bare `Confidence < 0 || Confidence > 1`
//      range check (NaN makes both comparisons false), so an illegally-confident sample
//      survives validation and — via the selection aggregator that already skips NaN
//      confidence — silently inherits the default confidence of 1.
//   F2 Observation.Value = NaN/±Inf under a value-carrying state is never checked, so a
//      non-finite measurement passes Validate.
//   F3 PassiveSample float fields use `< 0` / `> 1` guards that NaN (and +Inf where no
//      upper bound exists) slip through.
//
// These are fix tests: on the un-patched validator each one is RED (Validate returns nil),
// on the patched validator each is GREEN. Zero-confidence default semantics (unknown /
// failed / unsupported built with Confidence 0) are deliberately left valid — see
// TestObservationZeroConfidenceStillValid, which must stay GREEN across the change.

func validProv() Provenance {
	return Provenance{
		Source:   SourceActiveProbe,
		Observer: "local",
		Scope:    ScopeNodeConnectivity,
	}
}

func TestObservationValidateRejectsNonFiniteConfidence(t *testing.T) {
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		conf float64
	}{
		{"NaN", math.NaN()},
		{"+Inf", math.Inf(1)},
		{"-Inf", math.Inf(-1)},
		{"above-one", 1.5},
		{"below-zero", -0.5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := 42.0
			o := Observation{
				Metric: "rtt.p50_ms", State: MetricMeasured, Value: &v,
				Timestamp: at, Confidence: tc.conf, Provenance: validProv(),
			}
			if err := o.Validate(); err == nil {
				t.Fatalf("confidence %v (%s) must be rejected as illegal evidence", tc.conf, tc.name)
			}
		})
	}
}

// Legal endpoints of the confidence contract stay valid (0 is the default/zero-confidence
// value and must keep its existing meaning).
func TestObservationValidateAcceptsFiniteConfidence(t *testing.T) {
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	for _, conf := range []float64{0, 0.25, 1} {
		v := 42.0
		o := Observation{
			Metric: "rtt.p50_ms", State: MetricMeasured, Value: &v,
			Timestamp: at, Confidence: conf, Provenance: validProv(),
		}
		if err := o.Validate(); err != nil {
			t.Fatalf("finite confidence %v rejected: %v", conf, err)
		}
	}
}

func TestObservationValidateRejectsNonFiniteValue(t *testing.T) {
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		v := bad
		o := Observation{
			Metric: "rtt.p50_ms", State: MetricMeasured, Value: &v,
			Timestamp: at, Confidence: 1, Provenance: validProv(),
		}
		if err := o.Validate(); err == nil {
			t.Fatalf("non-finite value %v must be rejected", v)
		}
	}
	// MetricZero with a finite zero value stays valid.
	zero := 0.0
	oZero := Observation{
		Metric: "loss.rate", State: MetricZero, Value: &zero,
		Timestamp: at, Confidence: 1, Provenance: validProv(),
	}
	if err := oZero.Validate(); err != nil {
		t.Fatalf("finite zero value rejected: %v", err)
	}
}

// Non-value states (unknown/failed/unsupported) carry no numeric value and keep their
// existing semantics — a zero-confidence unknown observation must not newly fail.
func TestObservationZeroConfidenceStillValid(t *testing.T) {
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	for _, o := range []Observation{
		NewUnknownObservation("rtt.p50_ms", at, validProv(), "not measured"),
		NewFailedObservation("rtt.p50_ms", at, validProv(), "timeout"),
		NewUnsupportedObservation("rtt.p50_ms", at, validProv(), "no source"),
	} {
		if o.Confidence != 0 {
			t.Fatalf("constructor changed default confidence: %+v", o)
		}
		if err := o.Validate(); err != nil {
			t.Fatalf("zero-confidence non-value observation rejected: %v", err)
		}
	}
}

func TestPassiveSampleValidateRejectsNonFiniteMetrics(t *testing.T) {
	at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	base := func() PassiveSample {
		return PassiveSample{
			PathID: PathID(uuid.NewString()), Timestamp: at, Source: "host",
			DownloadBPS: 1e6, UploadBPS: 1e5, AppRTTMs: 30, QUICLossRate: 0.01,
			DemandActive: true,
		}
	}
	cases := []struct {
		name string
		mut  func(*PassiveSample)
	}{
		{"download NaN", func(p *PassiveSample) { p.DownloadBPS = math.NaN() }},
		{"download +Inf", func(p *PassiveSample) { p.DownloadBPS = math.Inf(1) }},
		{"upload NaN", func(p *PassiveSample) { p.UploadBPS = math.NaN() }},
		{"upload +Inf", func(p *PassiveSample) { p.UploadBPS = math.Inf(1) }},
		{"rtt NaN", func(p *PassiveSample) { p.AppRTTMs = math.NaN() }},
		{"rtt +Inf", func(p *PassiveSample) { p.AppRTTMs = math.Inf(1) }},
		{"loss NaN", func(p *PassiveSample) { p.QUICLossRate = math.NaN() }},
		{"loss +Inf", func(p *PassiveSample) { p.QUICLossRate = math.Inf(1) }},
		{"download negative", func(p *PassiveSample) { p.DownloadBPS = -1 }},
		{"loss above one", func(p *PassiveSample) { p.QUICLossRate = 1.5 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := base()
			tc.mut(&s)
			if err := s.Validate(); err == nil {
				t.Fatalf("%s must be rejected", tc.name)
			}
		})
	}
	// Finite, in-range sample stays valid.
	if err := base().Validate(); err != nil {
		t.Fatalf("valid passive sample rejected: %v", err)
	}
}
